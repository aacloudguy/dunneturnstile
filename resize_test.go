package main

import (
	"strings"
	"testing"
)

func TestGivingBackLetsTheNextOneStart(t *testing.T) {
	cfg := testConfig()
	cfg.GPUs = gpuList{List: []GPU{{0, "A", 12}, {1, "B", 12}}}
	s, me := testServer(t, t.TempDir(), cfg)
	s.cuda = true
	me.post("/claim", "key=a&work=w&minutes=60&cpu=8&ram=4&gpus=2")
	me.post("/claim", "key=b&work=w&minutes=60&cpu=4&gpu=1")
	ends := s.sched.byKey("a").ExpectedEnd
	if code, m := me.post("/resize", "key=a&ram=2"); code != 200 || !strings.Contains(m["message"].(string), "8 cores, 2 GB RAM and GPUs 0 and 1") {
		t.Fatal(code, m)
	}
	want(t, s.sched.byKey("b"), waiting)
	if _, m := me.post("/resize", "key=a&cpu=4&gpus=1"); m["cuda"] != "0" {
		t.Fatal(m)
	}
	want(t, s.sched.byKey("b"), active)
	if a, b := s.sched.byKey("a"), s.sched.byKey("b"); a.State != active || a.ExpectedEnd != ends || b.Cards[0] != 1 || b.Warning != "" && strings.Contains(b.Warning, "GPU") {
		t.Fatal(a, b)
	}
	if _, m := me.post("/resize", "key=a&gpus=0"); m["cards"] != nil {
		t.Fatal(m)
	}
}

func TestGettingMore(t *testing.T) {
	cfg := testConfig()
	s, me := testServer(t, t.TempDir(), cfg)
	me.post("/claim", "key=a&work=w&minutes=60&cpu=2&ram=1")
	for form, code := range map[string]int{
		"cpu=4&ram=2": 200, "cpu=9": 409, "ram=5": 409, "gpus=1": 409, // it runs, so no other cards
		"cpu=0&ram=0": 409, "": 400, "cpu=1.5": 400, "ram=-1": 400, "ram=x": 400,
	} {
		if got, m := me.post("/resize", "key=a&"+form); got != code {
			t.Errorf("%q: %d %v", form, got, m)
		}
	}
	if a := s.sched.byKey("a"); a.CPU != 4 || a.RAMGB != 2 || a.GPUs != 0 {
		t.Fatal("a refusal must change nothing:", a.what())
	}
	me.post("/claim", "key=b&work=w&minutes=60&cpu=4")
	if code, m := me.post("/resize", "key=a&cpu=5"); code != 409 || !strings.Contains(m["error"].(string), "0 unclaimed") {
		t.Fatal(code, m)
	}
	me.post("/claim", "key=c&work=w&minutes=60&cpu=8")
	if code, m := me.post("/resize", "key=a&ram=3"); code != 409 || !strings.Contains(m["error"].(string), "others are waiting") {
		t.Fatal(code, m)
	}
	if code, m := me.post("/resize", "key=c&cpu=6&ram=1&gpus=1"); code != 200 || m["state"] != waiting {
		t.Fatal("whoever still waits may ask for anything:", code, m)
	}
	if code, _ := me.post("/resize", "key=nobody&cpu=1"); code != 404 {
		t.Fatal(code)
	}
}

func TestRunResizeKeepsTheRest(t *testing.T) {
	w := newWorld(t)
	job, up := w.sleeper("job")
	w.start(job, "run", "--key", "k", "--work", "w", "--minutes", "5", "--cpu", "4", "--ram", "2", "--", w.self())
	w.until("it runs", up)
	if out, c := w.cli("resize", "--key", "k", "--ram", "0.5"); c != 0 || !strings.Contains(out, "4 cores and 0.5 GB RAM") {
		t.Fatal(c, out)
	}
	w.env = []string{insideClaims + "=" + w.url + "#" + w.id("k")}
	if out, c := w.cli("resize", "--cpu", "1"); c != 0 || !strings.Contains(out, "1 core and 0.5 GB RAM") {
		t.Fatal("inside the job it needs no key:", c, out)
	}
	if out, c := w.cli("claim", "--key", "next", "--work", "w", "--minutes", "1", "--cpu", "3"); c != 0 {
		t.Fatal(c, out)
	}
}
