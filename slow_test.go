package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A request whose body never comes must not hold up the others.
func TestSlowSenderHoldsUpNobody(t *testing.T) {
	s := newServer(Config{Cores: 4, RAMBudgetGB: 4}, t.TempDir())
	srv := httptest.NewServer(s.routes())
	for _, path := range []string{"/release", "/extend", "/resize", "/beat", "/claim", "/owner/stop"} {
		c, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 100\r\n\r\nk", path, srv.Listener.Addr())
	}
	time.Sleep(200 * time.Millisecond)
	client := http.Client{Timeout: 3 * time.Second}
	r, err := client.Get(srv.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
}
