package sys

import "testing"

func TestPath(t *testing.T) {
	for _, c := range []struct {
		addr, path string
		ok         bool
	}{
		{"npipe:////./pipe/rex-S-1-5-21-1", `\\.\pipe\rex-S-1-5-21-1`, true},
		{`\\.\pipe\rex-S-1`, `\\.\pipe\rex-S-1`, true},
		{"npipe:////./pipe/", "", false},
		{"unix:///run/user/1000/rex/server.sock", "", false},
		{"/run/rex.sock", "", false},
	} {
		p, ok := PipePath(c.addr)
		if ok != c.ok || (ok && p != c.path) {
			t.Errorf("%q: %q %v", c.addr, p, ok)
		}
	}
}
