package spec

import "testing"

func TestSplitVolume(t *testing.T) {
	for _, c := range []struct {
		v, host, guest string
		ro, ok         bool
	}{
		{"/code/x:/workspace", "/code/x", "/workspace", false, true},
		{"/code/x:/peers/y:ro", "/code/x", "/peers/y", true, true},
		{`C:\code\x:/workspace`, `C:\code\x`, "/workspace", false, true},
		{`c:/code/x:/peers/y:ro`, `c:/code/x`, "/peers/y", true, true},
		{`C:\h\state\a:/state:uid=1000,gid=1000`, `C:\h\state\a`, "/state", false, true},
		{`C:\h\guest:/opt/agentyard:ro:uid=1000,gid=1000`, `C:\h\guest`, "/opt/agentyard", true, true},
		{"/var/lib/docker", "", "", false, false},
	} {
		host, guest, ro, ok := SplitVolume(c.v)
		if host != c.host || guest != c.guest || ro != c.ro || ok != c.ok {
			t.Errorf("%q: %q %q %v %v", c.v, host, guest, ro, ok)
		}
	}
}
