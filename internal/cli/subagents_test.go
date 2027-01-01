package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// A subagent is made, changed and removed by the app's backend, the tools and
// the command line, and its conversation goes only when that's asked for.
func TestSubagentsBackend(t *testing.T) {
	f := newFixture(t)
	f.env.Dial = func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	ctx := context.Background()
	b := newUIBackend(f.env)
	if err := b.SaveSubagent("frontend/review", config.SubagentFields{Description: "Reviews.", Model: "haiku"}, true); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"frontend/review", "frontend/../x", "frontend/", "nobody/review", "frontend/a/b"} {
		if err := b.SaveSubagent(bad, config.SubagentFields{}, true); err == nil {
			t.Errorf("%q was added", bad)
		}
	}
	o := newOrchAdmin(f.env).(orchAdmin)
	raw, err := o.Settings(ctx, "frontend/review")
	if err != nil || !strings.Contains(string(raw), `"model":"haiku"`) {
		t.Errorf("settings: %s %v", raw, err)
	}
	set := func(s string) error {
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(s), &m)
		return o.SetSettings(ctx, "frontend/review", m)
	}
	if err := set(`{"model":"","instructions":"Be kind."}`); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{`{"name":"x"}`, `{"egress":["x.com"]}`, `{"isolation":"none"}`, `{"model":3}`} {
		if err := set(bad); err == nil {
			t.Errorf("%s is taken", bad)
		}
	}
	if got, err := b.Subagent("frontend/review"); err != nil || got != (config.SubagentFields{Name: "review", Description: "Reviews.", Instructions: "Be kind."}) {
		t.Errorf("it's %+v, %v", got, err)
	}
	if addr, err := o.AddSubagent(ctx, wire.AddSubagentParams{Agent: "frontend", Name: "tests", Description: "Tests.", Session: "fresh"}); err != nil || addr != "frontend/tests" {
		t.Errorf("%s %v", addr, err)
	}
	if got, _ := b.Subagent("frontend/tests"); got.Session != "fresh" {
		t.Errorf("its session is %q", got.Session)
	}
	if _, err := o.AddSubagent(ctx, wire.AddSubagentParams{Agent: "frontend", Name: "odd", Description: "Odd.", Session: "sometimes"}); err == nil {
		t.Error("a session of no kind is taken")
	}
	for _, c := range []struct {
		set  string
		want int
	}{{`{"instances":3}`, 3}, {`{"instances":""}`, 0}, {`{"instances":"4"}`, 4}, {`{"instances":null}`, 0}, {`{"instances":1}`, 0}} {
		if err := set(c.set); err != nil {
			t.Error(err)
		}
		if got, _ := b.Subagent("frontend/review"); got.Instances != c.want || got.Instructions != "Be kind." {
			t.Errorf("%s: %+v", c.set, got)
		}
	}
	for _, bad := range []string{`{"instances":99}`, `{"instances":"many"}`, `{"instances":1.5}`} {
		if err := set(bad); err == nil {
			t.Errorf("%s is taken", bad)
		}
	}
	snap := b.Snapshot(ctx)
	var parents []string
	for _, c := range snap.Cards {
		if c.Parent != "" {
			parents = append(parents, c.Address+" of "+c.Parent)
		}
	}
	if len(parents) != 2 || parents[0] != "frontend/review of frontend" {
		t.Errorf("cards: %q", parents)
	}
	for a, ps := range snap.Peers {
		if strings.Contains(a+strings.Join(ps, ""), "/") {
			t.Errorf("a link of a subagent's: %s %v", a, ps)
		}
	}

	// Its state is in its main agent's, which a sandbox writes: a link there
	// leads to nothing of ours.
	dir := filepath.Join(f.env.dir(), "state", "frontend", "subs")
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "review", "claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "review", "out")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "tests")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	env := f.env
	env.Stdout = &out
	if err := runRemove(ctx, []string{"frontend/review"}, env); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "review", "claude")); err != nil || !strings.Contains(out.String(), "--purge") {
		t.Errorf("without --purge: %v, %s", err, &out)
	}
	for _, sub := range []string{"frontend/review", "frontend/tests"} {
		if err := runRemove(ctx, []string{sub, "--purge"}, env); err != nil {
			t.Error(err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Error("a link in the state took what's outside it")
	}
	if err := runRemove(ctx, []string{"frontend/review"}, env); err == nil {
		t.Error("removed twice")
	}
}

// Another machine's are in its mesh.yaml: it's asked, and they're listed as it
// tells of them.
func TestSubagentsElsewhere(t *testing.T) {
	there := t.TempDir()
	thereHome, web := filepath.Join(there, ".agentyard"), filepath.Join(there, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(thereHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.MeshFile(thereHome), []byte("version: 1\nprojects:\n  web: { path: "+filepath.ToSlash(web)+" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newManager(testEnv(t, thereHome, there, nil))
	here := t.TempDir()
	home := filepath.Join(here, ".agentyard")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.MeshFile(home), []byte("version: 1\nhosts: { orb: ssh://me@orb }\nprojects:\n  web: { host: orb }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := newUIBackend(testEnv(t, home, here, direct(managedDaemon{host: "orb", m: m})))
	if err := b.SaveSubagent("web/review@orb", config.SubagentFields{Description: "Reviews."}, true); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Subagent("web/review@orb"); err != nil || got.Description != "Reviews." {
		t.Errorf("%+v %v", got, err)
	}
	mesh, err := config.LoadMesh(b.meshFile(), here)
	if err != nil {
		t.Fatal(err)
	}
	if err := mesh.CheckAgent("web/review@orb"); err != nil {
		t.Error(err)
	}
	specs := localSpecs(mesh)
	if p := mesh.Projects[0]; p != nil {
		if s, err := spec.Resolve(mesh, "web@orb"); err == nil {
			specs = append(specs, s)
		}
	}
	cards := registry.Build(specs, map[string]registry.Live{"web/review@orb": {State: state.Idle}, "gone/x@orb": {State: state.Idle}}, here)
	if len(cards) != 2 || cards[1].Address != "web/review@orb" || cards[1].Parent != "web@orb" || cards[1].State != state.Idle {
		t.Errorf("cards: %+v", cards)
	}
	if err := b.Remove(context.Background(), "web/review@orb", true); err != nil {
		t.Fatal(err)
	}
	if mesh, err = config.LoadMesh(b.meshFile(), here); err != nil || len(mesh.Projects) != 1 {
		t.Errorf("its main agent went too: %v", err)
	}
	if _, err := b.Subagent("web/review@orb"); err == nil {
		t.Error("it's there still")
	}
}
