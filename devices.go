package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Every device that may take turns here has a token of its own, which the service knows only by its
// hash. The owner's controls need more: the key in owner.key, which only the owner's account can
// read, or the token of a device that was added with the controls.

const (
	maxDevices  = 32                  // other devices
	maxBrowsers = 8                   // browsers on this computer that were opened with the key
	maxStrikes  = 10                  // wrong tokens or codes a minute from one address
	ticketTime  = time.Minute         // for the page to collect what "dunneturnstile open" asked for
	keptUnseen  = 60 * 24 * time.Hour // a browser on this computer that never came back
)

type Device struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Hash  string    `json:"token_sha256,omitempty"`
	Owner bool      `json:"owner"`           // may use the owner's controls
	Local bool      `json:"local,omitempty"` // a browser on this computer; its token works only here
	Added time.Time `json:"added"`
	Seen  time.Time `json:"last_seen"`
	IP    string    `json:"last_address"`
}

// Refusal is a request that was turned away, kept so that the owner can see why a device can't connect.
type Refusal struct {
	At    time.Time `json:"at"`
	IP    string    `json:"address"`
	Why   string    `json:"why"`
	Fix   string    `json:"fix,omitempty"`
	Times int       `json:"times"`
}

type strike struct {
	n     int
	since time.Time
}

// doorLog is what the door remembers. It has its own lock: the listener writes here too.
type doorLog struct {
	mu       sync.Mutex
	refused  []Refusal
	strikes  map[string]*strike
	logged   int // refusals written to the log since logSince
	logSince time.Time
}

func (d *doorLog) refuse(ip, why, fix string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := Refusal{IP: ip, Why: why, Fix: fix}
	if i := slices.IndexFunc(d.refused, func(x Refusal) bool { return x.IP == ip && x.Why == why }); i >= 0 {
		r.Times = d.refused[i].Times
		d.refused = slices.Delete(d.refused, i, i+1)
	} else if now := time.Now(); now.Sub(d.logSince) > time.Minute {
		d.logSince, d.logged = now, 0
	}
	if r.Times == 0 && d.logged < 20 { // the log must not fill up because someone keeps knocking
		d.logged++
		log.Printf("refused %s: %s", ip, why)
	}
	r.At, r.Times = utc(), r.Times+1
	if d.refused = append(d.refused, r); len(d.refused) > 50 {
		d.refused = d.refused[1:]
	}
}

func (d *doorLog) list() []Refusal {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := append([]Refusal{}, d.refused...) // never null, which the page could not read
	slices.Reverse(out)
	return out
}

// strike counts a wrong token or code.
func (d *doorLog) strike(ip string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if d.strikes == nil || len(d.strikes) > 4096 {
		d.strikes = map[string]*strike{}
	}
	s := d.strikes[ip]
	if s == nil || now.Sub(s.since) > time.Minute {
		s = &strike{since: now}
		d.strikes[ip] = s
	}
	s.n++
}

// blocked reports whether an address guessed too often to be heard for now.
func (d *doorLog) blocked(ip string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.strikes[ip]
	return s != nil && s.n >= maxStrikes && time.Since(s.since) <= time.Minute
}

func newSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func hashOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// loadOwnerKey reads the key for the owner's controls, or makes it.
func loadOwnerKey(dir string) (string, error) {
	path := filepath.Join(dir, "owner.key")
	if b, err := os.ReadFile(path); err == nil {
		if key := strings.TrimSpace(string(b)); len(key) >= 32 {
			return key, nil
		}
	}
	key := newSecret()
	return key, writeFile(path, []byte(key+"\n"))
}

// loadSecrets reads what the service must keep to itself: its certificate, the owner's key and the
// devices it knows.
func (s *Server) loadSecrets() error {
	tighten(s.dir)
	var err error
	if s.cert, s.fingerprint, err = loadCert(s.dir, s.name); err != nil {
		return err
	}
	key, err := loadOwnerKey(s.dir)
	if err != nil {
		return err
	}
	s.ownerHash = hashOf(key)
	b, err := os.ReadFile(filepath.Join(s.dir, "devices.json"))
	if err == nil {
		if err := json.Unmarshal(b, &s.devices); err != nil {
			return fmt.Errorf("devices.json: %w", err)
		}
	}
	tighten(s.dir)
	return nil
}

// saveDevices writes the devices down. Call with mu held.
func (s *Server) saveDevices() {
	b, _ := json.MarshalIndent(s.devices, "", "  ")
	if err := writeFile(filepath.Join(s.dir, "devices.json"), append(b, '\n')); err != nil {
		log.Print(err)
	}
	s.devicesChanged = false
}

// addDevice makes a device and its token. Call with mu held.
func (s *Server) addDevice(name, ip string, owner, local bool) (*Device, string, error) {
	n, oldest := 0, -1
	for i, d := range s.devices {
		if d.Local != local {
			continue
		}
		if n++; oldest < 0 || d.Seen.Before(s.devices[oldest].Seen) {
			oldest = i
		}
	}
	switch {
	case local && n >= maxBrowsers:
		s.devices = slices.Delete(s.devices, oldest, oldest+1)
	case n >= maxDevices:
		return nil, "", fmt.Errorf("this computer knows %d devices already. Remove one that is no longer used: dunneturnstile devices", maxDevices)
	}
	if name = clip(name, 40); name == "" {
		name = "a device at " + ip
	}
	base := name
	taken := func(n string) bool { // this computer's own name too: a device must not pass for it
		own := strings.TrimSuffix(strings.ToLower(s.name), ".local")
		return strings.TrimSuffix(strings.ToLower(n), ".local") == own || slices.ContainsFunc(s.devices, func(d *Device) bool { return strings.EqualFold(d.Name, n) })
	}
	for i := 2; taken(name); i++ {
		name = fmt.Sprintf("%s (%d)", base, i)
	}
	token, id := newSecret(), make([]byte, 4)
	rand.Read(id)
	now := utc()
	d := &Device{ID: hex.EncodeToString(id), Name: name, Hash: hashOf(token), Owner: owner, Local: local, Added: now, Seen: now, IP: ip}
	s.devices = append(s.devices, d)
	s.saveDevices()
	return d, token, nil
}

// who is asking: what a request may do follows from it.
type who struct {
	here   bool    // from this computer itself
	owner  bool    // with the owner's key, or as a device that has the controls
	device *Device // nil without a token that is known
}

type whoKey struct{}

func asking(r *http.Request) who {
	w, _ := r.Context().Value(whoKey{}).(who)
	return w
}

func with(r *http.Request, w who) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), whoKey{}, w))
}

// peer is the address a request comes from.
func peer(r *http.Request) string {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	return ip
}

// identify finds out who sent a request. known is false if it carries a token that fits nothing,
// which on this computer itself is as good as none.
func (s *Server) identify(r *http.Request) (w who, known bool) {
	w.here = fromHere(r)
	token := r.Header.Get(tokenHeader)
	if token == "" {
		return w, true
	}
	sum := hashOf(token)
	if w.here && same(sum, s.ownerHash) {
		w.owner = true
		return w, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if same(sum, d.Hash) && (w.here || !d.Local) {
			if now := utc(); now.Sub(d.Seen) > time.Minute || d.IP != peer(r) {
				d.Seen, d.IP, s.devicesChanged = now, peer(r), true
			}
			w.device, w.owner = d, d.Owner
			return w, true
		}
	}
	return w, false
}

// may reports whether someone may change a claim: the owner any, a device its own, and a session on
// this computer those that were made here.
func may(a who, c *Claim) bool {
	switch {
	case a.owner:
		return true
	case a.here:
		return c.Device == ""
	}
	return a.device != nil && c.Device == a.device.ID
}

// ownerOnly turns everyone else away, and says whether the request may go on.
func (s *Server) ownerOnly(w http.ResponseWriter, r *http.Request) bool {
	a := asking(r)
	switch {
	case a.owner:
		return true
	case a.here:
		fail(w, 403, "the owner's controls need this computer's key. The owner has it: use the dunneturnstile command from the owner's account, or \"dunneturnstile open\" for the status page")
	default:
		fail(w, 403, "this device was added without the owner's controls")
	}
	return false
}

type deviceList struct {
	Devices     []Device  `json:"devices"`
	Refused     []Refusal `json:"refused"`
	Shared      bool      `json:"shared"`
	Fingerprint string    `json:"fingerprint"`
	CurlPin     string    `json:"curl_pin"`
	Addresses   []string  `json:"addresses"`
}

// handleDevices shows the owner which devices may take turns, and who was turned away lately.
func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	if !s.ownerOnly(w, r) {
		return
	}
	out := deviceList{Devices: []Device{}, Refused: s.door.list(), Shared: s.cfg.shared(), Fingerprint: hex.EncodeToString(s.fingerprint),
		CurlPin: curlPin(s.cert), Addresses: homeAddresses(s.cfg.Listen)}
	s.mu.Lock()
	for _, d := range s.devices {
		x := *d
		x.Hash = ""
		out.Devices = append(out.Devices, x)
	}
	s.mu.Unlock()
	reply(w, 200, out)
}

// handleRemoveDevice shuts a device out. Its claims go with it, and its sessions are told.
func (s *Server) handleRemoveDevice(w http.ResponseWriter, r *http.Request) {
	if !s.ownerOnly(w, r) {
		return
	}
	id, name := r.FormValue("id"), r.FormValue("name")
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.devices, func(d *Device) bool { return d.ID == id || (id == "" && strings.EqualFold(d.Name, name)) })
	if i < 0 {
		fail(w, 404, "no such device")
		return
	}
	d := s.devices[i]
	s.devices = slices.Delete(s.devices, i, i+1)
	s.saveDevices()
	freed := 0
	for _, c := range slices.Clone(s.sched.Claims) {
		if c.Device == d.ID {
			s.sched.remove(c)
			s.remember(ended{c.ID, c.Key, "the owner removed this device, and its claims with it. Don't claim again before you have asked", false, c.Device})
			freed++
		}
	}
	log.Printf("device %s (%s) removed by the owner from %s, %d claims freed", d.ID, d.Name, peer(r), freed)
	s.step()
	reply(w, 200, map[string]any{"id": d.ID, "name": d.Name, "message": fmt.Sprintf("Removed %s. Its token no longer works.", d.Name)})
}

// handleTicket lets the owner open the status page with the controls: the page hands the ticket
// back at once and gets a token of its own, so that the key itself never reaches a browser.
func (s *Server) handleTicket(w http.ResponseWriter, r *http.Request) {
	if !s.ownerOnly(w, r) {
		return
	}
	if !asking(r).here {
		fail(w, 403, "only on the computer itself")
		return
	}
	ticket := newSecret()[:32]
	s.mu.Lock()
	s.ticket, s.ticketUntil = hashOf(ticket), utc().Add(ticketTime)
	s.mu.Unlock()
	reply(w, 200, map[string]any{"ticket": ticket})
}

func (s *Server) handleUnlock(w http.ResponseWriter, r *http.Request) {
	a := asking(r)
	if !a.here {
		fail(w, 403, "only on the computer itself")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ticket == "" || !utc().Before(s.ticketUntil) || !same(hashOf(r.FormValue("ticket")), s.ticket) {
		fail(w, 403, "that link has been used, or it is over a minute old. Run \"dunneturnstile open\" again")
		return
	}
	s.ticket = ""
	if a.device != nil && a.device.Local && a.device.Owner { // this browser has the controls already
		reply(w, 200, map[string]any{"keep": true})
		return
	}
	_, token, err := s.addDevice("A browser on this computer", peer(r), true, true)
	if err != nil {
		fail(w, 409, "%v", err)
		return
	}
	reply(w, 200, map[string]any{"token": token})
}

// tidyDevices forgets browsers on this computer that never came back, and saves who was seen. Call with mu held.
func (s *Server) tidyDevices(now time.Time) {
	before := len(s.devices)
	s.devices = slices.DeleteFunc(s.devices, func(d *Device) bool { return d.Local && now.Sub(d.Seen) > keptUnseen })
	if s.devicesChanged && now.Sub(s.devicesSaved) > 5*time.Minute || len(s.devices) != before {
		s.devicesSaved = now
		s.saveDevices()
	}
}
