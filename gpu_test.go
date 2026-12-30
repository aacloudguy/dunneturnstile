package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// threeCards has a small, a big and another small card.
func threeCards() *Sched {
	return &Sched{Cores: 16, BudgetGB: 32, GPUs: []GPU{{0, "small", 12}, {1, "big", 24}, {2, "small", 12}}}
}

func addCards(s *Sched, key string, n int, each, minutes float64, now time.Time) *Claim {
	c := add(s, key, 0, 0, minutes, now)
	c.GPUs, c.GPUMem = n, each
	return c
}

func got(t *testing.T, c *Claim, cards ...int) {
	t.Helper()
	if c.State != active || !slices.Equal(c.Cards, cards) {
		t.Fatalf("%s is %s with %v (%s), want %v", c.Key, c.State, c.Cards, c.Reason, cards)
	}
}

func TestEachJobGetsItsOwnCard(t *testing.T) {
	s := threeCards()
	a, b, c, d := addCards(s, "a", 1, 0, 60, t0), addCards(s, "b", 1, 0, 60, t0), addCards(s, "c", 1, 0, 60, t0), addCards(s, "d", 1, 0, 60, t0)
	s.schedule(t0, plenty)
	got(t, a, 0) // the small ones first, so that the big one stays free
	got(t, b, 2)
	got(t, c, 1)
	want(t, d, waiting)
	if d.Reason != "needs 1 GPU, 0 free" {
		t.Fatal(d.Reason)
	}
	s.remove(b)
	s.schedule(t0, plenty)
	got(t, d, 2)
}

func TestCardsBySizeAndNumber(t *testing.T) {
	s := threeCards()
	big := addCards(s, "big", 1, 20, 60, t0)
	pair := addCards(s, "pair", 2, 12, 60, t0)
	s.schedule(t0, plenty)
	got(t, big, 1)
	got(t, pair, 0, 2)
	big2 := addCards(s, "big2", 1, 20, 60, t0)
	s.remove(pair)
	s.schedule(t0, plenty)
	want(t, big2, waiting) // the free ones are too small
	if big2.Reason != "needs 1 GPU with 20 GB, 0 free" {
		t.Fatal(big2.Reason)
	}
}

func TestNobodyTakesTheCardThatTheFirstInLineNeeds(t *testing.T) {
	s := threeCards()
	addCards(s, "a", 1, 0, 30, t0) // card 0
	s.schedule(t0, plenty)
	head := addCards(s, "head", 3, 0, 60, t0)
	long, short := addCards(s, "long", 1, 0, 600, t0), addCards(s, "short", 1, 0, 20, t0)
	s.schedule(t0, plenty)
	want(t, head, waiting)
	want(t, long, waiting)
	got(t, short, 2)

	s = threeCards()
	a := addCards(s, "a", 1, 20, 30, t0) // the big one
	s.schedule(t0, plenty)
	head = addCards(s, "head", 1, 20, 60, t0)
	long = addCards(s, "long", 2, 0, 600, t0) // beside the big one it is in nobody's way
	s.schedule(t0, plenty)
	got(t, long, 0, 2)
	s.remove(a)
	s.schedule(t0, plenty)
	got(t, head, 1)

	// Two cards are free now, and the first in line will want one of them: a long job gets the other.
	s = threeCards()
	addCards(s, "a", 1, 0, 30, t0) // card 0
	busy := add(s, "busy", 16, 0, 30, t0)
	s.schedule(t0, plenty)
	head = addCards(s, "head", 1, 0, 60, t0)
	head.CPU = 1
	long = addCards(s, "long", 1, 0, 600, t0)
	s.schedule(t0, plenty)
	want(t, head, waiting)
	want(t, long, active)
	s.remove(busy)
	s.schedule(t0, plenty)
	want(t, head, active)
	if head.Cards[0] == long.Cards[0] {
		t.Fatal("both have card", head.Cards)
	}
}

func TestOwnerPlaysOnOneCard(t *testing.T) {
	s := threeCards()
	env := Env{FreeRAMGB: 30, OwnerUse: map[int]string{1: "game"}}
	a, big := addCards(s, "a", 2, 0, 60, t0), addCards(s, "big", 1, 20, 60, t0)
	s.schedule(t0, env)
	got(t, a, 0, 2)
	want(t, big, waiting)
	if !strings.Contains(big.Reason, "the owner is using GPU 1: game") {
		t.Fatal(big.Reason)
	}
	s.force(big, t0, env, "")
	got(t, big, 1)
	if big.Warning == "" || a.Notices != 1 {
		t.Fatal(big.Warning, a.Notices)
	}
}

func TestLocalJobStopsOnlyTheRemoteJobOnItsCard(t *testing.T) {
	s := threeCards()
	s.LocalFirst, s.LocalStops = true, true
	big, small, small2 := addCards(s, "big", 1, 20, 60, t0), addCards(s, "small", 1, 0, 60, t0), addCards(s, "small2", 1, 0, 60, t0)
	s.schedule(t0, plenty)
	l := addCards(s, "l", 1, 20, 60, t0)
	l.Local = true
	s.makeRoom(t0, plenty)
	if !big.StopAsked || small.StopAsked || small2.StopAsked {
		t.Fatal("only the big card helps:", big.StopAsked, small.StopAsked, small2.StopAsked)
	}
}

func TestImpossibleClaimHoldsUpNobody(t *testing.T) {
	s := threeCards()
	lost := addCards(s, "lost", 4, 0, 60, t0) // from before a card was taken out
	next := addCards(s, "next", 3, 0, 600, t0)
	s.schedule(t0, plenty)
	want(t, lost, waiting)
	want(t, next, active)
}

func TestClaimingCards(t *testing.T) {
	cfg := testConfig()
	cfg.AllowOpenLAN = true
	cfg.GPUs = gpuList{List: []GPU{{0, "A", 12}, {1, "B", 24}}}
	dir := t.TempDir()
	s, me := testServer(t, dir, cfg)
	s.cuda = true
	for _, bad := range []string{"gpus=3", "gpu_gb=48", "gpus=2&gpu_gb=20", "gpus=0.5", "gpus=-1"} {
		if code, m := me.post("/claim", "key=x&work=w&minutes=5&"+bad); code != 400 {
			t.Error(bad, code, m)
		}
	}
	_, m := me.post("/claim", "key=a&work=w&minutes=5&gpu_gb=20")
	if m["cuda"] != "1" || !strings.Contains(m["message"].(string), "GRANTED: GPU 1.") {
		t.Fatal(m)
	}
	_, m = me.device(s, "laptop", false).post("/claim", "key=b&work=w&minutes=5&gpu=1")
	if m["cuda"] != nil || m["cards"] == nil {
		t.Fatal("another computer's own cards are not ours to choose:", m)
	}
	me.post("/release", "key=b")
	if _, m = me.post("/claim", "key=all&work=w&minutes=5&all=1"); m["state"] != waiting {
		t.Fatal(m)
	}
	s, _ = testServer(t, dir, cfg) // a restart
	if c := s.sched.byKey("a"); !slices.Equal(c.Cards, []int{1}) {
		t.Fatal(c.Cards)
	}
	s.noGPUs = true
	if code, _ := (caller{t, s.routes(), me.from, me.host, nil, "http"}).post("/claim", "key=z&work=w&minutes=5&gpu=1"); code != 503 {
		t.Fatal("unread is not the same as none:", code)
	}
}

func TestGPUSetting(t *testing.T) {
	for text, ok := range map[string]bool{
		`"auto"`: true, `[]`: true, `[{"index":1,"name":"x","memory_gb":24}]`: true,
		`true`: false, `null`: false, `"none"`: false, `[{"indx":1}]`: false, `[{"index":0},{"index":0}]`: false, `[{"index":-1}]`: false,
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"gpus":`+text+`}`), 0o600)
		cfg, err := loadConfig(dir)
		if (err == nil) != ok {
			t.Errorf("%s: %v", text, err)
			continue
		}
		if b, _ := json.Marshal(cfg.GPUs); ok && !strings.HasPrefix(string(b), text[:2]) {
			t.Errorf("%s was written as %s", text, b)
		}
	}
}

func TestParseGPUs(t *testing.T) {
	g := parseGPUs("0, NVIDIA GeForce RTX 3080 Ti, 12288\r\n1, NVIDIA GeForce RTX 4090, 24564\n2, Odd, name, [N/A]\n\n")
	if len(g) != 3 || g[0] != (GPU{0, "NVIDIA GeForce RTX 3080 Ti", 12}) || g[1].MemoryGB != 24 || g[2] != (GPU{2, "Odd, name", 0}) {
		t.Fatal(g)
	}
}

func TestRunTellsTheJobItsCards(t *testing.T) {
	w := newWorld(t)
	w.stopService()
	path := filepath.Join(w.dir, "config.json")
	b, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(b), `"gpus":[]`, `"gpus":[{"index":0,"memory_gb":8},{"index":3,"memory_gb":8}]`, 1)), 0o600)
	w.startService()
	file := filepath.Join(w.dir, "seen")
	cmd, out := w.start("cards "+file, "run", "--key", "k", "--work", "w", "--minutes", "1", "--gpus", "2", "--", os.Args[0])
	if c := code(t, cmd, out); c != 0 {
		t.Fatal(c, out)
	}
	if seen, _ := os.ReadFile(file); string(seen) != "0,3" {
		t.Fatalf("the job saw %q", seen)
	}
}
