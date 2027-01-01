package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// A setting the app gets is one the tools have too, or is left out here on
// purpose: they fell behind once.
func TestToolsKnowEverySetting(t *testing.T) {
	left := []string{"Remote", "APIKey", "KeyHere", "Was"} // where it is, the user's key, and how a form saves
	var known []string
	for _, k := range settingKeys {
		known = append(known, k.field)
	}
	for f := range reflect.TypeFor[ui.Settings]().Fields() {
		if !slices.Contains(known, f.Name) && !slices.Contains(left, f.Name) {
			t.Errorf("the tools have no setting for ui.Settings.%s: add it to settingKeys", f.Name)
		}
	}
	for _, k := range known {
		if _, ok := reflect.TypeFor[ui.Settings]().FieldByName(k); !ok {
			t.Errorf("no setting %s", k)
		}
	}
	// So with what an agent is added with, and the isolation levels.
	args := wire.AddAgentArgs()
	for f := range reflect.TypeFor[wire.AddAgentParams]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if _, ok := args[name]; !ok && name != "coordinate" && name != "reason" {
			t.Errorf("no argument for %s", name)
		}
	}
	iso, _ := json.Marshal(args["isolation"])
	for _, i := range config.Isolations {
		if !strings.Contains(string(iso), i) {
			t.Errorf("isolation %s isn't named: %s", i, iso)
		}
	}
}

// A program outside agentyard has all an orchestrator has, and it's the
// user: nothing it adds or sets is refused as theirs.
func TestHostMCPAddsAndSets(t *testing.T) {
	f := newFixture(t)
	f.env.StartDaemon = nil
	b := newUIBackend(f.env)
	tools := map[string]hostTool{}
	for _, x := range hostTools(b) {
		if tools[x.tool.Name].tool != nil {
			t.Errorf("%s is there twice", x.tool.Name)
		}
		tools[x.tool.Name] = x
		if _, err := json.Marshal(x.tool.InputSchema); err != nil {
			t.Error(err)
		}
	}
	for _, m := range wire.AdminMethods {
		if tools[m].tool == nil {
			t.Errorf("an orchestrator has %s, agentyard mcp hasn't", m)
		}
	}
	call := func(name, args string) (string, error) {
		t.Helper()
		out, err := tools[name].run(context.Background(), json.RawMessage(args))
		j, _ := json.Marshal(out)
		return string(j), err
	}
	ok := func(name, args string, want ...string) string {
		t.Helper()
		out, err := call(name, args)
		if err != nil {
			t.Fatalf("%s %s: %v", name, args, err)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s %s = %s, want %q", name, args, out, w)
			}
		}
		return out
	}
	no := func(name, args, want string) {
		t.Helper()
		if out, err := call(name, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s %s = %s, %v, want %q", name, args, out, err, want)
		}
	}
	mesh := func() *config.Mesh {
		t.Helper()
		m, err := f.env.loadMesh()
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	dir := filepath.Join(f.home, "code", "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path, _ := json.Marshal(dir)
	ok("agentyard_add_agent", `{"name":"notes","description":"Questions","model":"opus"}`, "added a scratch agent, notes")
	ok("agentyard_add_agent", `{"kind":"orchestrator","name":"boss","coordinates":["backend","notes"]}`, "added an orchestrator, boss")
	no("agentyard_add_agent", `{"kind":"orchestrator"}`, "there's an orchestrator lead already")
	ok("agentyard_add_agent", `{"path":`+string(path)+`,"description":"The docs"}`, "added docs")
	no("agentyard_add_agent", `{}`, "give it a name")
	no("agentyard_add_agent", `{"name":"notes"}`, "already")
	no("agentyard_add_agent", `{"name":"x","isolation":"container"}`, "container")
	m := mesh()
	if n := m.WithoutFolder("notes"); n == nil || !n.Scratch || n.Overrides.Model.V != "opus" || m.Project("docs") == nil {
		t.Fatalf("notes = %+v", n)
	}
	if l := m.Orchestrator("boss"); l == nil || fmt.Sprint(l.Coordinates) != "[backend notes]" {
		t.Fatalf("boss = %+v", l)
	}
	ok("agentyard_status", `{}`, `"kind":"scratch"`, `"kind":"orchestrator"`, `"machines":[`)

	// Settings an orchestrator may not change, and what an agent is.
	ok("agentyard_set_settings", `{"agent":"backend","settings":{"check":"make test","shell_start":"echo hi","mounts":[{"path":`+string(path)+`,"at":"/docs"}]}}`)
	ok("agentyard_get_settings", `{"agent":"backend"}`, `"check":"make test"`, `"shell_start":"echo hi"`, `"at":"/docs"`, `"coordinates":null`, `"read_only":["auth","host","layers","scratch","warnings"]`)
	ok("agentyard_set_settings", `{"agent":"backend","settings":{"subagent_idle_timeout":"15m","max_running_subagents":"5"}}`)
	ok("agentyard_get_settings", `{"agent":"backend"}`, `"subagent_idle_timeout":"15m"`, `"max_running_subagents":"5"`, `"check":"make test"`)
	ok("agentyard_set_settings", `{"agent":"backend","settings":{"max_running_subagents":2,"cpus":3}}`)
	no("agentyard_set_settings", `{"agent":"backend","settings":{"max_running_subagents":"many"}}`, "isn't a whole number")
	if p := mesh().Project("backend").Overrides; p.MaxRunningSubagents.V != 2 || p.CPUs.V != 3 || p.SubagentIdleTimeout.V != 15*time.Minute {
		t.Errorf("backend's subagents: %+v %+v", p.SubagentIdleTimeout, p.MaxRunningSubagents)
	}
	ok("agentyard_set_settings", `{"agent":"boss","settings":{"coordinates":["frontend"],"description":"Leads"}}`)
	ok("agentyard_set_settings", `{"agent":"notes","settings":{"coordinates":["docs"]}}`)
	if m = mesh(); fmt.Sprint(m.Orchestrator("boss").Coordinates) != "[frontend]" || m.WithoutFolder("notes").Scratch || fmt.Sprint(m.WithoutFolder("notes").Coordinates) != "[docs]" {
		t.Errorf("boss %+v, notes %+v", m.Orchestrator("boss"), m.WithoutFolder("notes"))
	}
	ok("agentyard_set_settings", `{"agent":"notes","settings":{"coordinates":null}}`)
	if n := mesh().WithoutFolder("notes"); !n.Scratch || n.Overrides.Model.V != "opus" {
		t.Errorf("notes = %+v", n)
	}
	no("agentyard_set_settings", `{"agent":"backend","settings":{"coordinates":["docs"]}}`, "coordinates is for an orchestrator")
	no("agentyard_set_settings", `{"agent":"backend","settings":{"auth":"login"}}`, "auth is the user's to change, in the app")
	no("agentyard_set_settings", `{"agent":"notes","settings":{"isolation":"none"}}`, "sandbox")

	moved := filepath.Join(f.home, "code", "docs2")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	to, _ := json.Marshal(moved)
	ok("agentyard_move_project", `{"agent":"docs","path":`+string(to)+`}`)
	if p := mesh().Project("docs"); !config.SameFolder(p.Path, moved) {
		t.Errorf("docs is at %s", p.Path)
	}
	no("agentyard_move_project", `{"agent":"docs","path":"~/nowhere"}`, "no folder at")

	ok("agentyard_machine", `{}`, `"platform":`, `"default_isolation":`, `"isolations":[{`, `"harnesses":[{`, `"programs":[`)
	no("agentyard_set_version", `{"program":"nosuch"}`, "nosuch isn't one of its programs")
	no("agentyard_set_version", `{"program":"claude","version":"1","remove":true}`, "either version or remove")
	no("agentyard_cancel_tasks", `{}`, "give either trace, or all")
	no("agentyard_remove_machine", `{}`, "name the machine")
	ok("agentyard_activity", `{}`, `"activity":[]`)
	ok("agentyard_inspect", `{"agent":"backend"}`, `"agent":"backend"`, `"state":`, `"needs_user":false`, `"open_tasks":[]`, `"activity":[]`)
	no("agentyard_inspect", `{"agent":"nobody"}`, "no agent nobody")
	no("agentyard_inspect", `{}`, "name the agent")
	no("agentyard_tasks", `{}`, "daemon isn't running")
	ok("agentyard_remove_agent", `{"agent":"notes"}`)
	ok("agentyard_remove_agent", `{"agent":"docs"}`)
	if m = mesh(); m.WithoutFolder("notes") != nil || m.Project("docs") != nil {
		t.Error("they're still there")
	}
	if _, err := os.Stat(moved); err != nil {
		t.Error("it touched the folder")
	}
}

// Tasks are told apart by agent and by whether they're over.
func TestTasksOf(t *testing.T) {
	all := []wire.Task{
		{TaskID: "t-1", From: "user", To: "web", Status: wire.TaskCompleted, Created: "2026-01-01T00:00:01Z"},
		{TaskID: "t-2", From: "web", To: "api", Status: wire.TaskWorking, Created: "2026-01-01T00:00:02Z"},
		{TaskID: "t-3", From: "lead", To: "docs", Status: wire.TaskWorking, Created: "2026-01-01T00:00:03Z"},
	}
	for _, c := range []struct {
		of       []string
		finished bool
		want     string
	}{{nil, false, "t-3 t-2"}, {nil, true, "t-3 t-2 t-1"}, {[]string{"web"}, false, "t-2"}, {[]string{"web"}, true, "t-2 t-1"}, {[]string{}, true, ""}} {
		var ids []string
		for _, x := range tasksOf(all, c.of, c.finished) {
			ids = append(ids, x.TaskID)
		}
		if got := strings.Join(ids, " "); got != c.want {
			t.Errorf("%v %v = %q, want %q", c.of, c.finished, got, c.want)
		}
	}
}
