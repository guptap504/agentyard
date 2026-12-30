package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

// A home linked to the user's Rex, and to a smolvm that Homebrew has removed
// since, gets agentyard's own; and what the machine can have is all there
// meanwhile.
func TestOwnTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the versions of rex are shell scripts")
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	home, theirs := t.TempDir(), t.TempDir()
	script := func(dir, name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rex := "echo 'rex " + setup.RexVersion + "'\necho 'commit: d'\n"
	own := script(filepath.Join(setup.Dir(home), "rex-"+setup.RexVersion), "rex", rex)
	smolvm := script(filepath.Join(setup.Dir(home), "smolvm-9.9.9"), "smolvm", "")
	for name, target := range map[string]string{"rex": script(theirs, "rex", rex), "smolvm": filepath.Join(theirs, "gone", "smolvm")} {
		if err := setup.Link(home, name, target); err != nil {
			t.Fatal(err)
		}
	}
	bin := setup.BinDir(home)
	b, _ := json.Marshal(setup.Manifest{Sandbox: setup.SandboxSmolvm, Smolvm: &setup.Tool{Path: filepath.Join(bin, "smolvm")}, Rex: &setup.Tool{Path: filepath.Join(bin, "rex")}})
	if err := os.WriteFile(filepath.Join(setup.Dir(home), "manifest.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{o: Options{Dir: home, UserHome: t.TempDir()}, log: slog.New(slog.DiscardHandler), ctx: t.Context()}
	offline := true
	d.vmTool = func(context.Context, *progress.Reporter) (string, error) {
		if offline {
			return "", errors.New("offline")
		}
		return "9.9.9", setup.Link(home, "smolvm", smolvm)
	}
	d.versions = d.newVersions(nil, nil)

	if got := setup.Astray(home); !slices.Equal(got, []string{setup.Smolvm, setup.Rex}) {
		t.Fatalf("astray: %v", got)
	}
	state := func(name string) string {
		for _, s := range d.available() {
			if s.Harness == name {
				return s.State
			}
		}
		return "not in the list"
	}
	if s, c := state(setup.Smolvm), state("codex"); s != versions.Absent || c != versions.Absent {
		t.Errorf("with a smolvm that's gone: smolvm %s, codex %s", s, c)
	}
	if d.ownTools(t.Context()) {
		t.Error("smolvm couldn't be had")
	}
	linked := func(name string) string { p, _ := os.Readlink(filepath.Join(bin, name)); return p }
	if linked("rex") != own {
		t.Errorf("rex: %s", linked("rex"))
	}
	offline = false
	if !d.ownTools(t.Context()) || linked("smolvm") != smolvm || len(setup.Astray(home)) != 0 {
		t.Errorf("smolvm: %s, astray %v", linked("smolvm"), setup.Astray(home))
	}
	if s := state(setup.Smolvm); s != versions.Idle {
		t.Errorf("smolvm: %s", s)
	}
	if got := setup.Astray(t.TempDir()); len(got) != 0 {
		t.Errorf("a home that isn't set up: %v", got)
	}
}
