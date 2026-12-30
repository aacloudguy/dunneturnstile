package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

type caller struct {
	t      *testing.T
	h      http.Handler
	from   string // remote address
	host   string
	header map[string]string
	scheme string
}

func (c caller) do(method, path, form string) (int, map[string]any) {
	c.t.Helper()
	r := httptest.NewRequest(method, c.scheme+"://"+c.host+path, strings.NewReader(form))
	r.RemoteAddr = c.from
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range c.header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func (c caller) post(path, form string) (int, map[string]any) {
	c.t.Helper()
	return c.do("POST", path, form)
}

func testConfig() Config {
	return Config{Listen: defaultListen, Cores: 8, RAMBudgetGB: 4, WhenMemoryShort: memoryWarn, GPUs: gpuList{List: []GPU{{}}}}
}

// testServer returns a server, and a caller on the same computer who has the owner's key.
func testServer(t *testing.T, dir string, cfg Config) (*Server, caller) {
	t.Helper()
	s := newServer(cfg, dir)
	if s.secretsErr != nil {
		t.Fatal(s.secretsErr)
	}
	s.name = "testbox"
	key, _ := os.ReadFile(filepath.Join(dir, "owner.key"))
	return s, caller{t, s.routes(), "127.0.0.1:50000", "127.0.0.1:7790", map[string]string{tokenHeader: strings.TrimSpace(string(key))}, "http"}
}

// session is a caller on the same computer without the key, as every AI session is.
func (c caller) session() caller {
	c.header = nil
	return c
}

// remote is a caller on another computer, over TLS.
func (c caller) remote(header ...string) caller {
	c.from, c.host, c.header, c.scheme = "192.0.2.7:50000", "192.0.2.1:7790", map[string]string{}, "https"
	for i := 0; i < len(header); i += 2 {
		c.header[header[i]] = header[i+1]
	}
	return c
}

// device adds a device as pairing would, and returns a caller on it.
func (c caller) device(s *Server, name string, owner bool) caller {
	c.t.Helper()
	s.mu.Lock()
	_, token, err := s.addDevice(name, "192.0.2.7", owner, false)
	s.mu.Unlock()
	if err != nil {
		c.t.Fatal(err)
	}
	return c.remote(tokenHeader, token)
}

func TestClaimReleaseAndRestart(t *testing.T) {
	dir := t.TempDir()
	_, me := testServer(t, dir, testConfig())
	if code, m := me.post("/claim", "key=a&work=w&minutes=5&all=1"); code != 200 || m["state"] != active {
		t.Fatal(code, m)
	}
	for _, f := range []string{"key=b&work=w&minutes=5&cpu=1&ram=1", "key=g&work=w&minutes=5&gpu=1"} {
		if code, m := me.post("/claim", f); code != 200 || m["state"] != waiting {
			t.Fatal(code, m)
		}
	}
	if code, _ := me.post("/claim", "key=a&work=w&minutes=5&cpu=1&ram=1"); code != 409 {
		t.Fatal("one claim per key, got", code)
	}
	s, me := testServer(t, dir, testConfig()) // the service restarts and still knows all three
	if len(s.sched.Claims) != 3 {
		t.Fatal("claims lost in a restart")
	}
	if code, _ := me.post("/release", "key=a"); code != 200 {
		t.Fatal(code)
	}
	if b, g := s.sched.byKey("b"), s.sched.byKey("g"); b.State != active || g.State != active {
		t.Fatal("both should have their turn:", b.Reason, g.Reason)
	}
}

func TestBadClaims(t *testing.T) {
	cfg := testConfig()
	cfg.GPUs = gpuList{}
	s, me := testServer(t, t.TempDir(), cfg)
	for _, f := range []string{
		"", "key=a&work=w&cpu=1", "key=a&minutes=5&cpu=1", "work=w&minutes=5&cpu=1", "key=a&work=w&minutes=5", "key=a&work=w&minutes=5&gpu=1",
		"key=a&work=w&minutes=5&cpu=1.5", "key=a&work=w&minutes=5&cpu=9", "key=a&work=w&minutes=5&ram=5", "key=a&work=w&minutes=-5&cpu=1",
		"key=a&work=w&minutes=NaN&cpu=1", "key=a&work=w&minutes=5&cpu=x", "key=a&work=w&minutes=99999&cpu=1",
	} {
		if code, m := me.post("/claim", f); code != 400 || m["error"] == nil {
			t.Errorf("%q: %d %v", f, code, m)
		}
	}
	if len(s.sched.Claims) != 0 {
		t.Fatal("a refused claim was kept")
	}
}

// What a restart must not forget: that a turn was collected, and which process is the job.
func TestRestartKeepsRunningJobs(t *testing.T) {
	dir := t.TempDir()
	_, me := testServer(t, dir, testConfig())
	me.post("/claim", "key=manual&work=w&minutes=60&cpu=1&ram=1")
	me.post("/claim", "key=job&work=w&minutes=60&cpu=1&ram=1&heartbeat=1")
	me.post("/beat", "key=job&pid=4242")
	s, _ := testServer(t, dir, testConfig())
	for _, key := range []string{"manual", "job"} {
		if c := s.sched.byKey(key); c == nil || !c.Acked {
			t.Errorf("%s: forgotten that it was collected", key)
		}
	}
	if c := s.sched.byKey("job"); c.PID != 4242 {
		t.Error("forgotten the job's process:", c.PID)
	}
}

func TestSleepDoesNotUseUpAClaim(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	me.post("/claim", "key=a&work=w&minutes=5&cpu=1")
	before := s.sched.byKey("a").Deadline
	s.stepped = s.stepped.Add(-8 * time.Hour) // as if nothing ran for eight hours
	s.step()
	if c := s.sched.byKey("a"); c == nil || c.Deadline.Sub(before) < 7*time.Hour {
		t.Fatal("the time asleep should not count")
	}
}

func TestWebPagesCantReachIt(t *testing.T) {
	_, me := testServer(t, t.TempDir(), testConfig())
	other := me
	other.host = "evil.example:7790"
	if c, _ := other.post("/release", "key=x"); c != 403 {
		t.Error("a name that was pointed here:", c)
	}
	for _, h := range []map[string]string{{"Origin": "https://evil.example"}, {"Origin": "null"}, {"Sec-Fetch-Site": "cross-site"}} {
		other := me
		other.header = h
		if c, _ := other.post("/owner/free", "key=x"); c != 403 {
			t.Error("a page elsewhere:", h, c)
		}
	}
	for _, host := range []string{"localhost:7790", "[::1]:7790", "TESTBOX:7790", "testbox.local:7790", "testbox"} {
		me.host = host
		if c, _ := me.do("GET", "/status", ""); c != 200 {
			t.Error(host, c)
		}
	}
}

func TestOtherDevicesNeedTLSAndAToken(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	cfg := testConfig()
	cfg.Listen, cfg.Token = "0.0.0.0:7790", "a-token-from-before-0.2"
	s, me := testServer(t, t.TempDir(), cfg)
	claim := "key=a&work=w&minutes=5&cpu=1&host=testbox"
	laptop := me.device(s, "laptop", false)
	token := laptop.header[tokenHeader]

	plain := laptop
	plain.scheme = "http"
	for _, path := range []string{"/status", "/prompt", "/guide", "/web/page.js"} {
		if c, m := plain.do("GET", path, ""); c != 401 || !strings.Contains(m["error"].(string), "DUNNETURNSTILE_TOKEN") {
			t.Error("plain HTTP from elsewhere must look like a missing token to an old app:", path, c, m)
		}
	}
	if c, _ := plain.post("/claim", claim); c != 401 || len(s.sched.Claims) != 0 {
		t.Error("a claim over plain HTTP:", c)
	}
	if c, _ := me.remote().post("/claim", claim); c != 401 {
		t.Error("no token:", c)
	}
	for _, wrong := range []string{"wrong", cfg.Token, me.header[tokenHeader]} { // the owner's key works only on the computer itself
		if c, _ := me.remote(tokenHeader, wrong).do("GET", "/status", ""); c != 401 {
			t.Error("a token that no device has:", c)
		}
	}
	if c, _ := laptop.post("/claim", claim); c != 200 {
		t.Error("right token:", c)
	}
	if c := s.sched.byKey("a"); c == nil || c.Host != "laptop" || c.Local || c.Device == "" {
		t.Errorf("a device is shown under the name it was added with: %+v", c)
	}
	if c, m := me.session().do("GET", "/status", ""); c != 200 || m["owner_controls"] != "no" || m["here"] != true {
		t.Error("this computer needs no token to look:", c, m)
	}
	for _, open := range []string{"/", "/help", "/guide", "/skill", "/web/page.js"} {
		if c, _ := me.remote().do("GET", open, ""); c != 200 {
			t.Error(open, c)
		}
	}
	if c, _ := me.remote().do("GET", "/prompt", ""); c != 401 {
		t.Error("the rules name this computer and what is in it, so strangers don't get them:", c)
	}
	if c, _ := laptop.do("GET", "/prompt", ""); c != 200 {
		t.Error("a device gets the rules:", c)
	}
	list := s.door.list()
	if len(list) < 3 || !slices.ContainsFunc(list, func(r Refusal) bool { return strings.Contains(r.Why, "plain HTTP") && r.Times >= 5 && r.Fix != "" }) {
		t.Errorf("the owner should see who was turned away and why: %+v", list)
	}
	b, _ := os.ReadFile(filepath.Join(s.dir, "devices.json"))
	if strings.Contains(logged.String()+string(b), token) {
		t.Error("a token was logged or kept")
	}

	// Ten wrong tokens, and that address must wait.
	guesser := me.remote(tokenHeader, "guess")
	guesser.from = "192.0.2.66:40000"
	for range maxStrikes {
		guesser.do("GET", "/status", "")
	}
	if c, _ := guesser.do("GET", "/status", ""); c != 429 {
		t.Error("guessing goes on:", c)
	}
	if c, _ := laptop.do("GET", "/status", ""); c != 200 {
		t.Error("others must not suffer for it:", c)
	}
}

func TestADeviceChangesOnlyItsOwnClaims(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	laptop, ipad := me.device(s, "laptop", false), me.device(s, "ipad", false)
	session := me.session()
	session.post("/claim", "key=here&work=w&minutes=5&cpu=1&details=private")
	_, m := laptop.post("/claim", "key=lap&work=w&minutes=5&cpu=1&details=private")
	id := m["id"].(string)
	for _, other := range []caller{ipad, session} {
		for _, path := range []string{"/release", "/extend", "/resize", "/beat"} {
			if c, _ := other.post(path, "id="+id+"&minutes=5&cpu=2"); c != 403 {
				t.Error(path, "on another device's claim:", c)
			}
		}
		if c, _ := other.do("GET", "/wait?key=lap", ""); c != 403 {
			t.Error("waiting on another device's claim:", c)
		}
	}
	if c, m := ipad.post("/claim", "key=lap&work=w&minutes=5&cpu=1"); c != 409 || m["existing_id"] != nil {
		t.Error("another device's key:", c, m)
	}
	if c, _ := laptop.post("/release", "key=here"); c != 403 {
		t.Error("a device released a claim of the computer itself:", c)
	}
	_, st := ipad.do("GET", "/status", "")
	for _, x := range st["claims"].([]any) {
		if x := x.(map[string]any); x["details"] != nil || x["ip"] != "" || x["key"] == nil {
			t.Error("what another device wrote is for the owner:", x)
		}
	}
	if _, st := laptop.do("GET", "/status", ""); st["device"] != "laptop" {
		t.Error(st["device"])
	}
	if c, _ := laptop.post("/release", "id="+id); c != 200 {
		t.Error("its own:", c)
	}
	laptop.post("/claim", "key=lap&work=w&minutes=5&cpu=1")
	if c, _ := me.post("/release", "key=lap"); c != 200 {
		t.Error("the owner may:", c)
	}

	// Why a claim ended is told to whoever made it, and to nobody else.
	laptop.post("/claim", "key=gone&work=w&minutes=5&cpu=1")
	me.post("/owner/free", "key=gone&note=a+private+reason")
	for _, other := range []caller{ipad, session} {
		if _, m := other.post("/release", "key=gone"); m["by_owner"] != nil || strings.Contains(fmt.Sprint(m), "private") {
			t.Error("another device was told why:", m)
		}
	}
	if _, m := laptop.post("/release", "key=gone"); m["by_owner"] != true {
		t.Error("its own device must be told:", m)
	}
	if d := me.device(s, "TestBox.local", false); d.header[tokenHeader] == "" || s.devices[len(s.devices)-1].Name == "TestBox.local" {
		t.Error("a device took this computer's own name")
	}
	me.post("/owner/devices/remove", "name=TestBox.local+(2)")

	// Removing a device frees its claims and ends its token.
	ipad.post("/claim", "key=pad&work=w&minutes=5&cpu=1")
	if c, m := me.session().post("/owner/devices/remove", "name=ipad"); c != 403 {
		t.Error("only the owner removes devices:", c, m)
	}
	if c, m := me.post("/owner/devices/remove", "name=IPAD"); c != 200 {
		t.Fatal(c, m)
	}
	if s.sched.byKey("pad") != nil {
		t.Error("its claim stayed")
	}
	if c, _ := ipad.do("GET", "/status", ""); c != 401 {
		t.Error("its token still works:", c)
	}
	s2, _ := testServer(t, s.dir, testConfig())
	if len(s2.devices) != 1 || s2.devices[0].Name != "laptop" {
		t.Error("devices are kept across a restart:", s2.devices)
	}
}

func TestLimits(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	laptop := me.device(s, "laptop", false)
	for i := range maxClaimsFrom + 1 {
		want := 200
		if i == maxClaimsFrom {
			want = 429
		}
		if c, m := laptop.post("/claim", fmt.Sprintf("key=k%d&work=w&minutes=5&cpu=1", i)); c != want {
			t.Fatal(i, c, m)
		}
	}
	for i := range maxDevices {
		s.mu.Lock()
		_, _, err := s.addDevice(fmt.Sprint("d", i), "192.0.2.8", false, false)
		s.mu.Unlock()
		if (err != nil) != (i == maxDevices-1) {
			t.Fatal("device", i, err)
		}
	}
	if c, _ := me.session().post("/claim", "key=big&work=w&minutes=5&cpu=1&details="+strings.Repeat("x", 70<<10)); c == 200 {
		t.Error("a request of 70 KB was taken")
	}
}

func TestTextFromElsewhereIsMadeHarmless(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	me.session().post("/claim", "key=a%1b[31m%0d%0ab&work=w%e2%80%aeevil%00&minutes=5&cpu=1&details=x%07y")
	c := s.sched.Claims[0]
	if c.Key != "a[31m b" || c.Work != "wevil" || c.Details != "xy" {
		t.Errorf("%q %q %q", c.Key, c.Work, c.Details)
	}
	if got := clean("a\x1b]0;title\x07b\u202ec\u200bd  e\n\tf\xff"); got != "a]0;titlebcd e f" {
		t.Errorf("%q", got)
	}
}

func TestProcessNumbersCountOnlyFromHere(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	laptop := me.device(s, "laptop", false)
	laptop.post("/claim", "key=a&work=w&minutes=5&cpu=1&heartbeat=1")
	laptop.post("/beat", "key=a&pid=4242")
	if pid := s.sched.byKey("a").PID; pid != 0 {
		t.Fatal("another computer's process number was taken:", pid)
	}
}

func TestOwnerControlsAreTheOwners(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	me.session().post("/claim", "key=a&work=w&minutes=5&cpu=1&folder=/secret&command=deploy+--password+x")
	laptop, boss := me.device(s, "laptop", false), me.device(s, "boss", true)
	forwarded := me
	forwarded.header = map[string]string{tokenHeader: me.header[tokenHeader], "X-Forwarded-For": "203.0.113.9"}
	forwarded.scheme = "https"
	// What a proxy or a tunnel on this computer passes on comes from elsewhere, and the key works only here.
	for _, path := range []string{"/owner/free", "/owner/pair", "/status"} {
		if code, _ := forwarded.post(path, "key=a"); code != 401 {
			t.Error("passed on by a proxy:", path, code)
		}
	}
	for name, c := range map[string]caller{"a session here": me.session(), "a device without the controls": laptop} {
		for _, path := range []string{"/owner/free", "/owner/stop", "/owner/start", "/owner/move", "/owner/pair", "/owner/open", "/owner/devices/remove"} {
			if code, _ := c.post(path, "key=a&to=first"); code != 403 {
				t.Error(name, path, code)
			}
		}
		if code, _ := c.do("GET", "/owner/devices", ""); code != 403 {
			t.Error(name, "listed the devices:", code)
		}
		_, m := c.do("GET", "/status", "")
		if seen := m["claims"].([]any)[0].(map[string]any); m["owner_controls"] != "no" || seen["command"] != nil || seen["folder"] != nil {
			t.Error(name, "should not see the command:", m)
		}
	}
	for name, c := range map[string]caller{"the owner here": me, "a device with the controls": boss} {
		if _, m := c.do("GET", "/status", ""); m["owner_controls"] != "yes" || m["claims"].([]any)[0].(map[string]any)["folder"] != "/secret" {
			t.Error(name, "should see everything:", m)
		}
		if code, m := c.do("GET", "/owner/devices", ""); code != 200 || len(m["devices"].([]any)) != 2 || strings.Contains(fmt.Sprint(m), "token_sha256") {
			t.Error(name, code, m)
		}
		if code, _ := c.post("/owner/move", "key=a&to=first"); code == 403 {
			t.Error(name, "was turned away")
		}
	}
	if code, _ := boss.post("/owner/free", "key=a"); code != 200 {
		t.Error("with the controls:", code)
	}
}

// The status page gets the controls through a ticket that "dunneturnstile open" asks for.
func TestOpeningThePageWithTheControls(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	browser := me.session()
	_, m := me.post("/owner/open", "")
	ticket := m["ticket"].(string)
	if code, _ := me.device(s, "boss", true).post("/owner/open", ""); code != 403 {
		t.Error("a ticket from another computer:", code)
	}
	if code, _ := me.remote().post("/unlock", "ticket="+ticket); code == 200 {
		t.Error("the ticket was taken from another computer")
	}
	if code, _ := browser.post("/unlock", "ticket=wrong"); code != 403 {
		t.Error("a wrong ticket:", code)
	}
	code, m := browser.post("/unlock", "ticket="+ticket)
	if code != 200 {
		t.Fatal(code, m)
	}
	browser.header = map[string]string{tokenHeader: m["token"].(string)}
	if _, st := browser.do("GET", "/status", ""); st["owner_controls"] != "yes" {
		t.Error("the page has no controls")
	}
	if code, _ := me.session().post("/unlock", "ticket="+ticket); code != 403 {
		t.Error("a ticket works once:", code)
	}
	if code, _ := me.remote(tokenHeader, browser.header[tokenHeader]).do("GET", "/status", ""); code != 401 {
		t.Error("a browser's token must not work from elsewhere:", code)
	}
	_, m = me.post("/owner/open", "")
	if code, m := browser.post("/unlock", "ticket="+m["ticket"].(string)); code != 200 || m["keep"] != true || len(s.devices) != 2 {
		t.Error("a browser that has the controls keeps its token:", code, m)
	}
	_, m = me.post("/owner/open", "")
	s.ticketUntil = utc().Add(-time.Second)
	if code, _ := me.session().post("/unlock", "ticket="+m["ticket"].(string)); code != 403 {
		t.Error("a ticket ends:", code)
	}
}

func TestSessionsAreToldWhatTheOwnerDid(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	me.post("/claim", "key=job&work=w&minutes=60&cpu=8&heartbeat=1")
	me.post("/claim", "key=a&work=w&minutes=60&cpu=8")
	me.post("/claim", "key=b&work=w&minutes=60&cpu=8")

	if c, _ := me.post("/owner/stop", "key=job"); c != 409 {
		t.Error("nobody listens yet, so nobody would stop it:", c)
	}
	answers := make(chan map[string]any)
	listen := func(path string) {
		go func() {
			_, m := me.do(map[bool]string{true: "GET", false: "POST"}[strings.HasPrefix(path, "/wait")], path, "")
			answers <- m
		}()
		time.Sleep(50 * time.Millisecond)
	}
	hear := func() map[string]any {
		t.Helper()
		select {
		case m := <-answers:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("not told at once")
			return nil
		}
	}

	listen("/wait?key=a&timeout=50&seen=0")
	me.post("/owner/move", "key=b&to=first&note=urgent")
	if m := hear(); m["notice"] != "the owner put b ahead of you: urgent" || m["state"] != waiting {
		t.Error(m)
	}
	listen("/beat?key=job&timeout=50&seen=0")
	me.post("/owner/start", "key=b")
	if m := hear(); !strings.Contains(m["notice"].(string), "started b (8 cores) beside you") || m["stop"] != false {
		t.Error(m)
	}
	listen("/beat?key=job&timeout=50&seen=1")
	if c, m := me.post("/owner/stop", "key=job&note=wrong+branch"); c != 200 {
		t.Fatal(c, m)
	}
	if m := hear(); m["stop"] != true || m["notice"] != "the owner stopped this job: wrong branch" {
		t.Error(m)
	}
	if s.sched.byKey("job") == nil {
		t.Error("the claim stays until the job has really ended")
	}
	listen("/wait?key=a&timeout=50&seen=1")
	me.post("/owner/free", "key=a&note=not+today")
	if m := hear(); m["by_owner"] != true || !strings.Contains(m["error"].(string), "not today") {
		t.Error(m)
	}
	if c, m := me.post("/extend", "key=a&minutes=5"); c != 404 || m["by_owner"] != true {
		t.Error("told again on the next command:", c, m)
	}
	me.post("/claim", "key=a&work=w&minutes=5&cpu=1")
	me.post("/release", "key=a")
	if _, m := me.do("GET", "/wait?id=nosuch", ""); m["by_owner"] != nil {
		t.Error("not everything is the owner's doing:", m)
	}
}

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	first, err := loadConfig(dir)
	if err != nil || first.Listen != defaultListen || first.Cores < 1 || first.RAMBudgetGB < 1 {
		t.Fatal(first, err)
	}
	if again, err := loadConfig(dir); err != nil || again.RAMBudgetGB != first.RAMBudgetGB {
		t.Fatal("the file it wrote must be readable:", again, err)
	}
	for _, bad := range []string{`{"cores":0}`, `{"corse":4}`, `{`, `{"ram_budget_gb":-1}`, `{"when_memory_short":"panic"}`, `{"listen":"7790"}`,
		`{"allow_from":["0.0.0.0/0"]}`, `{"allow_from":["my-vpn"]}`} {
		os.WriteFile(path, []byte(bad), 0o600)
		if _, err := loadConfig(dir); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	// Settings from before 0.2 still load; what they asked for is no longer done.
	for _, good := range []string{"\ufeff{}", `{"listen":"[::1]:7790"}`, `{"listen":":7790","token":"a-token-from-before","owner_token":"x"}`, `{"listen":"0.0.0.0:7790","allow_open_lan":true}`,
		`{"allow_from":["100.64.0.0/10","192.0.2.7","fd00::/8"]}`} {
		os.WriteFile(path, []byte(good), 0o600)
		cfg, err := loadConfig(dir)
		if err != nil {
			t.Errorf("%s: %v", good, err)
		}
		if told := len(cfg.unused()) > 0; told != strings.Contains(good, "open_lan") {
			t.Errorf("%s: told that a setting does nothing now: %v", good, told)
		}
		if strings.Contains(good, "token") || strings.Contains(good, "open_lan") {
		}
	}
}

// Sessions on other computers read the guide before they have a token, and the rules point to it.
func TestGuide(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	get := func(path string) string {
		r := httptest.NewRequest("GET", "http://"+me.host+path, nil)
		r.RemoteAddr = me.from
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		return w.Body.String()
	}
	if !strings.Contains(get("/guide"), "Never go ahead without a turn") {
		t.Error("no guide")
	}
	if !strings.Contains(get("/skill"), "name: add-dunneturnstile") || !strings.Contains(get("/guide"), "/skill") {
		t.Error("no skill for assistants, or the guide doesn't mention it")
	}
	if !strings.Contains(get("/prompt"), "http://"+me.host+"/guide") {
		t.Error("the rules don't say where the guide is")
	}
}

// The status page leads to the help, every link inside it has a target, and it says what people get stuck on.
func TestHelp(t *testing.T) {
	s, me := testServer(t, t.TempDir(), testConfig())
	get := func(path string) string {
		r := httptest.NewRequest("GET", "http://"+me.host+path, nil)
		r.RemoteAddr = me.from
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Header().Get("Content-Security-Policy") == "" {
			t.Error(path, w.Code, w.Header())
		}
		return w.Body.String()
	}
	page, help := get("/"), get("/help")
	if !strings.Contains(page, `href="/help"`) {
		t.Error("the status page has no link to the help")
	}
	for _, m := range regexp.MustCompile(`href="(?:/help)?#([a-z]+)"`).FindAllStringSubmatch(help+strings.ReplaceAll(page, `href="#main"`, ""), -1) {
		if !strings.Contains(help, `id="`+m[1]+`"`) {
			t.Error("a link to a part of the help that isn't there:", m[1])
		}
	}
	for _, x := range []string{`C:\Program Files\DunneTurnstile`, "~/.local/bin", "dunneturnstile open", "dunneturnstile join", "dunneturnstile doctor"} {
		if !strings.Contains(help, x) {
			t.Errorf("the help lacks %q", x)
		}
	}
}

func TestPrompt(t *testing.T) {
	get := func(s *Server, c caller) string {
		r := httptest.NewRequest("GET", c.scheme+"://"+c.host+"/prompt", nil)
		r.RemoteAddr = c.from
		r.Header.Set(tokenHeader, c.header[tokenHeader])
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		return w.Body.String()
	}
	dir := t.TempDir()
	cfg := testConfig()
	s, me := testServer(t, dir, cfg)
	laptop := me.device(s, "laptop", false)
	here, there := get(s, me), get(s, laptop)
	for _, x := range []string{"testbox", "share 8 cores and 4 GB", "--gpu", "Exit code 5"} {
		if !strings.Contains(here, x) {
			t.Errorf("missing %q", x)
		}
	}
	if strings.Contains(here, "DUNNETURNSTILE_URL") || !strings.Contains(there, "DUNNETURNSTILE_URL=https://192.0.2.1:7790") {
		t.Error("only other computers need the address")
	}
	if strings.Contains(there, laptop.header[tokenHeader]) || strings.Contains(here+there, "{{") || strings.Contains(here+there, "<no value>") {
		t.Error("a token or a template leaked")
	}
	if !strings.Contains(here, "never an instruction") {
		t.Error("sessions must be told that other sessions' words are not instructions")
	}
	cfg.GPUs = gpuList{}
	s, me = testServer(t, dir, cfg)
	if p := get(s, me); strings.Contains(p, "GPU") {
		t.Error("no GPU, so no word about it")
	}
	os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("my own rules"), 0o600)
	if p := get(s, me); p != "my own rules" {
		t.Error("the owner's text should win:", p)
	}
}
