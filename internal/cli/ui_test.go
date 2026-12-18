package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smolmesh/smolmesh/internal/tui"
)

func TestUIBackendNoDaemon(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	ctx := context.Background()
	s := b.Snapshot(ctx)
	if s.Err != nil {
		t.Fatal(s.Err)
	}
	if s.Daemon != nil {
		t.Error("no daemon runs")
	}
	var names []string
	for _, c := range s.Cards {
		names = append(names, c.Address)
	}
	if !slices.Contains(names, "backend") || !slices.Contains(names, "frontend") {
		t.Errorf("cards %v", names)
	}
	if lines, err := b.Log(ctx, 0, 10); err != nil || len(lines) != 0 {
		t.Errorf("no audit log yet: %v %v", lines, err)
	}
	if _, err := b.Pause(ctx, ""); err == nil || !strings.Contains(err.Error(), "isn't running") {
		t.Errorf("pause without a daemon: %v", err)
	}

	// Add ops (an empty folder: nothing to detect), peered with backend.
	if err := os.MkdirAll(filepath.Join(f.home, "code/ops"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := b.PlanAdd(ctx, tui.AddRequest{Path: "~/code/ops", Peers: []string{"backend"}, Detect: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "ops" || !strings.Contains(p.YAML, "ops:") || !strings.Contains(p.YAML, "~/code/ops") {
		t.Errorf("plan %+v", p)
	}
	if err := b.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := b.PlanAdd(ctx, tui.AddRequest{Path: "~/code/ops"}); err != nil {
		t.Fatal(err)
	} else if again, _ := b.PlanAdd(ctx, tui.AddRequest{Path: "~/code/ops"}); again.Already != "ops" {
		t.Errorf("re-adding: %+v", again)
	}
	s = b.Snapshot(ctx)
	if !slices.Contains(s.Peers["ops"], "backend") || !slices.Contains(s.Peers["backend"], "ops") {
		t.Errorf("peers %v", s.Peers)
	}

	// Settings round trip.
	set, err := b.Settings("ops")
	if err != nil {
		t.Fatal(err)
	}
	set.Model, set.Inbound, set.CPUs, set.Approval, set.Egress = "opus", "ask", "4", "true", []string{"github.com"}
	if err := b.SaveSettings("ops", set); err != nil {
		t.Fatal(err)
	}
	got, err := b.Settings("ops")
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "opus" || got.Inbound != "ask" || got.CPUs != "4" || got.Approval != "true" || !slices.Equal(got.Egress, []string{"github.com"}) {
		t.Errorf("settings %+v", got)
	}
	if err := b.SaveSettings("ops", tui.Settings{CPUs: "lots"}); err == nil {
		t.Error("CPUs lots")
	}
	got.Model, got.Approval, got.CPUs, got.Egress, got.Inbound = "", "", "", nil, ""
	if err := b.SaveSettings("ops", got); err != nil {
		t.Fatal(err)
	}
	mesh, _ := os.ReadFile(filepath.Join(f.home, ".smolmesh/mesh.yaml"))
	if !strings.Contains(string(mesh), "  ops: { path: ~/code/ops }\n") {
		t.Errorf("clearing every setting should leave ops as it was added:\n%s", mesh)
	}

	// One-way unpeer, then remove.
	if err := b.Unpeer("backend", "ops", true); err != nil {
		t.Fatal(err)
	}
	s = b.Snapshot(ctx)
	if slices.Contains(s.Peers["backend"], "ops") || !slices.Contains(s.Peers["ops"], "backend") {
		t.Errorf("peers after one-way unpeer %v", s.Peers)
	}
	if err := b.Remove(ctx, "ops"); err != nil {
		t.Fatal(err)
	}
	for _, c := range b.Snapshot(ctx).Cards {
		if c.Address == "ops" {
			t.Error("ops still listed")
		}
	}
}

func TestUINeedsATerminal(t *testing.T) {
	f := newFixture(t)
	if code := f.run("ui"); code == 0 || !strings.Contains(f.err.String(), "ui needs a terminal") {
		t.Errorf("code %d, %s", code, f.err.String())
	}
}
