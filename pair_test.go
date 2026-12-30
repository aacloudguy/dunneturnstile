package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sharedConfig() Config {
	cfg := testConfig()
	cfg.Listen = "0.0.0.0:7790"
	return cfg
}

func TestTheAddressToShowComesFirst(t *testing.T) {
	all := []string{"172.20.0.1", "192.168.1.20", "192.168.56.1"}
	for first, want := range map[string]string{
		"192.168.1.20": "192.168.1.20 172.20.0.1 192.168.56.1", "172.20.0.1": "172.20.0.1 192.168.1.20 192.168.56.1", "203.0.113.5": "172.20.0.1 192.168.1.20 192.168.56.1",
	} {
		if got := strings.Join(putFirst(all, first), " "); got != want {
			t.Errorf("%s first: %s", first, got)
		}
	}
	if strings.Join(all, " ") != "172.20.0.1 192.168.1.20 192.168.56.1" {
		t.Error("the list itself was changed")
	}
}

func TestPairing(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	s, me := testServer(t, t.TempDir(), sharedConfig())
	if code, m := me.do("GET", "/owner/devices", ""); code != 200 || m["devices"] == nil || m["refused"] == nil {
		t.Fatal("before anyone was added or turned away, the page needs empty lists:", code, m)
	}
	device := me.remote()
	newCode := func(form string) string {
		t.Helper()
		code, m := me.post("/owner/pair", form)
		c, _ := m["code"].(string)
		if code != 200 || len(c) != 12 || !strings.Contains(m["message"].(string), c[:4]+" "+c[4:8]+" "+c[8:]) || !codeFits(c, s.fingerprint) {
			t.Fatal(code, m)
		}
		if join, _ := m["join"].(string); join != "" && (!strings.Contains(join, c) || !strings.Contains(join, hex.EncodeToString(s.fingerprint))) {
			t.Fatal("the line to paste must carry the code and the whole fingerprint:", join)
		}
		if at, _ := m["addresses"].([]any); len(at) > 0 && m["url"] != "https://"+at[0].(string)+":7790" {
			t.Fatal("the address to join must be the one that \"join\" keeps:", m["url"])
		}
		return c
	}
	wrong := func(c string) string { return string('0'+(c[0]-'0'+1)%10) + c[1:] }

	if code, _ := device.post("/pair", "code=000000000000"); code != 410 {
		t.Fatal("without a code nobody pairs, got", code)
	}
	c := newCode("")
	if code, m := device.post("/pair", "code="+wrong(c)); code != 403 || m["token"] != nil {
		t.Fatal(code, m)
	}
	if code, m := device.post("/pair", "code="+c[:6]); code != 403 || m["token"] != nil {
		t.Fatal("half a code:", code, m)
	}
	code, m := device.post("/pair", "code="+c[:4]+"+"+c[4:8]+"-"+c[8:]+"&name=my+iPad%1b[0m") // people type the spaces too
	if code != 200 || m["server"] != "testbox" || m["device"] != "my iPad[0m" || m["owner"] != false || m["fingerprint"] != hex.EncodeToString(s.fingerprint) {
		t.Fatal(code, m)
	}
	token := m["token"].(string)
	pad := me.remote(tokenHeader, token)
	if code, st := pad.do("GET", "/status", ""); code != 200 || st["owner_controls"] != "no" {
		t.Fatal("the token should work, without the controls:", code, st)
	}
	if code, m := device.post("/pair", "code="+c); code != 410 || m["token"] != nil {
		t.Fatal("a code works once:", code, m)
	}

	// Each device gets a token of its own, and the owner decides which gets the controls.
	c = newCode("owner=1")
	_, m = device.post("/pair", "code="+c+"&name=my+iPad")
	if m["token"] == token || m["owner"] != true || m["device"] != "my iPad[0m (2)" && m["device"] != "my iPad" {
		t.Fatal(m)
	}
	if code, st := me.remote(tokenHeader, m["token"].(string)).do("GET", "/status", ""); code != 200 || st["owner_controls"] != "yes" {
		t.Fatal(code, st)
	}

	s.door = doorLog{}
	c = newCode("")
	for i := 1; i <= pairingTries; i++ {
		want := 403
		if i == pairingTries {
			want = 410
		}
		if code, _ := device.post("/pair", "code="+wrong(c)); code != want {
			t.Fatal("try", i, "got", code)
		}
	}
	if code, _ := device.post("/pair", "code="+c); code != 410 {
		t.Fatal("too many wrong tries end a code, got", code)
	}
	for range maxStrikes {
		newCode("")
		device.post("/pair", "code="+wrong(c))
	}
	c = newCode("")
	if code, _ := device.post("/pair", "code="+c); code != 429 {
		t.Fatal("an address that keeps guessing must wait, got", code)
	}
	other := device
	other.from = "192.0.2.8:50000"

	s.pair.until = utc().Add(-time.Second)
	if code, _ := other.post("/pair", "code="+c); code != 410 {
		t.Fatal("a code ends, got", code)
	}
	old := newCode("")
	if c = newCode(""); c != old {
		if code, _ := other.post("/pair", "code="+old); code != 403 {
			t.Fatal("a new code replaces the old one, got", code)
		}
	}
	b, _ := os.ReadFile(filepath.Join(s.dir, "devices.json"))
	for _, secret := range []string{token, c, old} {
		if strings.Contains(logged.String()+string(b), secret) {
			t.Fatal("a code or a token was logged or kept")
		}
	}
}

// The second half of a code depends on the certificate, so another certificate doesn't fit it.
func TestCodeBelongsToTheCertificate(t *testing.T) {
	a, _ := testServer(t, t.TempDir(), sharedConfig())
	b, _ := testServer(t, t.TempDir(), sharedConfig())
	if bytes.Equal(a.fingerprint, b.fingerprint) || len(a.fingerprint) != 32 {
		t.Fatal("every service has its own certificate")
	}
	// The worked example of the guide, for whoever writes this in another language.
	fp, _ := hex.DecodeString("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if got := codeCheck("123456", fp); got != "869200" {
		t.Fatal("the guide's example no longer holds:", got)
	}
	if !codeFits("123456869200", fp) || codeFits("123456869200", a.fingerprint) || codeFits("123457869200", fp) || codeFits("123456", fp) {
		t.Fatal("codeFits")
	}
	fits := 0
	for i := range 2000 {
		first := fmt.Sprintf("%06d", i)
		if codeFits(first+codeCheck(first, a.fingerprint), b.fingerprint) {
			fits++
		}
	}
	if fits > 2 {
		t.Fatal("codes for one certificate fit another far too often:", fits)
	}
	again, _ := testServer(t, a.dir, sharedConfig())
	if !bytes.Equal(a.fingerprint, again.fingerprint) {
		t.Fatal("a restart must keep the certificate, or every device would have to be added again")
	}
}

func TestPairingIsTheOwners(t *testing.T) {
	s, me := testServer(t, t.TempDir(), sharedConfig())
	for _, c := range []caller{me.device(s, "laptop", false), me.session()} {
		if code, m := c.post("/owner/pair", ""); code != 403 || m["code"] != nil {
			t.Fatal("only the owner makes a code:", code, m)
		}
	}
	_, m := me.post("/owner/pair", "")
	// Web pages stay out, with the right code too.
	form := "code=" + m["code"].(string)
	for _, h := range [][]string{{"Origin", "http://evil.example"}, {"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}} {
		if code, m := me.remote(h...).post("/pair", form); code != 403 || m["token"] != nil {
			t.Fatal(h, code, m)
		}
	}
	other := me.remote()
	other.host = "evil.example"
	if code, m := other.post("/pair", form); code != 403 || m["token"] != nil {
		t.Fatal(code, m)
	}
	plain := me.remote()
	plain.scheme = "http"
	if code, m := plain.post("/pair", form); code != 401 || m["token"] != nil {
		t.Fatal("a code over plain HTTP:", code, m)
	}
	if code, _ := me.remote().post("/claim", "key=a&work=w&minutes=1&cpu=1"); code != 401 {
		t.Fatal("everything else still needs the token, got", code)
	}
}

func TestPairingNeedsSharing(t *testing.T) {
	_, me := testServer(t, t.TempDir(), testConfig())
	if code, m := me.post("/owner/pair", ""); code != 409 || !strings.Contains(m["error"].(string), "installer") {
		t.Fatal(code, m)
	}
}

func TestShareOnNetwork(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	os.WriteFile(path, []byte(`{"listen": "127.0.0.1:7999", "cores": 3, "local_first": true, "gpus": [{"index": 1, "name": "X", "memory_gb": 24}], "hosts": {"192.0.2.7": "laptop"}}`), 0o600)
	if _, err := shareOnNetwork(dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "0.0.0.0:7999" || cfg.Token != "" || !cfg.shared() {
		t.Fatal("not shared:", cfg.Listen)
	}
	if cfg.Cores != 3 || !cfg.LocalFirst || cfg.Hosts["192.0.2.7"] != "laptop" || len(cfg.GPUs.List) != 1 || cfg.GPUs.List[0].MemoryGB != 24 {
		t.Fatal("other settings changed:", cfg)
	}
	if closed, err := stopSharing(dir); err != nil || closed.Listen != "127.0.0.1:7999" || closed.Cores != 3 || closed.shared() {
		t.Fatal("closing it again changes only listen:", closed.Listen, err)
	}
	if fresh, err := shareOnNetwork(filepath.Join(dir, "new")); err != nil || !fresh.shared() {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(`{"listen": "192.0.2.1:7790"}`), 0o600)
	if kept, err := shareOnNetwork(dir); err != nil || kept.Listen != "192.0.2.1:7790" {
		t.Fatal("an address of the owner's choice stays:", kept.Listen, err)
	}
	if st, err := os.Stat(path); err != nil || (st.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatal("the settings must be the owner's alone:", st.Mode(), err)
	}
}
