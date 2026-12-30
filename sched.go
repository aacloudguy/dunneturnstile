package main

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
)

// Claim is one request for any mix of the computer's cores, its RAM and its GPUs.
type Claim struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Host        string    `json:"host"` // the computer the claim was made from
	IP          string    `json:"ip"`
	Device      string    `json:"device,omitempty"` // the device it was made from; "" for this computer itself
	Local       bool      `json:"local"`            // made on this computer, and not by someone who came in over ssh
	Work        string    `json:"work"`
	Details     string    `json:"details,omitempty"` // more for the owner: what waits for it, what a stop would lose
	Folder      string    `json:"folder,omitempty"`  // where a "run" client was started
	Command     string    `json:"command,omitempty"` // what it runs
	CPU         int       `json:"cpu"`
	RAMGB       float64   `json:"ram_gb"`
	GPUs        int       `json:"gpus"`   // how many it asks for
	GPUMem      float64   `json:"gpu_gb"` // what each must have at least
	Cards       []int     `json:"cards"`  // the ones it got
	Here        bool      `json:"here"`   // made on this computer, over ssh or not, so its job runs here
	Minutes     float64   `json:"minutes"`
	PID         int       `json:"pid,omitempty"` // the job of a "run" client on this computer, once started
	State       string    `json:"state"`         // waiting | active
	Heartbeat   bool      `json:"heartbeat"`
	Acked       bool      `json:"acked"`
	JumpedLine  bool      `json:"jumped_line"`
	Moved       bool      `json:"moved_by_owner,omitempty"`
	Forced      bool      `json:"started_by_owner,omitempty"`
	StopAsked   bool      `json:"stop_asked,omitempty"` // the owner wants this job stopped; its client does it
	StopBy      time.Time `json:"stop_by,omitzero"`     // when a claim that must make room for a local job is taken away
	StopFor     string    `json:"stop_for,omitempty"`   // the key of that job
	Created     time.Time `json:"created"`
	Started     time.Time `json:"started"`
	ExpectedEnd time.Time `json:"expected_end"`
	Deadline    time.Time `json:"deadline"`
	LastSeen    time.Time `json:"last_seen"`
	Listened    time.Time `json:"listened"`          // when a client last listened for the owner's word
	Notice      string    `json:"notice,omitempty"`  // the owner's latest decision that touches this claim
	Notices     int       `json:"notices,omitempty"` // how many there were, so that each is told once
	Reason      string    `json:"reason,omitempty"`
	Warning     string    `json:"warning,omitempty"`
}

const (
	waiting = "waiting"
	active  = "active"

	lostHeartbeat = 3 * time.Minute  // a "run" client that went silent
	lostWaiter    = 10 * time.Minute // a waiting session that stopped asking
	unackedGrant  = 3 * time.Minute  // granted, but nobody came to collect it
	ramSettle     = 2 * time.Minute  // time a new job gets to really allocate its RAM
	physBackfill  = 30 * time.Minute // how long short jobs may pass someone waiting for free memory
	ownerGuess    = 30 * time.Minute // how long the owner is assumed to keep using the GPU

	stopWait = time.Minute // how long a remote job gets to make room for a local one

	tiny = 1e-9 // for comparing sums of GB
)

// Env is what the scheduler can't know from its own claims.
type Env struct {
	FreeRAMGB float64            // what the system can still hand out right now
	OwnerUse  map[int]string     // GPUs the owner is using, and for what (a game, VR)
	Alive     func(pid int) bool // does this process still run?
}

// Sched decides whose turn it is. It knows nothing about the network or the system.
type Sched struct {
	Cores         int     // cores that claims may share
	BudgetGB      float64 // RAM that claims may share
	GPUs          []GPU   // each goes to one claim at a time
	MinFreeGB     float64 // physical RAM that must stay free after a grant
	WaitForMemory bool    // with no other claim active: wait for free memory, or start with a warning
	LocalFirst    bool    // this computer's own claims go ahead of everyone else's
	LocalStops    bool    // and stop running remote jobs if they need the room
	Claims        []*Claim
}

func (s *Sched) find(id string) *Claim {
	for _, c := range s.Claims {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func (s *Sched) byKey(key string) *Claim {
	for _, c := range s.Claims {
		if c.Key == key {
			return c
		}
	}
	return nil
}

func (s *Sched) remove(c *Claim) {
	for i, x := range s.Claims {
		if x == c {
			s.Claims = append(s.Claims[:i:i], s.Claims[i+1:]...)
			return
		}
	}
}

// expire drops claims whose session is gone. It never stops any process: when a "run" client was
// killed but its job goes on, the claim stays until the job ends.
func (s *Sched) expire(now time.Time, env Env) (events []string) {
	for _, c := range append([]*Claim(nil), s.Claims...) {
		why := ""
		switch {
		case c.State == waiting && now.Sub(c.LastSeen) > lostWaiter:
			why = "stopped waiting"
		case c.State == active && !c.Acked && now.Sub(c.Started) > unackedGrant:
			why = "never collected its turn"
		case c.State == active && c.Heartbeat && now.Sub(c.LastSeen) > lostHeartbeat:
			if c.PID != 0 && env.Alive != nil && env.Alive(c.PID) {
				c.Warning = "its client is gone, but the job still runs"
				continue
			}
			why = "lost contact"
		case c.State == active && !c.Heartbeat && now.After(c.Deadline):
			why = "expired without releasing"
		}
		if why != "" {
			s.remove(c)
			events = append(events, fmt.Sprintf("%s (%s on %s) %s", c.ID, c.Key, c.Host, why))
		}
	}
	return
}

// used is what the active claims hold together.
func (s *Sched) used() (cpu int, ram float64, jobs int) {
	for _, c := range s.Claims {
		if c.State == active {
			cpu, ram, jobs = cpu+c.CPU, ram+c.RAMGB, jobs+1
		}
	}
	return
}

// blocked says why c can't start right now, or "" if it can. Unless WaitForMemory is set, a job
// that would run alone is not held up by memory other programs use: on a computer that is always
// short of it, nobody knows when that ends. Such a job gets a warning instead.
func (s *Sched) blocked(c *Claim, now time.Time, env Env) string {
	if _, ok := pick(c, s.freeGPUs(env)); !ok {
		return s.gpusBusy(c, env)
	}
	cpu, ram, jobs := s.used()
	if free := s.Cores - cpu; c.CPU > 0 && c.CPU > free {
		return fmt.Sprintf("needs %d cores, %d unclaimed", c.CPU, max(free, 0))
	}
	if c.RAMGB > 0 {
		if free := s.BudgetGB - ram; c.RAMGB > free+tiny {
			return fmt.Sprintf("needs %.3g GB RAM, %.3g GB unclaimed", c.RAMGB, max(free, 0))
		}
		if phys := s.reallyFree(now, env); c.RAMGB > phys && (jobs > 0 || s.WaitForMemory) {
			return fmt.Sprintf("needs %.3g GB RAM, only %.3g GB is really available", c.RAMGB, max(phys, 0))
		}
	}
	return ""
}

// reallyFree is the memory a new job could use now, without what just started jobs will still take.
func (s *Sched) reallyFree(now time.Time, env Env) float64 {
	phys := env.FreeRAMGB - s.MinFreeGB
	for _, x := range s.Claims {
		if x.State == active && now.Sub(x.Started) < ramSettle {
			phys -= x.RAMGB
		}
	}
	return phys
}

// likelyEnd is when a holder should be done: its estimate, or if it is late, its limit.
func likelyEnd(expected, deadline, now time.Time) time.Time {
	if expected.After(now) {
		return expected
	}
	if deadline.After(now) {
		return deadline
	}
	return now.Add(5 * time.Minute)
}

// spare is what is left beside the first in line at the moment it can start.
type spare struct {
	cpu  int
	ram  float64
	gpus []GPU
}

// fits also says which cards c would get.
func (p spare) fits(c *Claim) ([]int, bool) {
	cards, ok := pick(c, p.gpus)
	// What it doesn't ask for can't be short, even if the owner let others take more than there is.
	return cards, ok && (c.CPU == 0 || c.CPU <= p.cpu) && (c.RAMGB == 0 || c.RAMGB <= p.ram+tiny)
}

// forecast works out when head can start, and what will be left over at that moment.
func (s *Sched) forecast(head *Claim, now time.Time, env Env) (time.Time, spare) {
	type hold struct {
		end   time.Time
		cpu   int
		ram   float64
		cards []int
	}
	var holds []hold
	var nextEnd time.Time // when the first active job should end
	for _, c := range s.Claims {
		if c.State == active {
			h := hold{likelyEnd(c.ExpectedEnd, c.Deadline, now), c.CPU, c.RAMGB, c.Cards}
			if c.StopAsked {
				h.end = now.Add(stopWait)
			}
			if nextEnd.IsZero() || h.end.Before(nextEnd) {
				nextEnd = h.end
			}
			holds = append(holds, h)
		}
	}
	for card := range env.OwnerUse {
		holds = append(holds, hold{end: now.Add(ownerGuess), cards: []int{card}})
	}
	sort.Slice(holds, func(i, j int) bool { return holds[i].end.Before(holds[j].end) })
	at := now
	for i := 0; ; i++ {
		left := spare{s.Cores, s.BudgetGB, s.GPUs}
		for _, h := range holds[i:] {
			left.cpu, left.ram, left.gpus = left.cpu-h.cpu, left.ram-h.ram, without(left.gpus, h.cards)
		}
		if cards, ok := left.fits(head); ok {
			left.cpu, left.ram, left.gpus = left.cpu-head.CPU, left.ram-head.RAMGB, without(left.gpus, cards)
			if i > 0 {
				return at, left
			}
			// Only short of real memory. The next job to end may free it; if none runs, nobody
			// knows, so short jobs may pass for a while and then no longer.
			left.ram = 0
			switch {
			case !s.WaitForMemory && !nextEnd.IsZero():
				at = nextEnd
			case s.WaitForMemory && now.Sub(head.Created) < physBackfill:
				at = now.Add(10 * time.Minute)
			}
			return at, left
		}
		if i == len(holds) {
			return at, spare{}
		}
		at = holds[i].end
	}
}

// schedule starts everything that can start. The first in line is never delayed by the
// estimates of anyone who passes it: a later claim may go first only if it should be done
// before the first in line could start, or if it fits beside the first in line.
func (s *Sched) schedule(now time.Time, env Env) (granted []*Claim) {
	for {
		var next, head *Claim
		var at time.Time
		var left spare
		free := s.freeGPUs(env)
		for _, c := range s.Claims {
			if c.State != waiting {
				continue
			}
			if !s.possible(c) {
				c.Reason = "this computer no longer has what it asks for"
				continue
			}
			c.Reason = s.blocked(c, now, env)
			if head == nil {
				if c.Reason == "" {
					next = c
					next.Cards, _ = pick(c, free)
					break
				}
				head = c
				at, left = s.forecast(head, now, env)
				continue
			}
			if c.Reason != "" {
				continue
			}
			cards, ok := pick(c, free)
			if now.Add(mins(c.Minutes)).After(at) { // then it must not take a card that the first in line will need
				beside := left
				beside.gpus = nil
				for _, g := range left.gpus {
					if slices.Contains(free, g) {
						beside.gpus = append(beside.gpus, g)
					}
				}
				cards, ok = beside.fits(c)
			}
			if ok {
				next = c
				next.Cards = cards
				next.JumpedLine = true
				break
			}
			c.Reason = "would delay " + head.Key + ", who is first in line"
		}
		if next == nil {
			return
		}
		if free := s.reallyFree(now, env); next.RAMGB > 0 && next.RAMGB > free {
			next.warn(fmt.Sprintf("only %.3g GB is really available, so this computer will swap; use fewer workers if you can", max(free, 0)))
		}
		next.begin(now)
		granted = append(granted, next)
	}
}

func (c *Claim) warn(text string) {
	if c.Warning != "" {
		text = c.Warning + "; " + text
	}
	c.Warning = text
}

// enter puts a new claim in line: at the end or, if local claims go first, ahead of the remote ones.
func (s *Sched) enter(c *Claim) {
	if !s.LocalFirst || !c.Local {
		s.Claims = append(s.Claims, c)
		return
	}
	s.putAheadOfRemote(c)
	for i := slices.Index(s.Claims, c) + 1; i < len(s.Claims); i++ {
		if x := s.Claims[i]; x.State == waiting && !x.Local {
			x.tell("%s goes ahead of you, because this computer's own jobs go first", c.Key)
		}
	}
}

func (s *Sched) putAheadOfRemote(c *Claim) {
	at := slices.IndexFunc(s.Claims, func(x *Claim) bool { return x.State == waiting && !x.Local })
	if at < 0 {
		at = len(s.Claims)
	}
	s.Claims = slices.Insert(s.Claims, at, c)
}

// makeRoom stops remote jobs that keep a local one waiting, if the owner chose that. It stops no
// more than needed, the newest first, and none if the local job still couldn't start. A job that the
// owner started by hand is left alone. It returns the claims it asked to stop, and those it took away
// because they didn't stop in time.
func (s *Sched) makeRoom(now time.Time, env Env) (asked, taken []*Claim) {
	for _, c := range slices.Clone(s.Claims) {
		if c.StopBy.IsZero() || now.Before(c.StopBy) {
			continue
		}
		s.remove(c)
		taken = append(taken, c)
		if x := s.byKey(c.StopFor); x != nil && x.State == waiting && (c.GPUs == 0 || x.GPUs == 0) { // the next GPU job is warned anyway
			x.warn(fmt.Sprintf("%s on %s was told to stop but didn't confirm it; its processes may still be running", c.Key, c.Host))
		}
	}
	if !s.LocalStops {
		return
	}
	out := map[*Claim]bool{} // who is leaving
	for _, c := range s.Claims {
		out[c] = c.State == active && c.StopAsked
	}
	for _, c := range slices.Clone(s.Claims) {
		if c.State != waiting || !c.Local || s.startsWithout(c, out, now, env) {
			continue
		}
		var remote []*Claim
		all := maps.Clone(out)
		for _, x := range s.Claims {
			if x.State == active && !x.Local && !x.StopAsked && !x.Forced {
				remote = append(remote, x)
				all[x] = true
			}
		}
		if !s.startsWithout(c, all, now, env) {
			continue
		}
		slices.SortStableFunc(remote, func(a, b *Claim) int { return a.Started.Compare(b.Started) })
		for _, x := range remote { // the oldest has the most to lose, so it is the first to be spared
			all[x] = false
			if s.startsWithout(c, all, now, env) {
				continue
			}
			all[x] = true
			why := fmt.Sprintf("%s needs the room, and this computer's own jobs go first", c.Key)
			if !x.Acked { // nobody collected this turn yet, so there is nothing to stop
				s.remove(x)
				x.State, x.Started, x.JumpedLine, x.Warning, x.Cards = waiting, time.Time{}, false, "", nil
				s.putAheadOfRemote(x)
				x.tell("you are back in line: %s", why)
				continue
			}
			x.StopAsked, x.StopBy, x.StopFor = true, now.Add(stopWait), c.Key
			x.Warning = "told to stop: " + why
			x.tell("this job must stop: %s", why)
			asked = append(asked, x)
		}
		out = all
	}
	return
}

// startsWithout tries out whether c would start if the claims marked in out were gone.
func (s *Sched) startsWithout(c *Claim, out map[*Claim]bool, now time.Time, env Env) bool {
	try := *s
	try.Claims = nil
	for _, x := range s.Claims {
		if !out[x] {
			y := *x
			try.Claims = append(try.Claims, &y)
		} else if now.Sub(x.Started) >= ramSettle { // it has its memory, and will give it back
			env.FreeRAMGB += x.RAMGB
		}
	}
	try.schedule(now, env)
	return try.find(c.ID).State == active
}

func (c *Claim) begin(now time.Time) {
	c.State, c.Reason, c.Started = active, "", now
	c.ExpectedEnd = now.Add(mins(c.Minutes))
	c.Deadline = now.Add(mins(2 * c.Minutes))
}

// force starts a waiting claim at the owner's word, whatever else is running.
// The jobs it now runs beside are told, since their timings may no longer mean anything.
func (s *Sched) force(c *Claim, now time.Time, env Env, note string) {
	if why := s.blocked(c, now, env); why != "" {
		c.Warning = "the owner started this now, although it " + why
		if !strings.HasPrefix(why, "needs ") {
			c.Warning = "the owner started this now, although " + why
		}
	}
	c.Cards = s.forceCards(c, env)
	for _, x := range s.Claims {
		if x.State == active && c.Warning != "" {
			x.tell("the owner started %s (%s) beside you%s. Expect to run slower; timings taken now are not reliable", c.Key, c.what(), note)
		}
	}
	c.Forced = true
	c.tell("the owner started you now, ahead of your turn%s", note)
	c.begin(now)
}

// resize changes what a claim holds, and says why if it can't. Giving up is always fine. A running job
// gets more only if that is free now and nobody waits: if it could wait for more while it holds on to
// what it has, two such jobs could wait for each other for ever.
func (s *Sched) resize(c *Claim, to Claim, now time.Time, env Env) string {
	if to.CPU == 0 && to.RAMGB == 0 && to.GPUs == 0 {
		return "nothing would be left; release the claim instead"
	}
	if to.GPUs == 0 {
		to.GPUMem = 0
	}
	if !s.possible(&to) {
		return "this computer doesn't share that much"
	}
	if c.State == active {
		moreCPU, moreRAM := to.CPU-c.CPU, to.RAMGB-c.RAMGB
		if to.GPUs > c.GPUs || to.GPUMem > c.GPUMem {
			return "a running job can give up GPUs but not get others; release the claim and make a new one"
		}
		if moreCPU > 0 || moreRAM > tiny {
			if slices.ContainsFunc(s.Claims, func(x *Claim) bool { return x.State == waiting }) {
				return "others are waiting, so a running job can't get more now"
			}
			cpu, ram, _ := s.used()
			if free := s.Cores - cpu; moreCPU > 0 && moreCPU > free {
				return fmt.Sprintf("needs %d more cores, %d unclaimed", moreCPU, max(free, 0))
			}
			if free := s.BudgetGB - ram; moreRAM > free+tiny {
				return fmt.Sprintf("needs %.3g GB more RAM, %.3g GB unclaimed", moreRAM, max(free, 0))
			}
			if free := s.reallyFree(now, env); moreRAM > tiny && moreRAM > free {
				why := fmt.Sprintf("only %.3g GB is really available", max(free, 0))
				if s.WaitForMemory {
					return why
				}
				c.warn(why + ", so this computer will swap")
			}
		}
		if to.GPUs < len(c.Cards) {
			c.Cards = slices.Clone(c.Cards[:to.GPUs])
		}
	}
	c.CPU, c.RAMGB, c.GPUs, c.GPUMem = to.CPU, to.RAMGB, to.GPUs, to.GPUMem
	return ""
}

// tell leaves word of the owner's decision for the session behind a claim.
func (c *Claim) tell(format string, a ...any) {
	c.Notice = fmt.Sprintf(format, a...)
	c.Notices++
}

// move puts a waiting claim elsewhere in the line: first, up, down or last.
// Everyone whose place changes is told.
func (s *Sched) move(c *Claim, to, note string) bool {
	var at []int // where the waiting claims are
	pos := -1    // which of them is c
	for i, x := range s.Claims {
		if x.State == waiting {
			if x == c {
				pos = len(at)
			}
			at = append(at, i)
		}
	}
	if pos < 0 {
		return false
	}
	goal := pos
	switch to {
	case "first":
		goal = 0
	case "up":
		goal = max(pos-1, 0)
	case "down":
		goal = min(pos+1, len(at)-1)
	case "last":
		goal = len(at) - 1
	default:
		return false
	}
	for ; pos > goal; pos-- {
		s.Claims[at[pos]], s.Claims[at[pos-1]] = s.Claims[at[pos-1]], s.Claims[at[pos]]
		s.Claims[at[pos]].tell("the owner put %s ahead of you%s", c.Key, note)
	}
	for ; pos < goal; pos++ {
		s.Claims[at[pos]], s.Claims[at[pos+1]] = s.Claims[at[pos+1]], s.Claims[at[pos]]
		s.Claims[at[pos]].tell("the owner put you ahead of %s%s", c.Key, note)
	}
	c.Moved = true
	c.tell("the owner moved you to place %d in line%s", goal+1, note)
	return true
}

func mins(m float64) time.Duration { return time.Duration(m * float64(time.Minute)) }
