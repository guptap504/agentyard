package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestID(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	got := make([]string, 16)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			id, err := ID(home)
			if err != nil {
				t.Error(err)
			}
			got[i] = id
		})
	}
	wg.Wait()
	for _, id := range got {
		if id != got[0] || !ValidID(id) {
			t.Fatalf("ids %q", got)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(home, ".id-*")); len(left) > 0 {
		t.Errorf("left %v", left)
	}
	// A disk that was full left it empty: a new one. Anything else is told.
	write(t, filepath.Join(home, "id"), "")
	if id, err := ID(home); err != nil || !ValidID(id) {
		t.Errorf("after an empty file: %q %v", id, err)
	}
	for _, bad := range []string{"../../etc", "ABCDEF", "abc", "abcdefg", "abc de"} {
		write(t, filepath.Join(home, "id"), bad)
		if id, err := ID(home); err == nil {
			t.Errorf("%q gave %q", bad, id)
		}
	}
}

// Only a folder that's ours by its own file is a space, and a link never is.
func TestReadSpaceRefuses(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	dir := filepath.Join(home, SpaceName("abc123"))
	if _, err := JoinSpace(dir, "me0001", "Ann's\x1b[31m Mac\nx", now); err != nil {
		t.Fatal(err)
	}
	s, err := ReadSpace(dir)
	if err != nil || !s.Uses("me0001") || strings.ContainsAny(s.Names()[0], "\x1b\n") {
		t.Fatalf("%+v %v", s, err)
	}
	if SpaceID(dir) != "abc123" {
		t.Error("it isn't a space")
	}
	mine := filepath.Join(home, ".agentyard")
	write(t, filepath.Join(mine, "space.json"), `{"id":"abc123"}`)
	other := filepath.Join(home, SpaceName("zzz999"))
	write(t, filepath.Join(other, "space.json"), `{"id":"abc123"}`)
	link := filepath.Join(home, SpaceName("lnk000"))
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	inner := filepath.Join(home, SpaceName("inn000"))
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "space.json"), filepath.Join(inner, "space.json")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{mine, other, link, inner, home, "/", ""} {
		if s, err := ReadSpace(d); err == nil {
			t.Errorf("%s is a space: %+v", d, s)
		}
		if _, err := JoinSpace(d, "me0001", "x", now); err == nil {
			t.Errorf("%s was joined", d)
		}
	}
	if SpaceID(mine) != "" || SpaceID(inner) != "" {
		t.Error("the owner's home, or one with a link for its file, is a space")
	}
	s.Leaving = true
	if err := WriteSpace(dir, s); err != nil {
		t.Fatal(err)
	}
	if _, err := JoinSpace(dir, "me0001", "x", now); !errors.Is(err, ErrLeaving) {
		t.Errorf("joined one that's being removed: %v", err)
	}
}

func TestSpaceUse(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	dir := filepath.Join(home, SpaceName("abc123"))
	if _, err := JoinSpace(dir, "me0001", "a", now); err != nil {
		t.Fatal(err)
	}
	if _, linked := LastUsed(dir, now); linked {
		t.Error("linked before any daemon")
	}
	if err := MarkUsed(dir, true); err != nil {
		t.Fatal(err)
	}
	if _, linked := LastUsed(dir, now); !linked {
		t.Error("not linked")
	}
	// A daemon that was killed while linked: not for ever.
	if _, linked := LastUsed(dir, now.Add(time.Hour)); linked {
		t.Error("still linked after an hour without a word")
	}
	mine := filepath.Join(home, ".agentyard")
	write(t, filepath.Join(mine, "mesh.yaml"), "version: 1\n")
	if err := MarkUsed(mine, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mine, "used")); err == nil {
		t.Error("the owner's home got a file")
	}
	if ds := SpaceDirs(home); len(ds) != 1 || ds[0] != dir {
		t.Errorf("spaces %v", ds)
	}
}

// A space's binary works on its space, whatever the account's shell exports
// for its owner's agentyard.
func TestEnterSpace(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, SpaceName("abc123"))
	bin := filepath.Join(dir, "bin", binName())
	write(t, bin, "x")
	owner := filepath.Join(home, ".agentyard")
	for k, v := range map[string]string{"AGENTYARD_HOME": owner, "AGENTYARD_REX_SERVER": "/their.sock", "SMOLVM_DATA_DIR": "/theirs", "TERMINFO_DIRS": ""} {
		t.Setenv(k, v)
	}
	t.Cleanup(func() { entered = "" })
	theirs := filepath.Join(owner, "bin", binName())
	write(t, theirs, "x")
	EnterSpace(theirs, home)
	if os.Getenv("AGENTYARD_HOME") != owner || os.Getenv("SMOLVM_DATA_DIR") != "/theirs" {
		t.Fatal("the owner's own binary was moved")
	}
	EnterSpace(bin, home)
	if got := os.Getenv("AGENTYARD_HOME"); got != dir {
		t.Errorf("home %q", got)
	}
	if os.Getenv("AGENTYARD_REX_SERVER") != "" || os.Getenv("SMOLVM_DATA_DIR") == "/theirs" {
		t.Error("the owner's Rex server or VMs are used")
	}
	if ToolsHome(dir, home) == home || ToolsHome(owner, home) != home {
		t.Error("tools' home")
	}
	// A program of it that outlives its removal doesn't take the folder for
	// the account's own, and starts nothing in it.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if SpaceID(dir) != "abc123" || ToolsHome(dir, home) == home {
		t.Error("with the folder gone it's no space")
	}
	if err := SpaceOpen(dir); !errors.Is(err, ErrNoSpace) {
		t.Errorf("open: %v", err)
	}
	// Somebody's own second home may have such a name.
	if err := SpaceOpen(filepath.Join(home, ".agentyard-second")); err != nil {
		t.Errorf("a home that's no space: %v", err)
	}
}

// The Unix sockets below a space fit, for a long name on a Mac.
func TestSpaceSocketPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no limit there")
	}
	dir := "/Users/" + strings.Repeat("n", 32) + "/" + SpaceName("abc123")
	if v := SpaceVMs(dir); v != "" && len(v)+len("/Library/Caches/smolvm/vms/0123456789abcdef/credentials.sock") > 103 {
		t.Errorf("%s is too long", v)
	}
	if v := SpaceVMs("/Users/ann/" + SpaceName("abc123")); v == "" {
		t.Error("a short home's VMs aren't in the space")
	}
}

func TestRemoteSpaceID(t *testing.T) {
	for home, want := range map[string]string{
		"": "", "~/.agentyard": "", "~/.agentyard-abc123": "abc123", "~/.agentyard-abc123/": "abc123",
		`C:\Users\Ann B\.agentyard-abc123`: "abc123", "/srv/.agentyard-test": "", "~/.agentyard-ABC123": "",
	} {
		if got := (Host{Home: home}).RemoteSpaceID(); got != want {
			t.Errorf("%q: %q, want %q", home, got, want)
		}
	}
}
