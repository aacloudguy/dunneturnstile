package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"
	"unicode"
)

//go:embed web
var webFiles embed.FS

//go:embed PROMPT.md
var promptText string

// guideText is for whoever writes a program that takes turns itself. It is the same on every computer.
//
//go:embed docs/IN_YOUR_PROGRAM.md
var guideText []byte

// skillText tells an AI assistant how to add taking turns to an app.
//
//go:embed skills/add-dunneturnstile/SKILL.md
var skillText []byte

var promptTemplate = template.Must(template.New("prompt").Parse(promptText))

const (
	tokenHeader = "X-DunneTurnstile-Token"

	maxClaims     = 200 // in all
	maxClaimsFrom = 20  // and from one other device
)

type Server struct {
	mu      sync.Mutex
	cfg     Config
	dir     string
	name    string // what this computer calls itself
	sched   Sched
	env     Env
	change  int
	changed chan struct{} // closed and replaced on every change
	last    string        // last state written, to notice changes
	owner   ownerCheck
	stepped time.Time      // when step last ran
	stale   map[int]string // per GPU, a warning for whoever gets it after a claim that was never released
	cuda    bool           // are the GPUs numbered as nvidia-smi does?
	noGPUs  bool           // could they not be read yet?
	looked  time.Time      // when that was last tried
	pair    pairing        // the code for the next device, if the owner asked for one
	ended   []ended        // claims the owner took away, so that their sessions can be told

	cert           tls.Certificate
	fingerprint    []byte    // of cert: its SHA-256
	ownerHash      string    // of the key in owner.key
	devices        []*Device // who may take turns from elsewhere
	devicesChanged bool      // since they were last written down
	devicesSaved   time.Time
	ticket         string // the hash of what "dunneturnstile open" was given, until the page collects it
	ticketUntil    time.Time
	door           doorLog
	secretsErr     error // what kept the certificate, the key or the devices from loading
}

type ended struct {
	id, key, why string
	stop         bool   // the job must stop as well
	device       string // whose claim it was: nobody else is told why it ended
}

// remember keeps why a claim was taken away. Call with mu held.
func (s *Server) remember(e ended) {
	if s.ended = append(s.ended, e); len(s.ended) > 100 {
		s.ended = s.ended[1:]
	}
}

func newServer(cfg Config, dir string) *Server {
	s := &Server{cfg: cfg, dir: dir, changed: make(chan struct{}), stale: map[int]string{}, cuda: smiPath() != ""}
	s.name, _ = os.Hostname()
	s.env.Alive = alive
	s.sched = Sched{Cores: cfg.Cores, BudgetGB: cfg.RAMBudgetGB, MinFreeGB: cfg.MinFreeGB, WaitForMemory: cfg.WhenMemoryShort == memoryWait,
		GPUs: cfg.GPUs.List, LocalFirst: cfg.LocalFirst, LocalStops: cfg.LocalStops}
	if cfg.GPUs.Auto {
		s.findGPUs()
	}
	if s.secretsErr = s.loadSecrets(); s.secretsErr != nil {
		log.Print(s.secretsErr)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		if err := json.Unmarshal(b, &s.sched.Claims); err != nil {
			log.Printf("state.json ignored: %v", err)
			s.sched.Claims = nil
		}
		now := utc()
		for _, c := range s.sched.Claims { // silence while we were down doesn't count
			c.LastSeen = now
		}
	}
	return s
}

// findGPUs looks for the cards. At start-up the driver may not be ready, so loop tries again.
func (s *Server) findGPUs() {
	found, err := detectGPUs()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil && !s.noGPUs {
		log.Printf("can't read the GPUs yet: %v", err)
	}
	s.sched.GPUs, s.noGPUs, s.looked = found, err != nil, time.Now()
	for _, g := range found {
		size := "memory unknown or shared with the system"
		if g.MemoryGB > 0 {
			size = fmt.Sprintf("%g GB", g.MemoryGB)
		}
		log.Printf("GPU %d: %s, %s", g.Index, g.Name, size)
	}
}

// utc is the wall clock alone: Go's other clock may stand still while the computer sleeps.
func utc() time.Time { return time.Now().UTC().Round(0) }

// step expires, schedules, saves and wakes everyone who is waiting. Call with mu held.
func (s *Server) step() {
	now := utc()
	if gap := now.Sub(s.stepped); !s.stepped.IsZero() && gap > time.Minute {
		for _, c := range s.sched.Claims { // the computer was asleep, and so was every job on it
			c.LastSeen = c.LastSeen.Add(gap)
			if !c.StopBy.IsZero() {
				c.StopBy = c.StopBy.Add(gap)
			}
			if c.State == active {
				c.Started, c.ExpectedEnd, c.Deadline = c.Started.Add(gap), c.ExpectedEnd.Add(gap), c.Deadline.Add(gap)
			}
		}
	}
	s.stepped = now
	before := map[int]*Claim{}
	for _, g := range s.sched.GPUs {
		before[g.Index] = s.sched.holder(g.Index)
	}
	for _, e := range s.sched.expire(now, s.env) {
		log.Print(e)
	}
	s.tidyDevices(now)
	_, s.env.FreeRAMGB = memory()
	asked, taken := s.sched.makeRoom(now, s.env)
	for _, c := range asked {
		log.Printf("%s (%s on %s) told to stop: %s needs the room", c.ID, c.Key, c.Host, c.StopFor)
	}
	for _, c := range taken {
		log.Printf("%s (%s on %s) did not stop in time, claim taken away", c.ID, c.Key, c.Host)
		s.remember(ended{c.ID, c.Key, fmt.Sprintf("this claim was taken away: %s needed the room, and this computer's own jobs go first. Stop the job if it still runs, and don't claim again before you have asked", c.StopFor), true, c.Device})
	}
	for card, h := range before {
		if h == nil || s.sched.find(h.ID) != nil {
			continue
		}
		s.stale[card] = fmt.Sprintf("the last claim on GPU %d (%s on %s: %s) ended without a release; its processes may still be running", card, h.Key, h.Host, h.Work)
	}
	for _, c := range s.sched.schedule(now, s.env) {
		for _, card := range c.Cards {
			if v := s.stale[card]; v != "" {
				c.warn(v)
				delete(s.stale, card)
			}
		}
		log.Printf("%s granted to %s on %s: %s, %g min, %s", c.ID, c.Key, c.Host, c.what(), c.Minutes, c.Work)
	}
	s.save()
}

// save writes the claims down if anything changed, and tells everyone who is waiting. Call with mu held.
func (s *Server) save() {
	b, _ := json.MarshalIndent(s.sched.Claims, "", " ")
	sig := fmt.Sprint(s.env.OwnerUse, len(s.sched.Claims))
	for _, c := range s.sched.Claims {
		sig += fmt.Sprint(c.ID, c.State, c.Reason, c.Warning, c.PID, c.Acked, c.Deadline, c.Minutes, c.CPU, c.RAMGB, c.GPUs, c.GPUMem, c.StopAsked, c.Notices)
	}
	if sig == s.last {
		return
	}
	s.last = sig
	if err := writeFile(filepath.Join(s.dir, "state.json"), b); err != nil {
		log.Print(err)
	}
	s.change++
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Server) wantsGPU() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.sched.Claims, func(c *Claim) bool { return c.GPUs > 0 && c.State == waiting })
}

// checkOwner looks for games. nvidia-smi can take a moment, so it runs outside the lock.
func (s *Server) checkOwner(maxAge time.Duration) {
	if !s.cfg.OwnerCheck || !s.cuda {
		return
	}
	use := s.owner.check(maxAge, s.cfg.OwnerPrograms)
	s.mu.Lock()
	s.env.OwnerUse = map[int]string{}
	for _, g := range s.sched.GPUs {
		if v := cmp.Or(use[g.Index], use[everyGPU]); v != "" {
			s.env.OwnerUse[g.Index] = v
		}
	}
	s.mu.Unlock()
}

func (s *Server) loop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		if s.noGPUs && time.Since(s.looked) > time.Minute { // only this loop changes them
			s.findGPUs()
		}
		if s.wantsGPU() {
			s.checkOwner(10 * time.Second)
		} else {
			s.checkOwner(time.Minute)
		}
		s.mu.Lock()
		s.step()
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func fail(w http.ResponseWriter, code int, format string, a ...any) {
	reply(w, code, map[string]any{"error": fmt.Sprintf(format, a...)})
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	e.Encode(v)
}

func number(r *http.Request, name string) (float64, error) {
	v := r.FormValue(name)
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%s must be a number, 0 or more", name)
	}
	return f, nil
}

func truthy(v string) bool {
	switch strings.ToLower(v) {
	case "", "0", "false", "no":
		return false
	}
	return true
}

// clean makes text from elsewhere safe to show in a terminal, a log or a menu: one line, without
// control characters or the invisible ones that reorder or hide text.
func clean(v string) string {
	v = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, strings.ToValidUTF8(v, ""))
	return strings.Join(strings.Fields(v), " ")
}

func clip(v string, n int) string {
	r := []rune(clean(v))
	if len(r) > n {
		r = append(r[:n-1], '…')
	}
	return string(r)
}

// news reports whether the owner decided something that this caller, who says how many decisions
// it has "seen", was not told yet.
func news(r *http.Request, c *Claim) bool {
	seen, err := strconv.Atoi(r.FormValue("seen"))
	return err == nil && c.Notices > seen
}

// view is a claim as told to the session that owns it. Handing it over counts as collecting it.
func (s *Server) view(c *Claim) map[string]any {
	now := utc()
	c.LastSeen = now
	m := map[string]any{"id": c.ID, "key": c.Key, "state": c.State}
	if c.Notice != "" {
		m["notice"], m["notices"] = c.Notice, c.Notices
	}
	if c.State == active {
		c.Acked = true
		s.save() // a restart must not take this turn for one that nobody collected
		m["message"] = fmt.Sprintf("GRANTED: %s. Use no more than that. Release it when you are done, even if the work fails.", c.what())
		m["expected_end"] = c.ExpectedEnd
		if len(c.Cards) > 0 {
			m["cards"] = c.Cards
			if c.Here && s.cuda {
				m["cuda"] = numbers(c.Cards, false)
			}
		}
		if c.StopAsked {
			m["stop"], m["message"] = true, "STOP: "+c.Notice+". Stop the work and release the claim."
		}
		if !c.Heartbeat {
			m["expires"] = c.Deadline
		}
		if c.Warning != "" {
			m["warning"] = c.Warning
		}
		return m
	}
	pos := 1
	for _, x := range s.sched.Claims {
		if x == c {
			break
		}
		if x.State == waiting {
			pos++
		}
	}
	m["message"] = "WAITING: do not start yet. " + c.Reason
	m["position"] = pos
	if pos == 1 {
		m["estimated_start"], _ = s.sched.forecast(c, now, s.env)
	}
	return m
}

// what says what a claim is for, such as "4 cores, 2 GB RAM and 1 GPU", or which one once it has it.
func (c *Claim) what() string {
	var p []string
	switch {
	case c.CPU == 1:
		p = append(p, "1 core")
	case c.CPU > 1:
		p = append(p, fmt.Sprintf("%d cores", c.CPU))
	}
	if c.RAMGB > 0 {
		p = append(p, fmt.Sprintf("%g GB RAM", c.RAMGB))
	}
	switch {
	case len(c.Cards) > 0:
		p = append(p, gpusNamed(c.Cards))
	case c.GPUs > 0:
		p = append(p, gpusAsked(c.GPUs, c.GPUMem))
	}
	if n := len(p); n > 1 {
		return strings.Join(p[:n-1], ", ") + " and " + p[n-1]
	}
	return strings.Join(p, "")
}

// gone says why there is no such claim. Call with mu held.
func (s *Server) gone(w http.ResponseWriter, r *http.Request) {
	if s.lookup(r) != nil {
		fail(w, 403, "that claim was made from another device. Only that device, or the owner, can change it")
		return
	}
	id, key, a := r.FormValue("id"), r.FormValue("key"), asking(r)
	for i := len(s.ended) - 1; i >= 0; i-- {
		if e := s.ended[i]; (e.id == id || (id == "" && e.key == key)) && may(a, &Claim{Device: e.device}) {
			reply(w, 404, map[string]any{"error": e.why, "by_owner": true, "stop": e.stop})
			return
		}
	}
	fail(w, 404, "no such claim: it was released, or it expired")
}

// lookup finds a claim by id or key. Call with mu held.
func (s *Server) lookup(r *http.Request) *Claim {
	if id := r.FormValue("id"); id != "" {
		return s.sched.find(id)
	}
	return s.sched.byKey(r.FormValue("key"))
}

// pick finds a claim that the sender may change. Call with mu held.
func (s *Server) pick(r *http.Request) *Claim {
	if c := s.lookup(r); c != nil && may(asking(r), c) {
		return c
	}
	return nil
}

func (s *Server) handleClaim(w http.ResponseWriter, r *http.Request) {
	cpu, err1 := number(r, "cpu")
	ram, err2 := number(r, "ram")
	minutes, err3 := number(r, "minutes")
	gpus, err4 := number(r, "gpus")
	gpuMem, err5 := number(r, "gpu_gb")
	if err := errors.Join(err1, err2, err3, err4, err5); err != nil {
		fail(w, 400, "%v", err)
		return
	}
	s.mu.Lock()
	cards, unread := s.sched.GPUs, s.noGPUs
	s.mu.Unlock()
	if gpus == 0 && (truthy(r.FormValue("gpu")) || gpuMem > 0) {
		gpus = 1
	}
	if truthy(r.FormValue("all")) {
		cpu, ram, gpus, gpuMem = float64(s.cfg.Cores), s.cfg.RAMBudgetGB, float64(len(cards)), 0
	}
	c := &Claim{
		Key: clip(r.FormValue("key"), 60), Work: clip(r.FormValue("work"), 200), Details: clip(r.FormValue("details"), 1000),
		Folder: clip(r.FormValue("folder"), 300), Command: clip(r.FormValue("command"), 300),
		RAMGB: ram, GPUMem: gpuMem, Minutes: minutes,
		Heartbeat: truthy(r.FormValue("heartbeat")), State: waiting,
	}
	switch {
	case c.Key == "" || c.Work == "" || minutes == 0:
		fail(w, 400, "a claim needs key, work and minutes")
		return
	case minutes > 7*24*60:
		fail(w, 400, "minutes can be at most a week")
		return
	case cpu != math.Trunc(cpu) || gpus != math.Trunc(gpus):
		fail(w, 400, "cpu and gpus must be whole numbers")
		return
	case cpu == 0 && ram == 0 && gpus == 0:
		fail(w, 400, "say what the job needs: cpu (cores), ram (GB at its peak), gpus (how many), or all")
		return
	case gpus > 0 && unread:
		fail(w, 503, "this computer can't read its GPUs yet; try again in a minute")
		return
	case gpus > 0 && len(cards) == 0:
		fail(w, 400, "this computer has no GPU to share")
		return
	case gpus > float64(len(cards)):
		fail(w, 400, "that can never be granted: this computer shares %s", gpusAsked(len(cards), 0))
		return
	case cpu > float64(s.cfg.Cores) || ram > s.cfg.RAMBudgetGB:
		fail(w, 400, "that can never be granted: claims share %d cores and %g GB. A job that needs more must claim all", s.cfg.Cores, s.cfg.RAMBudgetGB)
		return
	}
	c.CPU, c.GPUs = int(cpu), int(gpus)
	if _, ok := pick(c, cards); !ok {
		var have []string
		for _, g := range cards {
			if g.MemoryGB == 0 {
				have = append(have, fmt.Sprintf("GPU %d: unknown, or shared with the system, so claim --ram instead", g.Index))
			} else {
				have = append(have, fmt.Sprintf("GPU %d: %g GB", g.Index, g.MemoryGB))
			}
		}
		fail(w, 400, "that can never be granted: too few GPUs have %g GB (%s)", c.GPUMem, strings.Join(have, ", "))
		return
	}
	a := asking(r)
	c.IP, c.Host = s.caller(r)
	c.Local, c.Here = a.here, a.here
	if !a.here && a.device != nil {
		c.Device = a.device.ID
	}
	if from := clip(r.FormValue("ssh"), 60); from != "" && c.Local { // someone at another computer started it here
		c.Local = false
		if name := s.cfg.Hosts[from]; name != "" {
			from = name
		}
		c.Host = from + " over ssh"
	}
	if c.GPUs > 0 {
		s.checkOwner(10 * time.Second)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.sched.byKey(c.Key); old != nil {
		if !may(a, old) {
			fail(w, 409, "key %q is in use by another device. Pick a different key", c.Key)
			return
		}
		reply(w, 409, map[string]any{
			"error": fmt.Sprintf("key %q already has claim %s (%s, %s, from %s). If it is yours, use it, extend it, or release it and claim everything you need in one go. If it is another session's, pick a different key.",
				c.Key, old.ID, old.State, old.what(), old.Host),
			"existing_id": old.ID,
		})
		return
	}
	from := 0
	for _, x := range s.sched.Claims {
		if x.Device == c.Device {
			from++
		}
	}
	if len(s.sched.Claims) >= maxClaims || (c.Device != "" && from >= maxClaimsFrom) {
		fail(w, 429, "too many claims at once. Release what is no longer needed, or try again later")
		return
	}
	for c.ID == "" || s.sched.find(c.ID) != nil {
		id := make([]byte, 4)
		rand.Read(id)
		c.ID = hex.EncodeToString(id)
	}
	c.Created = utc()
	c.LastSeen = c.Created
	s.sched.enter(c)
	s.step()
	reply(w, 200, s.view(c))
}

// fromHere reports whether a request comes from this computer, by loopback or by its own address.
// One that something passed on, such as a proxy or a tunnel on this computer, comes from elsewhere.
func fromHere(r *http.Request) bool {
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-Ip", "Via"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if net.ParseIP(ip).IsLoopback() {
		return true
	}
	a, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return ok && ip != "" && a.IP.Equal(net.ParseIP(ip))
}

// caller returns the address a claim comes from and the name to show for it. Another device is
// shown under the name it was added with, not one that it chooses claim by claim.
func (s *Server) caller(r *http.Request) (ip, host string) {
	a := asking(r)
	switch ip = peer(r); {
	case a.here:
		return ip, s.name
	case a.device != nil:
		return ip, a.device.Name
	}
	return ip, ip
}

// longPoll waits for a change, a timeout or the client leaving. Call with mu held.
func (s *Server) longPoll(r *http.Request, until time.Time) bool {
	ch := s.changed
	s.mu.Unlock()
	defer s.mu.Lock()
	t := time.NewTimer(time.Until(until))
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
	case <-r.Context().Done():
	}
	return false
}

func pollUntil(r *http.Request) time.Time {
	sec, _ := number(r, "timeout")
	return time.Now().Add(time.Duration(min(sec, 55) * float64(time.Second)))
}

func (s *Server) handleWait(w http.ResponseWriter, r *http.Request) {
	until := pollUntil(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		c := s.pick(r)
		if c == nil {
			s.gone(w, r)
			return
		}
		if r.Context().Err() != nil { // nobody is there to collect a grant
			return
		}
		c.LastSeen = utc()
		if c.State == active || news(r, c) || !s.longPoll(r, until) {
			if c = s.pick(r); c != nil && r.Context().Err() == nil {
				reply(w, 200, s.view(c))
				return
			}
		}
	}
}

func (s *Server) handleRelease(w http.ResponseWriter, r *http.Request) {
	ip := peer(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.pick(r)
	if c == nil {
		s.gone(w, r)
		return
	}
	s.sched.remove(c)
	log.Printf("%s (%s on %s) released from %s", c.ID, c.Key, c.Host, ip)
	s.step()
	reply(w, 200, map[string]any{"id": c.ID, "key": c.Key, "state": "released", "message": "Released " + c.what() + "."})
}

func (s *Server) handleExtend(w http.ResponseWriter, r *http.Request) {
	m, err := number(r, "minutes")
	if err != nil || m == 0 || m > 7*24*60 {
		fail(w, 400, "extend needs minutes: how much longer you need, counted from now")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.pick(r)
	if c == nil {
		s.gone(w, r)
		return
	}
	now := utc()
	if c.State == active {
		c.Minutes = now.Sub(c.Started).Minutes() + m
		c.ExpectedEnd, c.Deadline = now.Add(mins(m)), now.Add(mins(2*m))
	} else {
		c.Minutes = m
	}
	s.step()
	reply(w, 200, s.view(c))
}

// handleResize changes what a claim holds. What the request doesn't name stays as it is.
func (s *Server) handleResize(w http.ResponseWriter, r *http.Request) {
	got := map[string]float64{}
	for _, name := range []string{"cpu", "ram", "gpus", "gpu_gb"} {
		if r.FormValue(name) == "" {
			continue
		}
		v, err := number(r, name)
		if err == nil && name != "ram" && name != "gpu_gb" && v != math.Trunc(v) {
			err = fmt.Errorf("%s must be a whole number", name)
		}
		if err != nil {
			fail(w, 400, "%v", err)
			return
		}
		got[name] = min(v, 1e6)
	}
	if len(got) == 0 {
		fail(w, 400, "say what the claim should hold from now on: cpu, ram or gpus")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.pick(r)
	if c == nil {
		s.gone(w, r)
		return
	}
	to, had := *c, c.what()
	for name, v := range got {
		switch name {
		case "cpu":
			to.CPU = int(v)
		case "ram":
			to.RAMGB = v
		case "gpus":
			to.GPUs = int(v)
		case "gpu_gb":
			to.GPUMem = v
		}
	}
	if why := s.sched.resize(c, to, utc(), s.env); why != "" {
		fail(w, 409, "not changed, you still have a claim for %s: %s", had, why)
		return
	}
	log.Printf("%s (%s on %s) resized from %s to %s", c.ID, c.Key, c.Host, had, c.what())
	s.step()
	reply(w, 200, s.view(c))
}

// handleBeat keeps a job's claim alive. With a timeout it answers late, or at once when the owner
// decided something the session should know.
func (s *Server) handleBeat(w http.ResponseWriter, r *http.Request) {
	until := pollUntil(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.pick(r)
	if c == nil {
		s.gone(w, r)
		return
	}
	c.LastSeen = utc()
	// Another computer's process numbers mean nothing here.
	if pid, err := strconv.Atoi(r.FormValue("pid")); err == nil && pid > 1 && fromHere(r) {
		c.PID = pid
		s.save()
	}
	c.Listened = utc()
	for !c.StopAsked && !news(r, c) && s.longPoll(r, until) {
		if c = s.pick(r); c == nil {
			s.gone(w, r)
			return
		}
	}
	if c = s.pick(r); c == nil { // it may have ended while this waited
		s.gone(w, r)
		return
	}
	if r.Context().Err() == nil {
		c.LastSeen, c.Listened = utc(), utc()
	}
	m := map[string]any{"id": c.ID, "state": c.State, "stop": c.StopAsked}
	if c.Notice != "" {
		m["notice"], m["notices"] = c.Notice, c.Notices
	}
	reply(w, 200, m)
}

// handleOwner is the owner's word over the line: start, stop, free or move one claim.
func (s *Server) handleOwner(w http.ResponseWriter, r *http.Request) {
	if !s.ownerOnly(w, r) {
		return
	}
	note := clip(r.FormValue("note"), 200)
	if note != "" {
		note = ": " + note
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.pick(r)
	if c == nil {
		s.gone(w, r)
		return
	}
	now, message := utc(), ""
	switch action := r.PathValue("action"); action {
	case "start":
		if c.State != waiting {
			fail(w, 409, "%s already has its turn", c.Key)
			return
		}
		s.sched.force(c, now, s.env, note)
		message = c.Key + " starts now."
	case "stop":
		if !s.canStop(c, now) {
			fail(w, 409, "%s can't be stopped from here: nobody is listening on its side. Stop it yourself, then free the claim", c.Key)
			return
		}
		c.StopAsked, c.Warning = true, "the owner asked for this job to stop"+note
		c.tell("the owner stopped this job%s", note)
		message = "Asked " + c.Key + " to stop."
	case "free":
		s.sched.remove(c)
		why := "the owner took this claim away" + note + ". Don't claim again before you have asked"
		s.remember(ended{c.ID, c.Key, why, false, c.Device})
		message = "Freed the claim of " + c.Key + "."
	case "move":
		if !s.sched.move(c, r.FormValue("to"), note) {
			fail(w, 400, "move needs a waiting claim, and to: first, up, down or last")
			return
		}
		message = "Moved " + c.Key + " " + r.FormValue("to") + "."
	default:
		fail(w, 404, "the owner can start, stop, free or move a claim")
		return
	}
	ip := peer(r)
	log.Printf("%s (%s on %s): owner from %s: %s%s", c.ID, c.Key, c.Host, ip, message, note)
	s.step()
	reply(w, 200, map[string]any{"id": c.ID, "key": c.Key, "state": c.State, "message": message})
}

// canStop reports whether somebody on the job's side will hear that it must stop.
func (s *Server) canStop(c *Claim, now time.Time) bool {
	return c.State == active && !c.StopAsked && now.Sub(c.Listened) < lostHeartbeat/2
}

type Status struct {
	Program     string         `json:"program_version"`
	Change      int            `json:"change"` // goes up with every change; pass it as "since" to wait for the next
	Now         time.Time      `json:"now"`
	Server      string         `json:"server"`
	Cores       int            `json:"cores"`
	CPUClaimed  int            `json:"cores_claimed"`
	RAMBudgetGB float64        `json:"ram_budget_gb"`
	RAMClaimed  float64        `json:"ram_claimed_gb"`
	RAMFreeGB   float64        `json:"ram_really_free_gb"`
	GPUs        []GPU          `json:"gpus"`
	OwnerUse    map[int]string `json:"owner_using_gpu"` // by card
	LocalFirst  bool           `json:"local_first"`
	LocalStops  bool           `json:"local_stops_remote"`
	Controls    string         `json:"owner_controls"` // yes | no
	Here        bool           `json:"here"`           // asked from this computer itself
	Shared      bool           `json:"shared"`         // can other devices reach it?
	Device      string         `json:"device,omitempty"`
	Fingerprint string         `json:"fingerprint"` // of the certificate that other devices see
	Notes       []string       `json:"notes,omitempty"`
	Claims      []Shown        `json:"claims"`
}

// Shown is a claim as others see it.
type Shown struct {
	Claim
	CanStop bool `json:"can_stop"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.Atoi(r.FormValue("since"))
	until := pollUntil(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.change == since && s.longPoll(r, until) {
	}
	cpu, ram, _ := s.sched.used()
	_, free := memory()
	a, controls, device := asking(r), "no", ""
	if a.owner {
		controls = "yes"
	}
	if a.device != nil {
		device = a.device.Name
	}
	claims := make([]Shown, 0, len(s.sched.Claims))
	for _, c := range s.sched.Claims {
		x := Shown{*c, s.canStop(c, utc())}
		if !a.owner { // a command line may hold more than its owner meant to share
			x.Folder, x.Command = "", ""
		}
		if !may(a, c) { // and what another device wrote is for the owner
			x.Details, x.IP, x.PID = "", "", 0
		}
		claims = append(claims, x)
	}
	reply(w, 200, Status{
		Here: a.here, Shared: s.cfg.shared(), Device: device, Fingerprint: hex.EncodeToString(s.fingerprint), Notes: s.cfg.unused(),
		Program: version, Change: s.change, Now: utc(), Server: s.name, Cores: s.cfg.Cores, CPUClaimed: cpu,
		RAMBudgetGB: s.cfg.RAMBudgetGB, RAMClaimed: math.Round(ram*100) / 100, RAMFreeGB: math.Round(free*10) / 10,
		GPUs: append([]GPU{}, s.sched.GPUs...), OwnerUse: s.env.OwnerUse, LocalFirst: s.cfg.LocalFirst, LocalStops: s.cfg.LocalStops, Controls: controls, Claims: claims,
	})
}

// handlePrompt serves the rules for the sessions: the owner's own prompt.md if there is one, else
// the built-in text with this computer's figures filled in.
func (s *Server) handlePrompt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if b, err := os.ReadFile(filepath.Join(s.dir, "prompt.md")); err == nil {
		w.Write(b)
		return
	}
	var b bytes.Buffer
	if err := promptTemplate.Execute(&b, s.promptData(r)); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Write(b.Bytes())
}

type promptData struct {
	Name, URL, Client  string
	Cores, GoodCores   int
	RAM, GoodRAM       float64
	GPU, Local         bool
	GPUs               []GPU
	Windows, WaitsLong bool
	LocalFirst         bool
	LocalStops         bool
}

func (s *Server) promptData(r *http.Request) promptData {
	s.mu.Lock()
	gpus := s.sched.GPUs
	s.mu.Unlock()
	d := promptData{
		Name: s.name, URL: scheme(r) + "://" + r.Host, Client: "dunneturnstile", Local: fromHere(r),
		Cores: s.cfg.Cores, GoodCores: max(s.cfg.Cores/2, 1), RAM: s.cfg.RAMBudgetGB, GoodRAM: s.cfg.RAMBudgetGB / 2,
		GPU: len(gpus) > 0, GPUs: gpus, Windows: runtime.GOOS == "windows",
		LocalFirst: s.cfg.LocalFirst, LocalStops: s.cfg.LocalStops,
	}
	if d.Local { // sessions often lack the folder in their PATH
		d.Client = clientCommand()
	}
	return d
}

// clientCommand is how to run this program from a shell, PATH or not. On Windows it is written for PowerShell.
func clientCommand() string {
	exe, err := os.Executable()
	switch {
	case err != nil:
		return "dunneturnstile"
	case runtime.GOOS == "windows":
		return `& "` + exe + `"`
	case strings.ContainsAny(exe, " '\"$"):
		return `"` + exe + `"`
	}
	return exe
}

func scheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// guard refuses requests that a web page could make a browser send, and requests from other
// computers that lack the token.
func (s *Server) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A page whose own name was pointed at this computer arrives here with that name.
		name := r.Host
		if n, _, err := net.SplitHostPort(r.Host); err == nil {
			name = n
		}
		name = strings.ToLower(strings.TrimSuffix(strings.Trim(name, "[]"), "."))
		self := strings.ToLower(s.name)
		known := net.ParseIP(name) != nil || name == "localhost" || name == self || name == strings.TrimSuffix(self, ".local")+".local" ||
			slices.ContainsFunc(s.cfg.Names, func(n string) bool { return strings.EqualFold(n, name) })
		if !known {
			fail(w, 403, "unknown name %q for this computer: use its address, or add the name to \"names\" in config.json", clip(name, 80))
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				fail(w, 403, "cross-site request refused")
				return
			}
		}
		here, ip, path := fromHere(r), peer(r), r.URL.Path
		static := r.Method == "GET" && (path == "/" || path == "/help" || path == "/guide" || path == "/skill" || strings.HasPrefix(path, "/web/"))
		open := static || (here && r.Method == "GET" && path == "/prompt")
		if !here && r.TLS == nil {
			// An app from before 0.2 must stop and ask, as it does for a 401, and never go ahead without a turn.
			if r.Method == "GET" && path == "/" {
				http.Redirect(w, r, "https://"+r.Host+"/", http.StatusTemporaryRedirect)
				return
			}
			s.door.refuse(ip, "plain HTTP, as before version 0.2", "update the app or client on that device, then add the device again with a code")
			fail(w, 401, "this computer answers other devices over https only, since DunneTurnstile 0.2. Update this program, then ask the computer's owner for a new code: a DUNNETURNSTILE_TOKEN from before no longer works")
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); !open && site != "" && site != "same-origin" && site != "none" {
			fail(w, 403, "cross-site request refused")
			return
		}
		a, known := s.identify(r)
		pairs := r.Method == "POST" && path == "/pair" // the code stands in for the token
		if !open && !pairs && !here && a.device == nil {
			if s.door.blocked(ip) {
				fail(w, 429, "too many wrong tokens from this address. Wait a minute")
				return
			}
			if known {
				s.door.refuse(ip, "no token", "add the device: click \"Add a device\" and enter the code there")
			} else {
				s.door.strike(ip)
				s.door.refuse(ip, "a token that is not known here", "the device was removed, or its token is from before version 0.2: add it again with a code")
			}
			fail(w, 401, "this computer asks for a token. Ask its owner for a code (\"Add a device\" on its status page, or \"dunneturnstile pair\") and enter it; the dunneturnstile command does that with \"join\". Without a person: set DUNNETURNSTILE_TOKEN and DUNNETURNSTILE_FINGERPRINT")
			return
		}
		r = with(r, a)
		// A slow sender must not hold a connection for ever, nor a handler that has the lock.
		rc := http.NewResponseController(w)
		rc.SetReadDeadline(time.Now().Add(15 * time.Second))
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		r.FormValue("") // reads it all now
		rc.SetReadDeadline(time.Time{})
		h.ServeHTTP(w, r)
	})
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /claim", s.handleClaim)
	mux.HandleFunc("POST /release", s.handleRelease)
	mux.HandleFunc("POST /extend", s.handleExtend)
	mux.HandleFunc("POST /resize", s.handleResize)
	mux.HandleFunc("POST /beat", s.handleBeat)
	mux.HandleFunc("POST /owner/{action}", s.handleOwner)
	mux.HandleFunc("POST /owner/pair", s.handleNewCode)
	mux.HandleFunc("POST /owner/open", s.handleTicket)
	mux.HandleFunc("GET /owner/devices", s.handleDevices)
	mux.HandleFunc("POST /owner/devices/remove", s.handleRemoveDevice)
	mux.HandleFunc("POST /unlock", s.handleUnlock)
	mux.HandleFunc("POST /pair", s.handlePair)
	mux.HandleFunc("GET /wait", s.handleWait)
	mux.HandleFunc("GET /status", s.handleStatus)
	mux.HandleFunc("GET /prompt", s.handlePrompt)
	for path, text := range map[string][]byte{"GET /guide": guideText, "GET /skill": skillText} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(text)
		})
	}
	page := func(w http.ResponseWriter) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-cache")
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page(w)
		http.ServeFileFS(w, r, webFiles, "web/page.html")
	})
	mux.HandleFunc("GET /help", func(w http.ResponseWriter, r *http.Request) {
		page(w)
		http.ServeFileFS(w, r, webFiles, "web/help.html")
	})
	files, _ := fs.Sub(webFiles, "web")
	static := http.StripPrefix("/web/", http.FileServerFS(files))
	mux.HandleFunc("GET /web/{name...}", func(w http.ResponseWriter, r *http.Request) {
		page(w)
		static.ServeHTTP(w, r)
	})
	return s.guard(mux)
}

// serve runs until ctx is cancelled.
func serve(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cfg, err := loadConfig(dir)
	if err != nil {
		return err
	}
	extra, _ := cfg.allowed()
	s := newServer(cfg, dir)
	if s.secretsErr != nil {
		return s.secretsErr
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	go s.loop(ctx)
	srv := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 2 * time.Minute,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(quiet{}, "", 0)}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("DunneTurnstile %s on %s: %d cores, %g GB RAM, GPUs: %d", version, cfg.Listen, cfg.Cores, cfg.RAMBudgetGB, len(s.sched.GPUs))
	if cfg.shared() {
		log.Printf("other devices on the local network reach it over https, with a code first. Certificate fingerprint: %s", hex.EncodeToString(s.fingerprint))
	}
	for _, note := range cfg.unused() {
		log.Print(note)
	}
	// Where it listens on every address, it also takes this computer's own address for itself. Otherwise
	// another program could listen there in its place, and sessions here would ask that one.
	lns := []net.Listener{ln}
	if host, port, _ := net.SplitHostPort(cfg.Listen); host == "" || net.ParseIP(host).IsUnspecified() {
		for _, own := range [][2]string{{"tcp4", "127.0.0.1"}, {"tcp6", "::1"}} {
			if more, err := net.Listen(own[0], net.JoinHostPort(own[1], port)); err == nil {
				lns = append(lns, more)
			}
		}
	}
	if err := srv.Serve(newGate(s.cert, extra, s.door.refuse, lns...)); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// quiet drops what the web server says about single connections, such as a failed TLS handshake:
// anyone on the network could fill the log with it.
type quiet struct{}

func (quiet) Write(b []byte) (int, error) { return len(b), nil }
