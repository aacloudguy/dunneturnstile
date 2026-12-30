package main

import "testing"

func TestTrayIcon(t *testing.T) {
	const size = 22 + 40 + 32*32*4 + 32*4
	seen := map[string]bool{}
	for _, g := range [][]float64{nil, {0, 0}, {1, 1}, {0, 0, 0}, {0.5, 0.5, 1}} {
		b := trayIcon(g, false)
		if len(b) != size {
			t.Fatal(g, len(b))
		}
		seen[string(b)] = true
	}
	seen[string(trayIcon([]float64{0, 0}, true))] = true
	if len(seen) != 6 {
		t.Fatal("every state must look different:", len(seen))
	}
}
