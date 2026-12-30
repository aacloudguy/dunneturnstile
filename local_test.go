package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func localSched(stops bool) *Sched {
	return &Sched{Cores: 8, BudgetGB: 8, LocalFirst: true, LocalStops: stops}
}

func enter(s *Sched, key string, local bool, cpu int, minutes float64, now time.Time) *Claim {
	c := &Claim{ID: key, Key: key, Host: "h", Local: local, CPU: cpu, Minutes: minutes, State: waiting, Acked: true, Created: now, LastSeen: now}
	s.enter(c)
	s.makeRoom(now, plenty)
	s.schedule(now, plenty)
	return c
}

func TestLocalJobsGoFirst(t *testing.T) {
	s := localSched(false)
	running := enter(s, "running", false, 8, 60, t0)
	r := enter(s, "r1", false, 8, 60, t0)
	enter(s, "r2", false, 8, 60, t0)
	enter(s, "l1", true, 8, 60, t0)
	enter(s, "l2", true, 8, 60, t0)
	if o := order(s); o != "l1 l2 r1 r2" {
		t.Fatal(o)
	}
	if r.Notices != 2 || !strings.Contains(r.Notice, "l2 goes ahead of you") {
		t.Fatal(r.Notices, r.Notice)
	}
	if want(t, running, active); running.StopAsked {
		t.Fatal("going first doesn't stop anyone")
	}
	s.LocalFirst = false
	enter(s, "l3", true, 8, 60, t0)
	if o := order(s); o != "l1 l2 r1 r2 l3" {
		t.Fatal("off means first come, first served:", o)
	}
}

func TestLocalJobStopsNoMoreThanItNeeds(t *testing.T) {
	s := localSched(true)
	old := enter(s, "old", false, 3, 60, t0)
	mid := enter(s, "mid", false, 3, 60, t0.Add(time.Minute))
	last := enter(s, "last", false, 2, 60, t0.Add(2*time.Minute))
	now := t0.Add(10 * time.Minute)
	l := enter(s, "l", true, 4, 60, now)
	want(t, l, waiting) // until they are really gone
	if old.StopAsked || !mid.StopAsked || !last.StopAsked {
		t.Fatal("the newest should go, the oldest stay:", old.StopAsked, mid.StopAsked, last.StopAsked)
	}
	if !strings.Contains(mid.Notice, "l needs the room") {
		t.Fatal(mid.Notice)
	}
	if n := enter(s, "sneak", false, 0, 1, now); n.StopAsked {
		t.Fatal("waiting claims are not stopped")
	}
	s.remove(mid)
	s.remove(last)
	s.schedule(now, plenty)
	want(t, l, active)
	want(t, old, active)
}

func TestNothingIsStoppedInVain(t *testing.T) {
	s := localSched(true)
	enter(s, "mine", true, 6, 60, t0)
	r := enter(s, "r", false, 2, 60, t0)
	l := enter(s, "l", true, 4, 60, t0) // needs what my other job holds
	if want(t, l, waiting); r.StopAsked {
		t.Fatal("stopping r would not have helped")
	}
	if small := enter(s, "small", true, 2, 1, t0); small.State != waiting || !r.StopAsked {
		t.Fatal("a second local job may still need r to go:", small.State, r.StopAsked)
	}

	s = localSched(true)
	r = enter(s, "r", false, 4, 60, t0)
	if l := enter(s, "l", true, 4, 60, t0); l.State != active || r.StopAsked {
		t.Fatal("both fit")
	}

	s = localSched(true)
	r = enter(s, "r", false, 8, 60, t0)
	r.Forced = true
	if enter(s, "l", true, 4, 60, t0); r.StopAsked {
		t.Fatal("the owner started r by hand")
	}

	s = localSched(true)
	l = enter(s, "l", true, 8, 60, t0)
	if enter(s, "l2", true, 8, 60, t0); l.StopAsked {
		t.Fatal("local jobs don't stop each other")
	}
}

func TestStoppedJobLeavesNoGapForOthers(t *testing.T) {
	s := localSched(true)
	enter(s, "r", false, 4, 60, t0)
	l := enter(s, "l", true, 8, 60, t0)
	r2 := enter(s, "r2", false, 4, 20, t0) // shorter than r had left, but r is leaving
	want(t, r2, waiting)
	want(t, l, waiting)
}

func TestLocalJobStopsRemoteGPUAndMemoryUse(t *testing.T) {
	s := &Sched{Cores: 8, BudgetGB: 20, MinFreeGB: 1, WaitForMemory: true, GPUs: []GPU{{}}, LocalFirst: true, LocalStops: true}
	r := &Claim{ID: "r", Key: "r", GPUs: 1, RAMGB: 6, Minutes: 60, State: waiting, Acked: true}
	s.enter(r)
	s.schedule(t0, plenty)
	now := t0.Add(time.Hour)
	l := &Claim{ID: "l", Key: "l", Local: true, RAMGB: 6, Minutes: 60, State: waiting, Acked: true}
	s.enter(l)
	if s.makeRoom(now, Env{FreeRAMGB: 4}); !r.StopAsked {
		t.Fatal("r holds the memory that l needs")
	}
	r.StopAsked, r.StopBy = false, time.Time{}
	l.RAMGB, l.GPUs = 0, 1
	if s.makeRoom(now, Env{FreeRAMGB: 30, OwnerUse: map[int]string{0: "a game"}}); r.StopAsked {
		t.Fatal("the owner's game would still hold the GPU")
	}
	if s.makeRoom(now, plenty); !r.StopAsked {
		t.Fatal("r holds the GPU")
	}
}

func TestUncollectedTurnGoesBackInLine(t *testing.T) {
	s := localSched(true)
	r := enter(s, "r", false, 8, 60, t0)
	r.Acked = false
	enter(s, "r2", false, 8, 60, t0)
	l := enter(s, "l", true, 8, 60, t0)
	want(t, l, active)
	if want(t, r, waiting); r.StopAsked || order(s) != "r r2" {
		t.Fatal(r.StopAsked, order(s))
	}
}

func TestSilentJobLosesItsClaim(t *testing.T) {
	cfg := testConfig()
	cfg.LocalFirst, cfg.LocalStops, cfg.AllowOpenLAN = true, true, true
	s, me := testServer(t, t.TempDir(), cfg)
	away := me.device(s, "laptop", false)
	_, r := away.post("/claim", "key=r&work=w&minutes=60&cpu=8")
	if _, m := me.post("/claim", "key=l&work=w&minutes=5&cpu=8"); m["state"] != waiting {
		t.Fatal(m)
	}
	if _, m := away.post("/extend", "key=r&minutes=60"); m["stop"] != true || !strings.HasPrefix(m["message"].(string), "STOP:") {
		t.Fatal("whatever it asks, it is told to stop:", m)
	}
	s.mu.Lock()
	s.sched.byKey("r").StopBy = utc().Add(-time.Second)
	s.step()
	s.mu.Unlock()
	if code, m := away.post("/beat", "id="+r["id"].(string)); code != 404 || m["by_owner"] != true || m["stop"] != true || !strings.Contains(m["error"].(string), "l needed the room") {
		t.Fatal(code, m)
	}
	if _, m := me.do("GET", "/wait?key=l", ""); m["state"] != active || !strings.Contains(m["warning"].(string), "may still be running") {
		t.Fatal(m)
	}
}

func TestWhoIsLocal(t *testing.T) {
	cfg := testConfig()
	cfg.Hosts = map[string]string{"192.0.2.9": "laptop"}
	s, me := testServer(t, t.TempDir(), cfg)
	me.post("/claim", "key=a&work=w&minutes=5&cpu=1")
	me.post("/claim", "key=b&work=w&minutes=5&cpu=1&ssh=192.0.2.9")
	me.device(s, "pad", false).post("/claim", "key=c&work=w&minutes=5&cpu=1&host=testbox&local=1")
	for key, local := range map[string]bool{"a": true, "b": false, "c": false} {
		if c := s.sched.byKey(key); c.Local != local {
			t.Errorf("%s: local is %v", key, c.Local)
		}
	}
	if h := s.sched.byKey("b").Host; h != "laptop over ssh" {
		t.Error(h)
	}
}

func TestRulesSayWhoGoesFirst(t *testing.T) {
	for _, on := range []bool{false, true} {
		cfg := testConfig()
		cfg.LocalFirst, cfg.LocalStops = on, on
		s, _ := testServer(t, t.TempDir(), cfg)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "http://127.0.0.1/prompt", nil)
		r.RemoteAddr = "127.0.0.1:50000"
		s.routes().ServeHTTP(w, r)
		if got := strings.Contains(w.Body.String(), "save your progress often"); got != on {
			t.Errorf("setting %v, told %v", on, got)
		}
	}
	cfg := testConfig()
	cfg.LocalStops = true
	if cfg.check() == nil {
		t.Error("stopping without going first makes no sense")
	}
}

func TestRunLocalJobStopsRemoteOne(t *testing.T) {
	w := newWorld(t)
	w.stopService()
	path := filepath.Join(w.dir, "config.json")
	b, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(b), "{", `{"local_first":true,"local_stops_remote":true,`, 1)), 0o600)
	w.startService()

	job, up := w.sleeper("remote")
	w.env = []string{"SSH_CONNECTION=192.0.2.9 5000 192.0.2.1 22"}
	remote, remoteOut := w.run("remote", job)
	w.until("the remote job runs", up)
	w.env = []string{"SSH_CONNECTION="}
	local, localOut := w.run("local", "exit 0")
	if c := code(t, remote, remoteOut); c != ownerStopped || !strings.Contains(remoteOut.String(), "OWNER: this job must stop: local needs the room") {
		t.Fatal("remote:", c, remoteOut)
	}
	if c := code(t, local, localOut); c != 0 {
		t.Fatal("local:", c, localOut)
	}
}
