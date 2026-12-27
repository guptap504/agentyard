package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

// A Rex that agentyard's server can't be started with gives way to the last
// one that worked here: for good if it never worked, else until the daemon
// next starts. A full disk is no version's fault.
func TestOtherRex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the versions of rex are shell scripts")
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	defer func() { harness.Use(setup.Rex, ""); harness.Avoid(setup.Rex, "") }()
	ctx := context.Background()
	rel := func(v string) map[string]any {
		return map[string]any{"version": v, "commit": strings.Repeat("d", 40), "sums": map[string]string{runtime.GOOS + "/" + runtime.GOARCH: strings.Repeat("a", 64)}}
	}
	for _, worked := range []bool{false, true} {
		home := t.TempDir()
		for _, v := range []string{"9.8.6", "9.8.7"} {
			dir := filepath.Join(setup.Dir(home), "rex-"+v)
			os.MkdirAll(dir, 0o755)
			os.WriteFile(filepath.Join(dir, "rex"), []byte("#!/bin/sh\necho 'rex "+v+"'\necho 'commit: d'\n"), 0o755)
		}
		ran := []string{"9.8.6"}
		if worked {
			ran = []string{"9.8.6", "9.8.7"}
		}
		b, _ := json.Marshal(map[string]any{setup.Rex: map[string]any{"in_use": rel("9.8.7"), "before": rel("9.8.6"), "worked": ran}})
		os.WriteFile(filepath.Join(home, versions.File), b, 0o600)
		d := &Daemon{o: Options{Dir: home, UserHome: t.TempDir()}, log: slog.New(slog.DiscardHandler), ctx: ctx}
		d.versions = versions.New(versions.Config{Home: home, Log: d.log, Agents: func() map[string][]string { return nil }})
		if v, err := d.useRex(ctx, setup.RexInUse()); err != nil || v != "9.8.7" {
			t.Fatalf("the one in use: %q %v", v, err)
		}
		if d.otherRex(ctx, syscall.ENOSPC) {
			t.Error("a full disk changed the version")
		}
		if !d.otherRex(ctx, errors.New("cannot listen")) || setup.LinkedRex(ctx, d.rexSetup()) != "9.8.6" {
			t.Fatalf("worked %v: linked %q", worked, setup.LinkedRex(ctx, d.rexSetup()))
		}
		if harness.Avoided(setup.Rex, "9.8.7") == worked || (setup.RexInUse() == "9.8.7") != worked {
			t.Errorf("worked %v: in use from now on %s", worked, setup.RexInUse())
		}
		if !worked && d.otherRex(ctx, errors.New("cannot listen")) {
			t.Error("the last that worked gave way too")
		}
	}
}
