package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/smolmesh/smolmesh/internal/rexattach"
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

	// Access, tools and MCP: saved, read back, and kept by a save that
	// doesn't touch them (the dashboard's form loads, edits, saves).
	got.Reads, got.Ports, got.Permissions, got.Allow = []string{"backend"}, []string{"8080"}, "allow", []string{"Bash(go test:*)"}
	got.MCP = []tui.MCPServer{{Name: "docs", URL: "https://mcp.example.com/sse"}}
	if err := b.SaveSettings("ops", got); err != nil {
		t.Fatal(err)
	}
	meshPath := filepath.Join(f.home, ".smolmesh/mesh.yaml")
	before, _ := os.ReadFile(meshPath)
	again, err := b.Settings("ops")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again.Reads, []string{"backend"}) || again.Permissions != "allow" || len(again.MCP) != 1 || again.MCP[0].URL != "https://mcp.example.com/sse" {
		t.Errorf("access settings %+v", again)
	}
	if err := b.SaveSettings("ops", again); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(meshPath); string(after) != string(before) {
		t.Errorf("a save of what was loaded changed mesh.yaml:\n%s\nto\n%s", before, after)
	}
	if err := b.SaveSettings("ops", tui.Settings{Permissions: "allow"}); err == nil || !strings.Contains(err.Error(), "at least one rule") {
		t.Errorf("allow with no rules: %v", err)
	}
	got = again
	got.Reads, got.Ports, got.Permissions, got.Allow, got.MCP = nil, nil, "", nil, nil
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

// The dashboard reads windows and a preview from the agent's Rex server,
// and attach reports where the user left.
func TestUIBackendLookAndAttach(t *testing.T) {
	f := newFixture(t)
	f.env.RexServer = "unix:///tmp/smtest-rx.sock"
	var asked rexattach.LookOptions
	f.env.Look = func(_ context.Context, o rexattach.LookOptions) (rexattach.Peek, error) {
		asked = o
		return rexattach.Peek{Windows: []rexattach.Window{{ID: "w1", Label: "agent", Active: true}, {ID: "w2", Label: "shell"}}, Window: "w2", Lines: []string{"$ ls"}}, nil
	}
	b := newUIBackend(f.env)
	ctx := context.Background()
	if _, err := b.Look(ctx, "backend", "w2", 10); err == nil || !strings.Contains(err.Error(), "isn't in the mesh") {
		t.Errorf("look before any snapshot: %v", err)
	}
	b.Snapshot(ctx)
	l, err := b.Look(ctx, "backend", "w2", 10)
	if err != nil {
		t.Fatal(err)
	}
	if asked.Addr != "unix:///tmp/smtest-rx.sock" || asked.Session != "backend" || asked.Window != "w2" || asked.Lines != 10 {
		t.Errorf("asked %+v", asked)
	}
	if len(l.Windows) != 2 || l.Windows[1].Label != "shell" || l.Window != "w2" || l.Lines[0] != "$ ls" {
		t.Errorf("look %+v", l)
	}
	if _, err := b.Look(ctx, "trainer@devbox", "", 10); err == nil || !strings.Contains(err.Error(), "runs on devbox") {
		t.Errorf("remote look: %v", err)
	}

	cmd, landed := b.AttachCommand(tui.AttachRequest{Spot: tui.Spot{Agent: "backend", Window: "w2"}})
	args := strings.Join(cmd.Args[1:], " ")
	if !strings.HasPrefix(args, "-S unix:///tmp/smtest-rx.sock attach --window w2 --report ") || !strings.HasSuffix(args, " backend") {
		t.Errorf("attach args %q", args)
	}
	report := cmd.Args[len(cmd.Args)-2]
	if got := landed(); got != (tui.Spot{}) {
		t.Errorf("no report yet: %+v", got)
	}
	os.WriteFile(report, []byte(`{"agent":"frontend","window":"f1"}`), 0o600)
	if got := landed(); got != (tui.Spot{Agent: "frontend", Window: "f1"}) {
		t.Errorf("landed %+v", got)
	}
	if _, err := os.Stat(report); err == nil {
		t.Error("the report wasn't removed")
	}
	cmd, _ = b.AttachCommand(tui.AttachRequest{Spot: tui.Spot{Agent: "backend"}, Shell: true})
	if !slices.Contains(cmd.Args, "--shell") {
		t.Errorf("shell args %v", cmd.Args)
	}
}
