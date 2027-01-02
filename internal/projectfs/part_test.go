package projectfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPart(t *testing.T) {
	dir, outside := project(t)
	f := open(t, dir)
	all := "ab\x00\xffcdef"
	if err := os.WriteFile(filepath.Join(dir, "b.bin"), []byte(all), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		off  int64
		most int
		want string
	}{{0, 0, all}, {2, 2, "\x00\xff"}, {6, 99, "ef"}, {8, 5, ""}, {99, 0, ""}} {
		if p, err := f.Part("b.bin", c.off, c.most); err != nil || string(p.Data) != c.want || p.Size != 8 || !p.Exists {
			t.Errorf("from %d, %d: %+v %v", c.off, c.most, p, err)
		}
	}
	if _, err := f.Part("b.bin", -1, 0); err == nil {
		t.Error("a part before its start")
	}
	if p, err := f.Part("", 0, 0); err != nil || !p.Dir {
		t.Errorf("the folder: %+v %v", p, err)
	}
	if p, err := f.Part("not/there", 0, 0); err != nil || p.Exists {
		t.Errorf("not there: %+v %v", p, err)
	}
	secret := filepath.Join(outside, "one")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlink(t, secret, filepath.Join(dir, "out"))
	for _, p := range []string{"out", "../x", secret} {
		if got, err := f.Part(p, 0, 0); err == nil {
			t.Errorf("%s: %+v", p, got)
		}
	}
}
