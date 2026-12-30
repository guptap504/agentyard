package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/ui"
)

// An orchestrator reads and changes a project's settings by snake_case
// keys, the way the settings sheet saves them; logins stay the user's.
func TestOrchAdminSettings(t *testing.T) {
	f := newFixture(t)
	o := newOrchAdmin(f.env).(orchAdmin)
	ctx := context.Background()
	raw, err := o.Settings(ctx, "frontend")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal(raw, &got)
	for _, k := range []string{"model", "lifecycle", "egress", "isolation", "approval_required", "read_only"} {
		if _, ok := got[k]; !ok {
			t.Errorf("settings lack %s: %s", k, raw)
		}
	}
	for ch, want := range map[string]string{
		`{"modle":"opus"}`:           "modle isn't a setting",
		`{"auth":"login"}`:           "auth is the user's to change",
		`{"approval_required":"no"}`: "approval_required is true, false or null",
		`{"shell_start":"echo hi"}`:  "shell_start is the user's to change",
		`{"egress":"github.com"}`:    "wrong type",
	} {
		var m map[string]json.RawMessage
		json.Unmarshal([]byte(ch), &m)
		if err := o.SetSettings(ctx, "frontend", m); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", ch, err, want)
		}
	}
	if err := o.SetSettings(ctx, "frontend", map[string]json.RawMessage{"model": json.RawMessage(`"opus"`), "approval_required": json.RawMessage(`true`), "description": json.RawMessage(`"The CLI."`)}); err != nil {
		t.Fatal(err)
	}
	// Nor does any agent change an orchestrator's, its own least of all.
	if err := config.SetOrchestrator(config.MeshFile(f.env.dir()), f.home, "boss", config.OrchestratorEntry{New: true, Coordinates: []string{"frontend"}}); err != nil {
		t.Fatal(err)
	}
	if err := o.SetSettings(ctx, "boss", map[string]json.RawMessage{"model": json.RawMessage(`"opus"`)}); err == nil || !strings.Contains(err.Error(), "only the user changes its settings") {
		t.Errorf("an orchestrator's settings: %v", err)
	}
	// Nor makes a scratch agent one: no setting of that name.
	b := newUIBackend(f.env)
	if err := b.AddOrchestrator(ctx, ui.OrchestratorRequest{Scratch: true, Name: "notes", Isolation: "none"}); err == nil || !strings.Contains(err.Error(), "needs a sandbox") {
		t.Errorf("a scratch agent with no isolation: %v", err)
	}
	if err := b.AddOrchestrator(ctx, ui.OrchestratorRequest{Scratch: true, Name: "notes", Model: "opus"}); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"scratch", "coordinates"} {
		if err := o.SetSettings(ctx, "notes", map[string]json.RawMessage{k: json.RawMessage(`false`)}); err == nil || !strings.Contains(err.Error(), "isn't a setting") {
			t.Errorf("%s: %v", k, err)
		}
	}
	// The user does, in its settings.
	st, err := b.Settings("notes")
	if err != nil || !st.Scratch || st.Coordinates != nil {
		t.Fatalf("notes = %+v, %v", st, err)
	}
	for _, lead := range []bool{true, false} {
		was := st
		if st.Scratch, st.Coordinates = !lead, nil; lead {
			st.Coordinates = []string{"frontend"}
		}
		st.Was = &was
		if err := b.SaveSettings("notes", st); err != nil {
			t.Fatal(err)
		}
		if st, err = b.Settings("notes"); err != nil || st.Scratch == lead || (st.Coordinates != nil) != lead || st.Model != "opus" {
			t.Fatalf("notes as lead %v = %+v, %v", lead, st, err)
		}
	}
	e, err := config.ProjectEntry(config.MeshFile(f.env.dir()), f.home, "frontend")
	if err != nil {
		t.Fatal(err)
	}
	if e.Model != "opus" || e.ApprovalRequired == nil || !*e.ApprovalRequired || e.Description != "The CLI." {
		t.Errorf("saved entry = %+v", e)
	}
}
