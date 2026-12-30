package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Other devices reach the service over TLS only. It has no name that a public authority could
// vouch for, so it makes its own certificate once, and a device remembers that certificate's
// fingerprint when it is added. On this computer itself plain HTTP stays, on the same port.

const (
	maxConns     = 1024             // from other computers at a time, in all
	maxConnsFrom = 64               // and from one other computer
	sniffTime    = 10 * time.Second // for a connection's first byte
)

// writeFile replaces a file in one step, readable by its owner only.
func writeFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadCert reads the service's certificate, or makes it at the first start. It is never replaced by
// itself: every device that was added knows this one.
func loadCert(dir, name string) (tls.Certificate, []byte, error) {
	crt, key := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	_, err1 := os.Stat(crt)
	_, err2 := os.Stat(key)
	if errors.Is(err1, os.ErrNotExist) && errors.Is(err2, os.ErrNotExist) {
		if err := makeCert(crt, key, name); err != nil {
			return tls.Certificate{}, nil, err
		}
	}
	c, err := tls.LoadX509KeyPair(crt, key)
	if err != nil {
		return c, nil, fmt.Errorf("%s and %s: %w. To make a new certificate, delete both and restart; every device must then be added again", crt, key, err)
	}
	sum := sha256.Sum256(c.Certificate[0])
	return c, sum[:], nil
}

func makeCert(crt, key, name string) error {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return err
	}
	now := time.Now()
	t := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "DunneTurnstile on " + name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(20, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: []string{"localhost"},
	}
	if name != "" {
		t.DNSNames = append(t.DNSNames, name, name+".local")
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return err
	}
	if err := writeFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})); err != nil {
		return err
	}
	return writeFile(crt, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// curlPin is the same certificate as curl's --pinnedpubkey wants it.
func curlPin(c tls.Certificate) string {
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(sum[:])
}

// parseFingerprint reads a fingerprint as people paste it: hex, with or without colons and spaces.
func parseFingerprint(v string) ([]byte, error) {
	clean := make([]byte, 0, len(v))
	for i := 0; i < len(v); i++ {
		if c := v[i]; c != ':' && c != ' ' && c != '-' {
			clean = append(clean, c)
		}
	}
	b, err := hex.DecodeString(string(clean))
	if err != nil || len(b) != sha256.Size {
		return nil, errors.New("a fingerprint is 64 characters, 0-9 and a-f")
	}
	return b, nil
}

// localNets are this computer's own addresses, each with the network it is on.
type localNets struct {
	mu   sync.Mutex
	at   time.Time
	nets []netip.Prefix
}

func (l *localNets) get() []netip.Prefix {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.at) < 10*time.Second {
		return l.nets
	}
	l.at, l.nets = time.Now(), nil
	all, _ := net.InterfaceAddrs()
	for _, a := range all {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		ones, _ := n.Mask.Size()
		ip = ip.Unmap()
		l.nets = append(l.nets, netip.PrefixFrom(ip, min(ones, ip.BitLen())))
	}
	return l.nets
}

// nearby reports whether an address may talk to the service at all: this computer, a private address
// on a network that this computer is directly on, or one that the owner let in with allow_from.
func nearby(a netip.Addr, own, extra []netip.Prefix) bool {
	a = a.Unmap().WithZone("")
	if a.IsLoopback() {
		return true
	}
	for _, p := range extra {
		if p.Contains(a) {
			return true
		}
	}
	home := a.IsPrivate() || a.IsLinkLocalUnicast()
	for _, p := range own {
		if p.Addr() == a || (home && p.Masked().Contains(a)) {
			return true
		}
	}
	return false
}

// gate is the service's door. It turns away what is not from the local network, keeps count, and
// tells TLS from plain HTTP by a connection's first byte.
type gate struct {
	net.Listener // the first one, for its address
	all          []net.Listener
	closing      sync.Once
	tls          *tls.Config
	nets         *localNets
	extra        []netip.Prefix
	refuse       func(ip, why, fix string)
	ready        chan net.Conn
	done         chan struct{}
	mu           sync.Mutex
	open         int
	from         map[netip.Addr]int
}

func newGate(cert tls.Certificate, extra []netip.Prefix, refuse func(ip, why, fix string), lns ...net.Listener) *gate {
	g := &gate{Listener: lns[0], all: lns, nets: &localNets{}, extra: extra, refuse: refuse, ready: make(chan net.Conn), done: make(chan struct{}), from: map[netip.Addr]int{}}
	g.tls = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"}}
	for _, ln := range lns {
		go g.run(ln)
	}
	return g
}

// Close closes every listener, and lets go of whoever waits in Accept.
func (g *gate) Close() (err error) {
	g.closing.Do(func() {
		for _, ln := range g.all {
			err = errors.Join(err, ln.Close())
		}
		close(g.done)
	})
	return err
}

func (g *gate) run(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			log.Printf("accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		t, ok := c.RemoteAddr().(*net.TCPAddr)
		if !ok {
			c.Close()
			continue
		}
		a := t.AddrPort().Addr().Unmap().WithZone("")
		if !nearby(a, g.nets.get(), g.extra) {
			g.refuse(a.String(), "it is not on this computer's local network", `if it is yours, such as over a VPN, add its address or range to "allow_from" in config.json and restart`)
			c.Close()
			continue
		}
		if !g.enter(a) {
			g.refuse(a.String(), "too many connections at once", "")
			c.Close()
			continue
		}
		go g.sniff(&counted{Conn: c, leave: func() { g.leave(a) }})
	}
}

func (g *gate) enter(a netip.Addr) bool {
	if a.IsLoopback() { // whatever the network does, this computer's own sessions get through
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open >= maxConns || g.from[a] >= maxConnsFrom {
		return false
	}
	g.open++
	g.from[a]++
	return true
}

func (g *gate) leave(a netip.Addr) {
	if a.IsLoopback() {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open--
	if g.from[a]--; g.from[a] <= 0 {
		delete(g.from, a)
	}
}

// sniff waits for the first byte, which says whether TLS follows.
func (g *gate) sniff(c net.Conn) {
	c.SetReadDeadline(time.Now().Add(sniffTime))
	r := bufio.NewReaderSize(c, 2048)
	first, err := r.Peek(1)
	if err != nil {
		c.Close()
		return
	}
	c.SetReadDeadline(time.Time{})
	var out net.Conn = &peeked{c, r}
	if first[0] == 0x16 { // a TLS handshake
		out = tls.Server(out, g.tls)
	}
	select {
	case g.ready <- out:
	case <-g.done:
		c.Close()
	}
}

func (g *gate) Accept() (net.Conn, error) {
	select {
	case c := <-g.ready:
		return c, nil
	case <-g.done:
		return nil, net.ErrClosed
	}
}

type counted struct {
	net.Conn
	once  sync.Once
	leave func()
}

func (c *counted) Close() error {
	c.once.Do(c.leave)
	return c.Conn.Close()
}

type peeked struct {
	net.Conn
	r *bufio.Reader
}

func (p *peeked) Read(b []byte) (int, error) { return p.r.Read(b) }
