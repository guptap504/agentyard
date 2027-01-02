package connectors

import (
	"strings"
	"testing"
)

func TestMove(t *testing.T) {
	src := func(host, more string) string {
		return `connector { name = "notes", title = "Notes", hosts = { "` + host + `" }, sign_in = key {} }
tool { name = "read", about = "Read` + more + `", run = function() return "x" end }`
	}
	here, there := Open(t.TempDir()), Open(t.TempDir())
	_, id, err := here.Add(src("notes.test", ""), "Mine")
	if err != nil {
		t.Fatal(err)
	}
	// Not signed in yet: that moves too.
	m, err := here.Pack(id)
	if err != nil || len(m.SignIn) != 0 {
		t.Fatalf("%+v %v", m, err)
	}
	if err := here.SetKey(id, "k-123456", ""); err != nil {
		t.Fatal(err)
	}
	if err := here.Gave(id, m.SignIn); err == nil || !strings.Contains(err.Error(), "renewed") {
		t.Errorf("it signed in meanwhile: %v", err)
	}
	if m, err = here.Pack(id); err != nil {
		t.Fatal(err)
	}

	signed := func(s *Set) (n int, in bool) {
		l, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range l {
			in = in || x.Signed
		}
		return len(l), in
	}
	// One with other hosts there doesn't get the key.
	if _, _, err := there.Add(src("else.test", ""), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := there.Unpack(m); err == nil || !strings.Contains(err.Error(), "another version") {
		t.Errorf("other hosts: %v", err)
	}
	if n, _ := signed(there); n != 0 {
		t.Errorf("%d left of a move that failed", n)
	}
	// One with the same stays, as it is there.
	if _, _, err := there.Add(src("notes.test", " them"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := there.Unpack(m); err != nil {
		t.Fatal(err)
	}
	if n, in := signed(there); n != 1 || !in {
		t.Errorf("there are %d, signed in %v", n, in)
	}
	if x, _ := there.Script("notes"); x == nil || !strings.Contains(x.Source, "Read them") {
		t.Errorf("its script became %+v", x)
	}
	if err := here.Gave(id, m.SignIn); err != nil {
		t.Fatal(err)
	}
	if n, _ := signed(here); n != 0 || len(here.kept(id)) != 0 {
		t.Error("it's still here")
	}
	m.SignIn = []byte(`[]`)
	m.Called = "Other"
	if _, err := there.Unpack(m); err == nil {
		t.Error("a sign-in that can't be read")
	}
}
