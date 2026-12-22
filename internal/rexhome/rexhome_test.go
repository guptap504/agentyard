package rexhome

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestAddrPerOS(t *testing.T) {
	home := filepath.Join(string(filepath.Separator)+"home", "me", ".agentyard")
	unix := addrFor("linux", home)
	if want := "unix://" + filepath.ToSlash(filepath.Join(home, "rex", "_server.sock")); unix != want {
		t.Errorf("linux: %s, want %s", unix, want)
	}
	if mac := addrFor("darwin", home); mac != unix {
		t.Errorf("darwin: %s, want %s", mac, unix)
	}
	win := addrFor("windows", home)
	if !regexp.MustCompile(`^npipe:////\./pipe/agentyard-rex-[0-9a-f]{16}$`).MatchString(win) {
		t.Errorf("windows: %s", win)
	}
	// One pipe per home; Windows paths ignore case.
	if other := addrFor("windows", home+"2"); other == win {
		t.Errorf("two homes share pipe %s", win)
	}
	if runtime.GOOS == "windows" {
		if up := addrFor("windows", strings.ToUpper(home)); up != win {
			t.Errorf("case: %s vs %s", up, win)
		}
	}
	if got := Addr(home); got != addrFor(runtime.GOOS, home) {
		t.Errorf("Addr = %s", got)
	}
}

func TestServerOverride(t *testing.T) {
	home := t.TempDir()
	if s := Server(home, ""); s != Addr(home) || !Own(home, s) {
		t.Errorf("no override: %s", s)
	}
	if s := Server(home, "unix:///tmp/other.sock"); s != "unix:///tmp/other.sock" || Own(home, s) {
		t.Errorf("override: %s", s)
	}
}

// The socket's name can't be a rex: vm agent's (rex/<project>.sock).
func TestSocketNotAProject(t *testing.T) {
	name := strings.TrimSuffix(filepath.Base(Socket("/h")), ".sock")
	if regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`).MatchString(name) {
		t.Errorf("%s is a valid project name", name)
	}
}

func TestCheckLongHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a named pipe has no path limit")
	}
	if err := Check("/home/me/.agentyard"); err != nil {
		t.Error(err)
	}
	long := "/" + strings.Repeat("x", 100)
	if err := Check(long); err == nil || !strings.Contains(err.Error(), EnvServer) {
		t.Errorf("long home: %v", err)
	}
}

func TestWriteConfig(t *testing.T) {
	home := t.TempDir()
	if err := WriteConfig(home); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(ConfigFile(home))
	if err != nil || string(b) != Config {
		t.Fatalf("init.lua = %q, %v", b, err)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(Dir(home))
		if fi.Mode().Perm() != 0o700 {
			t.Errorf("rex dir mode %v", fi.Mode().Perm())
		}
		fi, _ = os.Stat(ConfigFile(home))
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("init.lua mode %v", fi.Mode().Perm())
		}
	}
	// An edit is put back.
	os.WriteFile(ConfigFile(home), []byte("require('mine')\n"), 0o600)
	if err := WriteConfig(home); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ConfigFile(home)); string(b) != Config {
		t.Errorf("not rewritten: %q", b)
	}
}

// Rex keeps a server's sessions under state/servers/<sha256 of its
// address> (checked against Rex 1.0.1).
func TestStateKey(t *testing.T) {
	if k := StateKey("unix:///tmp/ay/rex/_server.sock"); k != "def01b53a300971ecd9469d3982b24936c0e7b60da653188128f3ce0f9846e5c" {
		t.Errorf("key %s", k)
	}
}
