package proc

import (
	"context"
	"testing"
)

func TestCreationFlags(t *testing.T) {
	for _, c := range []struct {
		name       string
		hasConsole bool
		in, want   uint32
	}{
		{"no console: hidden", false, 0, createNoWindow},
		{"no console, other flags kept", false, 0x200, 0x200 | createNoWindow},
		{"a console: shared", true, 0, 0},
		{"a console, flags as they were", true, 0x200, 0x200},
		{"its own new console stays", false, createNewConsole, createNewConsole},
		{"detached stays detached", false, detachedProcess, detachedProcess},
		{"already hidden", false, createNoWindow, createNoWindow},
	} {
		if got := creationFlags(c.hasConsole, c.in); got != c.want {
			t.Errorf("%s: creationFlags(%v, %#x) = %#x, want %#x", c.name, c.hasConsole, c.in, got, c.want)
		}
	}
}

func TestCommandIsExecCommand(t *testing.T) {
	c := CommandContext(context.Background(), "git", "version")
	if len(c.Args) != 2 || c.Args[0] != "git" || c.Args[1] != "version" {
		t.Fatalf("args %q", c.Args)
	}
	if c := Command("git", "status"); len(c.Args) != 2 {
		t.Fatalf("args %q", c.Args)
	}
}
