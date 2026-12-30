package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Pairing adds another device of the owner's without anyone typing a token: the owner asks for a
// code on this computer and enters it on the device, which gets a token of its own in return.
//
// The code has two halves of six digits. The first is random. The second is worked out from the
// first and the fingerprint of this service's certificate, so the device can tell, before it sends
// anything, whether it really talks to the computer that made the code. Someone in between who
// answers with another certificate doesn't know the first half and can only hope: see codeCheck.
// There is one code at a time. It works once, for a few minutes, and a few wrong tries end it.
const (
	pairingTime  = 10 * time.Minute
	pairingTries = 5
)

type pairing struct {
	code  string // "" when there is none
	until time.Time
	tries int  // left
	owner bool // the device gets the owner's controls too
}

// codeCheck is the second half of a code: HMAC-SHA256 with the first half as its key over the
// certificate's fingerprint (the 32 bytes), its first 4 bytes read as a number, modulo a million.
func codeCheck(first string, fingerprint []byte) string {
	m := hmac.New(sha256.New, []byte(first))
	m.Write(fingerprint)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(m.Sum(nil))%1_000_000)
}

// codeFits reports whether a code belongs to the certificate with this fingerprint.
func codeFits(code string, fingerprint []byte) bool {
	return len(code) == 12 && same(codeCheck(code[:6], fingerprint), code[6:])
}

func digits(v string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, v)
}

func spaced(code string) string { return code[:4] + " " + code[4:8] + " " + code[8:] }

// shared reports whether other computers can reach the service.
func (c Config) shared() bool {
	host, _, err := net.SplitHostPort(c.Listen)
	return err == nil && !isLoopback(host)
}

// handleNewCode makes a pairing code, for the owner.
func (s *Server) handleNewCode(w http.ResponseWriter, r *http.Request) {
	if !s.ownerOnly(w, r) {
		return
	}
	if !s.cfg.shared() {
		how := "answer Yes when it asks about other devices"
		switch runtime.GOOS {
		case "linux":
			how = "with --lan: ./install.sh --lan"
		case "windows":
			how += " (from the source: install.ps1 -Lan)"
		default:
			how += " (from the source: ./install.sh --lan)"
		}
		fail(w, 409, "other devices can't reach this computer's DunneTurnstile yet. Run its installer again and %s", how)
		return
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		fail(w, 500, "no code could be made: %v", err)
		return
	}
	first := fmt.Sprintf("%06d", n)
	code := first + codeCheck(first, s.fingerprint)
	until, owner := utc().Add(pairingTime), truthy(r.FormValue("owner"))
	s.mu.Lock()
	s.pair = pairing{code, until, pairingTries, owner}
	s.mu.Unlock()
	at := homeAddresses(s.cfg.Listen)
	_, port, _ := net.SplitHostPort(s.cfg.Listen)
	message := fmt.Sprintf("Code %s, for one device, until %s.", spaced(code), until.Local().Format("15:04"))
	if owner {
		message += " That device will have your controls too."
	}
	join, base := "", ""
	if len(at) > 0 {
		message += " This computer's address: " + strings.Join(at, " or ") + "."
		target := at[0]
		if port != "7790" {
			target = net.JoinHostPort(target, port)
		}
		base = tidyURL(target)
		join = fmt.Sprintf("dunneturnstile join %s --code %s --fingerprint %s", target, code, hex.EncodeToString(s.fingerprint))
		message += "\nOn another computer with the dunneturnstile command, paste this:\n  " + join
	}
	log.Printf("pairing: the owner made a code from %s", peer(r))
	reply(w, 200, map[string]any{"code": code, "until": until, "addresses": at, "owner": owner, "join": join, "url": base,
		"fingerprint": hex.EncodeToString(s.fingerprint), "message": message})
}

// handlePair gives a token to whoever has the code.
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	given, ip := digits(r.FormValue("code")), peer(r)
	if s.door.blocked(ip) {
		fail(w, 429, "too many wrong tries from this address. Wait a minute")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pair.code == "" || !utc().Before(s.pair.until) {
		s.pair = pairing{}
		fail(w, 410, "there is no code to enter now, or it has ended. Make a new one on this computer's DunneTurnstile page")
		return
	}
	if !same(given, s.pair.code) {
		s.door.strike(ip)
		why := "a wrong code"
		if len(given) == 6 {
			why = "a 6-digit code, as before version 0.2"
		}
		if s.pair.tries--; s.pair.tries <= 0 {
			s.pair = pairing{}
			s.door.refuse(ip, why, "too many wrong tries ended the code: make a new one")
			fail(w, 410, "too many wrong codes. Make a new one on this computer's DunneTurnstile page")
			return
		}
		s.door.refuse(ip, why, "enter all 12 digits; an app that asks for 6 must be updated")
		fail(w, 403, "that is not the code. It has 12 digits")
		return
	}
	d, token, err := s.addDevice(r.FormValue("name"), ip, s.pair.owner, false)
	if err != nil {
		fail(w, 409, "%v", err)
		return
	}
	s.pair = pairing{}
	log.Printf("pairing: %s at %s was added as device %s (owner's controls: %v)", d.Name, ip, d.ID, d.Owner)
	reply(w, 200, map[string]any{"token": token, "server": s.name, "device": d.Name, "owner": d.Owner, "fingerprint": hex.EncodeToString(s.fingerprint)})
}

// homeAddresses are the addresses at which devices on the same network reach this computer.
func homeAddresses(listen string) []string {
	out := []string{}
	if host, _, err := net.SplitHostPort(listen); err == nil && host != "" && !net.ParseIP(host).IsUnspecified() {
		return append(out, host)
	}
	cards, _ := net.Interfaces()
	for _, card := range cards {
		if card.Flags&net.FlagUp == 0 || card.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		all, _ := card.Addrs()
		for _, a := range all {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				out = append(out, n.IP.String())
			}
		}
	}
	// Virtual machines have networks of their own here. The address that leads out of this computer comes first, as the
	// one that other devices most likely reach. Nothing is sent: "connecting" UDP only looks up the route.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok {
			out = putFirst(out, a.IP.String())
		}
		c.Close()
	}
	return out
}

func putFirst(all []string, first string) []string {
	if i := slices.Index(all, first); i > 0 {
		return append([]string{first}, slices.Delete(slices.Clone(all), i, i+1)...)
	}
	return all
}

// changeConfig changes config.json, which must stay valid. Every other setting stays.
func changeConfig(dir string, change func(cfg *Config, host, port string)) (Config, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Config{}, err
	}
	cfg, err := loadConfig(dir)
	if err != nil {
		return cfg, err
	}
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return cfg, err
	}
	change(&cfg, host, port)
	if err := cfg.check(); err != nil {
		return cfg, err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return cfg, err
	}
	return cfg, writeFile(filepath.Join(dir, "config.json"), append(b, '\n'))
}

// stopSharing closes the service to other computers again. The devices stay known, so that they
// still fit if it is opened again.
func stopSharing(dir string) (Config, error) {
	return changeConfig(dir, func(cfg *Config, host, port string) {
		if !isLoopback(host) {
			cfg.Listen = net.JoinHostPort("127.0.0.1", port)
		}
	})
}

// shareOnNetwork opens the service to other computers in config.json. Every other setting stays.
// For the installers.
func shareOnNetwork(dir string) (Config, error) {
	return changeConfig(dir, func(cfg *Config, host, port string) {
		if isLoopback(host) {
			cfg.Listen = net.JoinHostPort("0.0.0.0", port)
		}
	})
}
