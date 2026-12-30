package main

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func newSched() *Sched { return &Sched{Cores: 8, BudgetGB: 4, MinFreeGB: 0.5} }

// bigSched is a GPU computer that waits for free memory.
func bigSched() *Sched {
	return &Sched{Cores: 16, BudgetGB: 20, MinFreeGB: 2, WaitForMemory: true, GPUs: []GPU{{}}}
}

var plenty = Env{FreeRAMGB: 30}

func add(s *Sched, key string, cpu int, ram, minutes float64, now time.Time) *Claim {
	c := &Claim{ID: key, Key: key, CPU: cpu, RAMGB: ram, Minutes: minutes, State: waiting, Acked: true, Created: now, LastSeen: now}
	s.Claims = append(s.Claims, c)
	return c
}

func addGPU(s *Sched, key string, ram, minutes float64, now time.Time) *Claim {
	c := add(s, key, 0, ram, minutes, now)
	c.GPUs = 1
	return c
}

func want(t *testing.T, c *Claim, state string) {
	t.Helper()
	if c.State != state {
		t.Fatalf("%s is %s (%s), want %s", c.Key, c.State, c.Reason, state)
	}
}

func order(s *Sched) string {
	var keys []string
	for _, c := range s.Claims {
		if c.State == waiting {
			keys = append(keys, c.Key)
		}
	}
	return strings.Join(keys, " ")
}

func TestSideBySide(t *testing.T) {
	s := newSched()
	a, b, c := add(s, "a", 4, 2, 60, t0), add(s, "b", 4, 2, 60, t0), add(s, "c", 1, 0, 60, t0)
	s.schedule(t0, plenty)
	want(t, a, active)
	want(t, b, active)
	want(t, c, waiting)
	s.remove(a)
	s.schedule(t0, plenty)
	want(t, c, active)
}

func TestCoresRAMAndGPUSideBySide(t *testing.T) {
	s := bigSched()
	g, r, c := addGPU(s, "gpu", 0, 60, t0), add(s, "ram", 0, 20, 60, t0), add(s, "cpu", 16, 0, 60, t0)
	s.schedule(t0, plenty)
	want(t, g, active)
	want(t, r, active)
	want(t, c, active)
}

// Budgets in tenths of a GB must not fail on the way computers add fractions.
func TestFractionsOfRAMAddUp(t *testing.T) {
	s := &Sched{Cores: 8, BudgetGB: 0.3}
	add(s, "a", 0, 0.1, 5, t0)
	add(s, "b", 0, 0.1, 5, t0)
	c := add(s, "c", 0, 0.1, 5, t0)
	s.schedule(t0, plenty)
	want(t, c, active)
}

// A job that wants the whole computer gets it: nothing long may keep passing it.
func TestWholeComputer(t *testing.T) {
	s := newSched()
	a := add(s, "a", 4, 1, 30, t0)
	all := add(s, "all", 8, 3, 15, t0)
	short, long := add(s, "short", 4, 1, 10, t0), add(s, "long", 1, 0, 300, t0)
	s.schedule(t0, plenty)
	want(t, a, active)
	want(t, all, waiting)
	want(t, short, active)
	want(t, long, waiting)
	if !short.JumpedLine || a.JumpedLine {
		t.Fatal("only the short job jumped the line")
	}
	s.remove(short)
	s.schedule(t0.Add(25*time.Minute), plenty)
	want(t, all, waiting)
	want(t, long, waiting)
	s.remove(a)
	s.schedule(t0.Add(30*time.Minute), plenty)
	want(t, all, active)
	want(t, long, waiting)
}

// A has the GPU, B has RAM, C needs both, D is short and passes C.
func TestShortJobJumpsTheLine(t *testing.T) {
	s := bigSched()
	a, b := addGPU(s, "A", 0, 30, t0), add(s, "B", 0, 8, 60, t0)
	c := addGPU(s, "C", 16, 60, t0)
	d, long := add(s, "D", 0, 8, 10, t0), add(s, "long", 0, 8, 300, t0)
	s.schedule(t0, plenty)
	want(t, a, active)
	want(t, b, active)
	want(t, c, waiting)
	want(t, d, active)
	want(t, long, waiting)
	s.remove(a) // the GPU alone is not enough for C, and "long" still may not pass
	s.schedule(t0.Add(20*time.Minute), plenty)
	want(t, c, waiting)
	want(t, long, waiting)
	s.remove(b)
	s.remove(d)
	s.schedule(t0.Add(30*time.Minute), plenty)
	want(t, c, active)
}

func TestLongJobMayPassIfEnoughIsLeft(t *testing.T) {
	s := newSched()
	add(s, "a", 6, 1, 30, t0)
	head := add(s, "head", 4, 1, 60, t0)
	fits, not := add(s, "fits", 2, 1, 600, t0), add(s, "not", 2, 1, 600, t0)
	s.schedule(t0, plenty)
	want(t, head, waiting)
	want(t, fits, active)
	want(t, not, waiting)

	s = bigSched()
	addGPU(s, "A", 0, 30, t0)
	head, fits = addGPU(s, "head", 4, 60, t0), add(s, "long", 0, 10, 600, t0)
	s.schedule(t0, plenty)
	want(t, head, waiting)
	want(t, fits, active)
}

func TestSecondGPUJobNeverRunsAlongside(t *testing.T) {
	s := bigSched()
	addGPU(s, "A", 0, 30, t0)
	b := addGPU(s, "B", 0, 1, t0)
	s.schedule(t0, plenty)
	want(t, b, waiting)
}

func TestOwnerBlocksOnlyTheGPU(t *testing.T) {
	s := bigSched()
	g, r := addGPU(s, "g", 0, 5, t0), add(s, "r", 4, 4, 500, t0)
	s.schedule(t0, Env{FreeRAMGB: 30, OwnerUse: map[int]string{0: "game"}})
	want(t, g, waiting)
	want(t, r, active)
}

func TestShortMemoryWarns(t *testing.T) {
	s := newSched()
	a, b := add(s, "a", 2, 2, 30, t0), add(s, "b", 2, 2, 30, t0)
	s.schedule(t0, Env{FreeRAMGB: 3})
	want(t, a, active)
	want(t, b, waiting) // a hasn't taken its memory yet, but it is counted
	if a.Warning != "" {
		t.Fatalf("a fits, but was warned: %s", a.Warning)
	}
	s.schedule(t0.Add(10*time.Minute), Env{FreeRAMGB: 2})
	want(t, b, waiting)
	s.remove(a) // b is alone now: memory that other programs use must not hold it up for ever
	s.schedule(t0.Add(30*time.Minute), Env{FreeRAMGB: 0.2})
	want(t, b, active)
	if !strings.Contains(b.Warning, "swap") {
		t.Fatalf("b should be warned, got %q", b.Warning)
	}
}

func TestShortMemoryWaits(t *testing.T) {
	s := bigSched()
	a, b := add(s, "a", 0, 8, 30, t0), add(s, "b", 0, 8, 30, t0)
	s.schedule(t0, Env{FreeRAMGB: 11})
	want(t, a, active)
	want(t, b, waiting)
	// after waiting long enough, short RAM jobs stop passing b; what b doesn't need is still free
	later := t0.Add(31 * time.Minute)
	small, gpu := add(s, "small", 0, 1, 1, later), addGPU(s, "gpu", 0, 90, later)
	s.schedule(later, Env{FreeRAMGB: 5})
	want(t, small, waiting)
	want(t, gpu, active)
	s.remove(a)
	s.remove(gpu)
	s.schedule(later, Env{FreeRAMGB: 5})
	want(t, b, waiting) // even alone
}

func TestExpiry(t *testing.T) {
	s := newSched()
	add(s, "manual", 1, 0, 10, t0)
	beat, orphan := add(s, "beat", 1, 0, 10, t0), add(s, "orphan", 1, 0, 10, t0)
	beat.Heartbeat, orphan.Heartbeat, beat.PID, orphan.PID = true, true, 1, 2
	s.schedule(t0, plenty)
	add(s, "idle", 8, 0, 10, t0)
	env := Env{Alive: func(pid int) bool { return pid == 2 }} // orphan's client was killed, its job was not
	silent := t0.Add(19 * time.Minute)
	beat.LastSeen = silent
	s.expire(silent, env)
	if s.find("manual") == nil || s.find("beat") == nil || s.find("orphan") == nil || s.find("idle") != nil {
		t.Fatal("at 19 min: only the idle waiter goes")
	}
	s.expire(t0.Add(21*time.Minute), env)
	if s.find("manual") != nil || s.find("beat") == nil {
		t.Fatal("a manual claim expires at twice its estimate; a job that reports in is kept, however late")
	}
	s.expire(silent.Add(11*time.Minute), env)
	if s.find("beat") != nil || s.find("orphan") == nil {
		t.Fatal("a silent job goes, unless its process still runs")
	}
	s.expire(silent.Add(12*time.Minute), Env{Alive: func(int) bool { return false }})
	if s.find("orphan") != nil {
		t.Fatal("the orphan's job has ended")
	}
}

func TestUncollectedGrantLapses(t *testing.T) {
	s := newSched()
	c := add(s, "c", 2, 0, 60, t0)
	c.Acked = false
	s.schedule(t0, plenty)
	s.expire(t0.Add(4*time.Minute), plenty)
	if s.find("c") != nil {
		t.Fatal("uncollected grant should lapse")
	}
}

func TestOwnerReordersTheLine(t *testing.T) {
	s := newSched()
	add(s, "running", 8, 0, 30, t0)
	s.schedule(t0, plenty)
	a, b, c := add(s, "a", 8, 0, 60, t0), add(s, "b", 8, 0, 60, t0), add(s, "c", 8, 0, 60, t0)
	for _, step := range []struct {
		c        *Claim
		to, want string
	}{{c, "first", "c a b"}, {c, "up", "c a b"}, {c, "down", "a c b"}, {a, "last", "c b a"}, {a, "down", "c b a"}, {a, "up", "c a b"}} {
		if !s.move(step.c, step.to, "") || order(s) != step.want {
			t.Fatalf("%s to %s: %s, want %s", step.c.Key, step.to, order(s), step.want)
		}
	}
	if s.move(a, "sideways", "") || s.move(s.find("running"), "first", "") {
		t.Fatal("only a waiting claim moves, and only to a known place")
	}
	s.move(b, "first", ": demo at three")
	if a.Notice != "the owner put b ahead of you: demo at three" || !strings.Contains(b.Notice, "moved you to place 1") {
		t.Fatalf("those affected should be told: a %q, b %q", a.Notice, b.Notice)
	}
	s.remove(s.find("running"))
	s.schedule(t0.Add(time.Hour), plenty)
	want(t, b, active) // the owner's order decides
	want(t, a, waiting)
}

func TestOwnerStartsAJobBesideOthers(t *testing.T) {
	s := bigSched()
	a := addGPU(s, "a", 18, 30, t0)
	a.CPU = 16
	s.schedule(t0, plenty)
	b, c, d := addGPU(s, "b", 4, 10, t0), add(s, "c", 1, 0, 5, t0), add(s, "ram", 0, 1, 5, t0)
	s.force(b, t0, plenty, "")
	want(t, b, active)
	if !b.Forced || b.Warning == "" || !strings.Contains(a.Notice, "started b") {
		t.Fatalf("both should know: b %q, a %q", b.Warning, a.Notice)
	}
	s.schedule(t0, plenty) // more is taken than there is: the rest waits, and nothing breaks
	want(t, c, waiting)
	want(t, d, waiting)
	if at, _ := s.forecast(c, t0, plenty); !at.Equal(a.ExpectedEnd) {
		t.Fatal("c can start when a ends, not", at)
	}
}
