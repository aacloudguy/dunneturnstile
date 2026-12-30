package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// The client's side of other computers: which ones it was added to, with the certificate each showed
// then and the token it gave. A token goes only to the computer it is for, over TLS, and only after
// that computer has shown that same certificate again.

// known is one computer that this one was added to.
type known struct {
	URL         string    `json:"url"`
	Server      string    `json:"server"`
	Fingerprint string    `json:"fingerprint"`
	Token       string    `json:"token"`
	Owner       bool      `json:"owner"`
	Added       time.Time `json:"added"`
}

func knownPath() string { return filepath.Join(clientDir(), "servers.json") }

func loadKnown() (list []known) {
	if b, err := os.ReadFile(knownPath()); err == nil {
		json.Unmarshal(b, &list)
	}
	return
}

func saveKnown(k known) error {
	list := slices.DeleteFunc(loadKnown(), func(x known) bool { return x.URL == k.URL })
	b, _ := json.MarshalIndent(append(list, k), "", "  ")
	if err := os.MkdirAll(clientDir(), 0o700); err != nil {
		return err
	}
	return writeFile(knownPath(), append(b, '\n'))
}

// refused is a server that the client will not talk to, as opposed to one that doesn't answer.
type refused struct{ why string }

func (e refused) Error() string { return e.why }

// tidyURL makes every spelling of one server equal, so that a nested "run" recognises it and a token
// finds its server. Another computer is always reached over https, this one over plain HTTP.
func tidyURL(v string) string {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	if !strings.Contains(v, "://") {
		v = "x://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.Hostname() == "" {
		return v
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "7790"
	}
	if isLoopback(host) {
		if host == "localhost" {
			host = "127.0.0.1"
		}
		if u.Scheme != "https" {
			return "http://" + net.JoinHostPort(host, port)
		}
	}
	return "https://" + net.JoinHostPort(host, port)
}

func (c client) local() bool {
	u, err := url.Parse(c.base)
	return err == nil && u.Scheme == "http" && isLoopback(u.Hostname())
}

func (c client) host() string {
	if u, err := url.Parse(c.base); err == nil {
		return u.Host
	}
	return c.base
}

// newClient makes a client for one server. asOwner makes it use the owner's key, on this computer.
func newClient(base string, asOwner bool, data string) client {
	c := client{base: tidyURL(base)}
	if c.local() { // sessions here need no token, and a token for another computer has no business here
		key, err1 := os.ReadFile(filepath.Join(data, "owner.key"))
		if block, _ := pem.Decode(readFile(filepath.Join(data, "tls.crt"))); asOwner && err1 == nil && block != nil {
			sum := sha256.Sum256(block.Bytes)
			c.token, c.pin, c.proven = strings.TrimSpace(string(key)), sum[:], true
		}
	} else {
		pin := os.Getenv("DUNNETURNSTILE_FINGERPRINT")
		if c.token = os.Getenv("DUNNETURNSTILE_TOKEN"); c.token == "" || pin == "" {
			c.token, pin = "", ""
			for _, k := range loadKnown() {
				if k.URL == c.base {
					c.token, pin = k.Token, k.Fingerprint
				}
			}
		}
		c.pin, _ = parseFingerprint(pin)
	}
	c.web = pinned(func(seen []byte) error {
		switch {
		case c.pin == nil:
			return refused{fmt.Sprintf("this computer was not added to %s yet. Ask its owner for a code, then run: dunneturnstile join %s", c.host(), c.host())}
		case !bytes.Equal(seen, c.pin):
			return refused{fmt.Sprintf("%s shows another certificate than when this computer was added to it. Nothing was sent. If its owner made a new certificate, run \"dunneturnstile join %s\" again; if not, something on the network is answering in its place", c.host(), c.host())}
		}
		return nil
	})
	return c
}

// pinned makes an HTTP client that goes on only if check accepts the fingerprint of the server's
// certificate. The certificate is the service's own, so nothing else about it can be checked.
// No proxy: the server is this computer or one beside it. No redirects: a token must not follow one.
func pinned(check func(fingerprint []byte) error) *http.Client {
	conf := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // replaced by VerifyConnection, which is stricter: this one certificate only
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return refused{"the server showed no certificate"}
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			return check(sum[:])
		},
	}
	return &http.Client{
		Timeout:       70 * time.Second,
		Transport:     &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second, TLSClientConfig: conf, TLSHandshakeTimeout: 10 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// join adds this computer to another one, with a code that its owner made there.
func join(address, code, fingerprint, name string) error {
	if address == "" {
		return errors.New("say which computer: dunneturnstile join ADDRESS, such as 192.168.1.20")
	}
	c := client{base: tidyURL(address)}
	if c.local() {
		return errors.New("this computer itself needs no code")
	}
	var pin []byte
	if fingerprint != "" {
		var err error
		if pin, err = parseFingerprint(fingerprint); err != nil {
			return err
		}
	}
	if code == "" {
		fmt.Fprintf(os.Stderr, "The code from %s (its status page, \"Add a device\"): ", c.host())
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		code = line
	}
	switch code = digits(code); len(code) {
	case 12:
	case 6:
		return errors.New("that is a 6-digit code from before version 0.2. Update DunneTurnstile on the other computer first")
	default:
		return errors.New("a code has 12 digits")
	}
	var seen []byte
	c.web = pinned(func(fp []byte) error {
		switch {
		case pin != nil && !bytes.Equal(fp, pin):
			return refused{fmt.Sprintf("%s shows another certificate than the fingerprint says. Nothing was sent. Something on the network may be answering in its place", c.host())}
		case !codeFits(code, fp):
			return refused{fmt.Sprintf("the code doesn't fit the certificate that %s shows. Nothing was sent. Most often a digit was mistyped: check the code. If it is right, something on the network is answering in that computer's place, and you should not go on there", c.host())}
		}
		seen = fp
		return nil
	})
	if name == "" {
		name, _ = os.Hostname()
	}
	a, err := c.post("/pair", url.Values{"code": {code}, "name": {name}})
	if err != nil {
		return explain(c, err)
	}
	if a.Error != "" || a.Token == "" {
		return errors.New(cmpOr(a.Error, "no token came back"))
	}
	if err := saveKnown(known{URL: c.base, Server: a.Server, Fingerprint: hex.EncodeToString(seen), Token: a.Token, Owner: a.Owner, Added: utc()}); err != nil {
		return fmt.Errorf("added, but the token could not be kept: %w", err)
	}
	fmt.Printf("Added. This computer may now take turns on %s, as %q.\n", a.Server, a.Device)
	if a.Owner {
		fmt.Println("It has the owner's controls there too.")
	}
	fmt.Printf("Its certificate's fingerprint, which \"dunneturnstile fingerprint\" shows there too:\n  %s\n", hex.EncodeToString(seen))
	fmt.Printf("To see whose turn it is there:\n  %s status --url %s\n", clientCommand(), c.base)
	fmt.Printf("For your AI sessions' instructions:\n  Run `%s prompt --url %s` and follow it before any heavy job on %s.\n", clientCommand(), c.base, a.Server)
	return nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// explain says in plain words why a server could not be talked to.
func explain(c client, err error) error {
	var r refused
	switch {
	case errors.As(err, &r):
		return r
	case strings.Contains(err.Error(), "first record does not look like a TLS handshake"):
		return fmt.Errorf("%s answers, but not over https: it runs a DunneTurnstile from before version 0.2, or something else. Update it there first", c.host())
	}
	return fmt.Errorf("%s doesn't answer: %w. Run \"dunneturnstile doctor %s\" to find out why", c.host(), err, c.host())
}

// doctor finds out why a server can't be used, one step at a time, and says what to do about it.
func doctor(c client) int {
	say := func(ok bool, what, fix string) bool {
		mark := "ok      "
		if !ok {
			mark = "PROBLEM "
		}
		fmt.Println(mark + what)
		if !ok && fix != "" {
			fmt.Println("        -> " + fix)
		}
		return ok
	}
	fmt.Printf("Looking at %s\n", c.base)
	conn, err := net.DialTimeout("tcp", c.host(), 4*time.Second)
	if err != nil {
		where := "On that computer, \"dunneturnstile status\" says whether the service runs; its installer's option for the home network lets other devices in; a firewall there must allow TCP port " + portOf(c.host()) + "."
		if c.local() {
			where = "The service is not running on this computer, or it listens elsewhere: see \"listen\" in config.json, and the service's log."
		}
		say(false, fmt.Sprintf("nothing answers at %s (%v)", c.host(), err), where)
		return 1
	}
	conn.Close()
	say(true, "something answers at "+c.host(), "")
	if !c.local() {
		var seen []byte
		probe := pinned(func(fp []byte) error { seen = fp; return refused{"looked"} })
		_, err := probe.Get(c.base + "/")
		switch {
		case seen != nil:
			say(true, "it speaks https; its certificate's fingerprint is "+hex.EncodeToString(seen), "")
		case strings.Contains(err.Error(), "first record does not look like a TLS handshake"):
			say(false, "it answers without https", "It runs a DunneTurnstile from before version 0.2, or it is another program. Update DunneTurnstile there.")
			return 1
		default:
			say(false, fmt.Sprintf("it closed the connection (%v)", err), "It turns away addresses that are not on its own local network. On that computer, \"dunneturnstile devices\" lists who was refused and why; \"allow_from\" in its config.json lets a VPN or another subnet in.")
			return 1
		}
		switch {
		case c.pin == nil:
			say(false, "this computer was not added to it yet", fmt.Sprintf("Ask its owner for a code (\"Add a device\" on its status page), then run: dunneturnstile join %s", c.host()))
			return 1
		case !bytes.Equal(seen, c.pin):
			say(false, "its certificate is not the one from when this computer was added: "+hex.EncodeToString(c.pin), fmt.Sprintf("Compare with \"dunneturnstile fingerprint\" on that computer. If it shows the new one, run \"dunneturnstile join %s\" again. If it shows the old one, something on the network answers in its place.", c.host()))
			return 1
		}
		say(true, "the certificate is the one this computer was added to", "")
	}
	s, code, err := c.fetchStatusCode(-1, 0)
	switch {
	case err != nil && code == 401:
		say(false, "it does not accept this computer's token", fmt.Sprintf("The device was removed there, or the token is an old one. Run \"dunneturnstile join %s\" with a new code.", c.host()))
		return 1
	case err != nil:
		say(false, fmt.Sprintf("no status (%v)", err), "")
		return 1
	}
	as := "a session on the computer itself"
	if s.Device != "" {
		as = fmt.Sprintf("the device %q", s.Device)
	}
	say(true, fmt.Sprintf("%s runs DunneTurnstile %s and takes you for %s; the owner's controls: %s", s.Server, s.Program, as, s.Controls), "")
	for _, n := range s.Notes {
		fmt.Println("note    " + n)
	}
	if c.local() && !s.Shared {
		fmt.Println("note    Only this computer can reach it. To let other devices in, run its installer again with the option for the home network.")
	}
	fmt.Println("All is well.")
	return 0
}

func portOf(hostport string) string {
	_, port, _ := net.SplitHostPort(hostport)
	return port
}

// devices lists who may take turns from elsewhere, and who was turned away lately.
func (c client) devices() {
	r, err := c.send("GET", "/owner/devices", nil)
	if err != nil {
		c.must(answer{}, err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		c.must(decode(r, nil))
	}
	var d deviceList
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAnswer)).Decode(&d); err != nil {
		c.must(answer{}, err)
	}
	if !d.Shared {
		fmt.Println("Only this computer can reach the service: other devices can't connect until its installer is run with the option for the home network.")
	}
	if len(d.Devices) == 0 {
		fmt.Println("No devices were added.")
	}
	for _, x := range d.Devices {
		kind := ""
		if x.Owner {
			kind = ", with the owner's controls"
		}
		fmt.Printf("%s  %s%s: added %s, last seen %s from %s\n", x.ID, clean(x.Name), kind, x.Added.Local().Format("2006-01-02"), x.Seen.Local().Format("2006-01-02 15:04"), clean(x.IP))
	}
	if len(d.Refused) > 0 {
		fmt.Println("\nTurned away lately:")
	}
	for _, x := range d.Refused {
		fmt.Printf("  %s  %s: %s", x.At.Local().Format("15:04"), clean(x.IP), clean(x.Why))
		if x.Times > 1 {
			fmt.Printf(" (%d times)", x.Times)
		}
		fmt.Println()
		if x.Fix != "" {
			fmt.Println("         -> " + clean(x.Fix))
		}
	}
	fmt.Printf("\nCertificate fingerprint: %s\nTo remove a device: dunneturnstile devices remove NAME\n", d.Fingerprint)
}

func readFile(path string) []byte {
	b, _ := os.ReadFile(path)
	return b
}

// openPage shows the status page. A ticket for the owner's controls must not be seen on a command line, where
// every program on the computer could read it and use it first, so the browser gets it from a file that is
// the owner's alone and that is gone a moment later.
func openPage(target string) error {
	if !strings.Contains(target, "#") {
		return openBrowser(target)
	}
	f, err := os.CreateTemp("", "dunneturnstile-*.html")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	fmt.Fprintf(f, "<!doctype html><meta charset=\"utf-8\"><title>DunneTurnstile</title><meta http-equiv=\"refresh\" content=\"0;url=%s\">\n", html.EscapeString(target))
	f.Close()
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(f.Name())}
	if runtime.GOOS == "windows" {
		u.Path = "/" + u.Path
	}
	if err := openBrowser(u.String()); err != nil {
		return err
	}
	time.Sleep(8 * time.Second) // until the browser has read it
	return nil
}

// pageURL is the status page, with a ticket for the owner's controls if this client may have one.
func (c client) pageURL() string {
	if a, err := c.post("/owner/open", nil); err == nil && a.Ticket != "" {
		return c.base + "/#unlock=" + a.Ticket
	}
	return c.base
}

func openBrowser(target string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("/usr/bin/open", target).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	}
	return exec.Command("xdg-open", target).Start()
}
