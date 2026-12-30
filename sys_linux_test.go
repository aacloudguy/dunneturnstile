package main

import "testing"

func TestParseStat(t *testing.T) {
	if name, parent, ok := parseStat("42 (a (b) c) S 7 42 42 0"); !ok || name != "a (b) c" || parent != 7 {
		t.Fatal(name, parent, ok)
	}
	for _, bad := range []string{"", "42", "42 (a", "42 (a) S", "42 )a( S 7"} {
		if _, _, ok := parseStat(bad); ok {
			t.Errorf("%q was accepted", bad)
		}
	}
}
