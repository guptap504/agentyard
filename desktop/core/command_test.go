//go:build !windows

package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func at(t *testing.T) command {
	home := t.TempDir()
	m := command{exe: filepath.Join(home, "Applications", "agentyard.app", "Contents", "MacOS", "agentyard"), home: home, os: "darwin"}
	if err := os.MkdirAll(filepath.Dir(m.exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.exe, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCommandLink(t *testing.T) {
	m := at(t)
	link := filepath.Join(m.dir(), "agentyard")
	for range 2 {
		if err := m.link(); err != nil {
			t.Fatal(err)
		}
		if to, _ := os.Readlink(link); to != m.exe {
			t.Fatalf("links to %q", to)
		}
	}
	// The app moved: the link follows it.
	os.Remove(link)
	os.Symlink(filepath.Join(m.home, "gone", "agentyard"), link)
	if err := m.link(); err != nil {
		t.Fatal(err)
	}
	if to, _ := os.Readlink(link); to != m.exe {
		t.Errorf("still links to %q", to)
	}
	// The user's own stays, and so does a link to something else.
	os.Remove(link)
	os.WriteFile(link, []byte("mine"), 0o755)
	if err := m.link(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(link); string(b) != "mine" {
		t.Errorf("the user's own is now %q", b)
	}
	os.Remove(link)
	os.Symlink("/nowhere/other", link)
	if m.link() == nil {
		t.Error("nothing said of a dead link to something else")
	}
	if to, _ := os.Readlink(link); to != "/nowhere/other" {
		t.Errorf("it's now %q", to)
	}
}

func TestCommandInstalled(t *testing.T) {
	for _, c := range []struct {
		m    command
		want bool
	}{
		{command{"/Applications/agentyard.app/Contents/MacOS/agentyard", "/Users/me", "darwin"}, true},
		{command{"/Users/me/Applications/agentyard.app/Contents/MacOS/agentyard", "/Users/me", "darwin"}, true},
		{command{"/Volumes/agentyard/agentyard.app/Contents/MacOS/agentyard", "/Users/me", "darwin"}, false},
		{command{"/private/var/folders/x/AppTranslocation/y/d/agentyard.app/Contents/MacOS/agentyard", "/Users/me", "darwin"}, false},
		{command{"/Users/me/src/bin/agentyard", "/Users/me", "darwin"}, false},
		{command{"/home/me/.local/share/agentyard/app/agentyard", "/home/me", "linux"}, true},
		{command{"/home/me/src/bin/agentyard", "/home/me", "linux"}, false},
		{command{"", "/home/me", "linux"}, false},
	} {
		if got := c.m.installed(); got != c.want {
			t.Errorf("%s: %v", c.m.exe, got)
		}
	}
}

// Each shell finds the command in a new terminal once its file has the line.
func TestCommandPath(t *testing.T) {
	for _, c := range []struct{ shell, os, had, file string }{
		{"zsh", "darwin", "", ".zshrc"},
		{"zsh", "darwin", "alias x=y", ".zshrc"}, // no newline at its end
		{"bash", "linux", "", ".bashrc"},
		{"bash", "darwin", "", ".bash_profile"},
		{"bash", "darwin", "A=1\n", ".profile"},
		{"fish", "darwin", "", ".config/fish/conf.d/agentyard.fish"},
		{"sh", "linux", "A=1\n", ".profile"},
	} {
		t.Run(c.shell+" "+c.os+" "+c.file, func(t *testing.T) {
			m := at(t)
			m.os = c.os
			if err := m.link(); err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(m.home, c.file)
			if c.had != "" {
				os.WriteFile(want, []byte(c.had), 0o644)
			}
			got, err := m.addPath(c.shell, map[string]string{"PATH": "/usr/bin:/bin"})
			if err != nil || got != want {
				t.Fatalf("%q, %v", got, err)
			}
			b, _ := os.ReadFile(want)
			if !strings.HasPrefix(string(b), c.had) {
				t.Errorf("what it had is gone: %q", b)
			}
			if _, err := m.addPath(c.shell, map[string]string{"PATH": "/usr/bin:/bin"}); err == nil {
				t.Error("added a second time")
			}
			sh, err := exec.LookPath(c.shell)
			if err != nil {
				t.Skip("no " + c.shell)
			}
			args := []string{"-l", "-i", "-c", "agentyard"}
			if c.shell == "bash" && c.os == "linux" { // its terminals aren't login shells
				args = args[1:]
			}
			cmd := exec.Command(sh, args...)
			cmd.Env = []string{"HOME=" + m.home, "PATH=/usr/bin:/bin", "TERM=dumb"}
			if out, _ := cmd.CombinedOutput(); !strings.Contains(string(out), "hi\n") {
				t.Errorf("a new terminal says %q", out)
			}
			if got, err := m.addPath(c.shell, map[string]string{"PATH": "/bin:" + m.dir()}); got != "" || err != nil {
				t.Errorf("on the PATH already: %q, %v", got, err)
			}
		})
	}
}
