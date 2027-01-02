package coretest

import (
	"context"
	"embed"
	"encoding/json"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	scripts "github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/results"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sshagent"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// Sample is a mesh with agents in every state, on this machine and another,
// and a bit of everything they do.
//
//	lead        orchestrator, idle
//	web         working, with a shell and a dev server on :5173
//	api         blocked at a permission prompt
//	docs        idle, one task waiting for your accept
//	billing     stopped
//	mobile      error: its last start failed
//	infra@devbox  on another machine, idle, one task waiting for approval
//	etl@devbox    on another machine, stopped
func Sample() *Mesh {
	harness := cli.FallbackMachine().DefaultHarness
	card := func(name, host string, s state.State, desc string) registry.Card {
		c := registry.Card{Address: name, Name: name, Kind: "project", State: s, Harness: harness, Lifecycle: "resident",
			Inbound: "auto", RexSession: name, Path: new("~/code/" + name), Inbox: &registry.Inbox{}}
		if desc != "" {
			c.Description = &desc
		}
		if host != "" {
			c.Address, c.Host = name+"@"+host, &host
		}
		return c
	}
	lead := card("lead", "", state.Idle, "Plans the release and hands out the work")
	lead.Kind, lead.Path = "orchestrator", nil
	web := card("web", "", state.Working, "Vite and React front end")
	web.Model, web.Task, web.Trace = new("opus"), new("t-12"), new("tr-4")
	api := card("api", "", state.Blocked, "HTTP API in Go")
	api.StateReason = new("permission prompt")
	docs := card("docs", "", state.Idle, "User guide")
	docs.Inbound, docs.Inbox = "ask", &registry.Inbox{AwaitingAccept: 1}
	billing := card("billing", "", state.Stopped, "")
	mobile := card("mobile", "", state.Error, "iOS and Android app")
	mobile.StateReason, mobile.StartError = new("start_failed"), "the folder ~/code/mobile isn't there"
	infra := card("infra", "devbox", state.Idle, "Terraform and deploys")
	infra.Allows = &registry.Allows{From: []string{}, To: []string{"api"}, All: true}
	infra.ApprovalRequired, infra.Inbox = true, &registry.Inbox{AwaitingApproval: 1}
	etl := card("etl", "devbox", state.Stopped, "")

	at := func(min int) string {
		return time.Now().Add(-time.Duration(min) * time.Minute).UTC().Format(time.RFC3339)
	}
	now := time.Now()
	have := func(refused bool) []versions.Status {
		one := versions.Status{Harness: setup.Smolvm, Label: "smolvm", Version: "1.45.4", State: versions.Current, Looked: now.Add(-3 * time.Hour), Choices: []string{"1.45.4", "1.45.1"}}
		if refused {
			one.State, one.Newest = versions.Refused, "1.46.0"
			one.Failed = &versions.Failed{Version: "1.46.0", Check: "it starts a microVM", Why: "it didn't answer in 60 s", At: now.Add(-3 * time.Hour)}
		}
		return []versions.Status{one, {Harness: setup.Rex, Label: "Rex", Version: "1.0.1", State: versions.Waiting, Newest: "1.0.2", Note: "1.0.2 waits: this computer's battery is low", Choices: []string{"1.0.1"}}}
	}
	// What else it can have: one that isn't there, one it had once, and what
	// setup put there. This computer has the browser too.
	others := func(here bool) []versions.Status {
		out := []versions.Status{
			{Harness: spec.GVisorTool, Label: "gVisor", Version: "20261201.0", State: versions.Absent, Choices: []string{"20261201.0"}},
			{Harness: setup.Devcontainer, Label: "devcontainer CLI", Version: "0.90.0", State: versions.Idle, Choices: []string{"0.90.0"}},
		}
		if here {
			out = append(out, versions.Status{Harness: setup.Browser, Label: "browser", Version: "145.0.1", State: versions.Idle, Removable: true, Choices: []string{"145.0.1", "144.0.2"}},
				versions.Status{Harness: setup.AdBlocker, Label: "ad blocker", Version: "2026.1201", State: versions.Absent, Choices: []string{"2026.1201"}})
		}
		return out
	}
	machine := func(host, platform, os string) ui.Machine {
		m := cli.FallbackMachine()
		m.Host, m.Platform, m.OS = host, platform, os
		m.Versions, m.Available = have(host != ""), others(host == "")
		m.Sandboxes = []ui.Sandbox{
			{ID: "vm", Label: "smolvm microVM", Detail: "Its own Linux kernel in a small VM.", Available: true, Isolated: true},
			{ID: "devcontainer", Label: "Dev container", Detail: "The folder's devcontainer.json.", Why: "the folder has no devcontainer.json", Isolated: true},
			{ID: "none", Label: "No isolation", Detail: "It runs as you, with everything you can reach.", Available: true},
		}
		m.Default = "vm"
		if os == "linux" {
			m.Sandboxes[0].Available, m.Sandboxes[0].Why = false, "you can't use /dev/kvm yet"
			m.Sandboxes[0].Upgrade = &ui.Upgrade{Command: "sudo usermod -aG kvm $USER", Then: "log in again, then check again", Gives: "microVMs", Relogin: true}
			m.Sandboxes = append(m.Sandboxes[:1:1], append([]ui.Sandbox{{ID: "gvisor", Label: "gVisor", Detail: "A kernel in user space.", Available: true, Isolated: true}}, m.Sandboxes[1:]...)...)
			m.Default = "gvisor"
		}
		m.Best, m.CanChoose = m.Default, true
		m.Logins = nil
		detail := "signed in"
		if host != "" {
			detail = "no login of its own yet"
		}
		for _, h := range m.Harnesses {
			m.Logins = append(m.Logins, ui.Login{Harness: h.ID, Here: host == "", Known: true, Detail: detail, CanForward: host != ""})
		}
		return m
	}
	return &Mesh{
		Snap: ui.Snapshot{
			MeshFile: "~/.agentyard/mesh.yaml", Home: "~/.agentyard",
			Versions: have(false),
			Daemon:   &control.DaemonInfo{PID: 4242, Started: now.Add(-3 * time.Hour), Build: "daemonbuild1", MeshLoaded: now.Add(-3 * time.Hour)},
			Cards:    []registry.Card{lead, web, api, docs, billing, mobile, infra, etl},
			Peers: map[string][]string{"lead": {"web", "api", "docs"}, "web": {"api"}, "api": {"web"},
				"infra@devbox": {"api"}}, // an orchestrator takes tasks only from the user
			Tasks: []wire.Task{
				{TaskID: "t-15", Status: "submitted", Held: "approval", From: "api", To: "infra@devbox", Message: "Roll the new image out to staging, then run the smoke tests.", Trace: "tr-5", Created: at(2), Updated: at(2)},
				{TaskID: "t-14", Status: "submitted", Held: "accept", From: "lead", To: "docs", Message: "Document the new login flow. Screens are in web/src/login.", Trace: "tr-4", Created: at(6), Updated: at(6)},
				{TaskID: "t-12", Status: "working", From: "lead", To: "web", Message: "Add the login form: email, password, and the error states.", Trace: "tr-4", PeerState: "working", ElapsedS: 540, Created: at(9), Updated: at(1)},
				{TaskID: "t-11", Status: "completed", From: "web", To: "api", Message: "Which status does /login give for a wrong password?", Summary: "401 with {\"error\":\"credentials\"}.", Trace: "tr-4", ElapsedS: 48, Created: at(31), Updated: at(30)},
				{TaskID: "t-9", Status: "failed", From: "lead", To: "mobile", Message: "Bump the SDK.", Error: "mobile didn't start: its folder isn't there", Trace: "tr-3", Created: at(95), Updated: at(94)},
			},
			Links: []control.LinkInfo{{Host: "devbox", URL: "ssh://devbox", Dials: true, Up: true, Since: now.Add(-2 * time.Hour), Direction: "dialed", RTTMs: 18, Platform: "linux/amd64", Version: "0.8.5", Build: "devboxbuild1"}},
		},
		Windows: map[string][]ui.Window{
			"lead":         {{ID: "w-lead", Label: "lead", Active: true}},
			"web":          {{ID: "w-web", Label: "web", Active: true}, {ID: "sh-web", Label: "npm run dev"}},
			"api":          {{ID: "w-api", Label: "api", Active: true}},
			"docs":         {{ID: "w-docs", Label: "docs", Active: true}},
			"infra@devbox": {{ID: "w-infra", Label: "infra", Active: true}},
		},
		Tabs: map[string]wire.TabState{
			"web": {Agent: "web", Running: true, Isolation: "none",
				Tabs:  []wire.TabInfo{{Window: "w-web", Progress: &wire.TabProgress{State: "set", Percent: 40}}, {Window: "sh-web", Program: "vite", Bells: 1, Ports: []int{5173}}},
				Ports: []wire.Port{{Port: 5173, Address: "127.0.0.1", Process: "vite", Window: "sh-web", URL: "http://localhost:5173", Reach: "local"}}},
			"infra@devbox": {Agent: "infra@devbox", Running: true, Isolation: "gvisor", Host: "devbox",
				Tabs:  []wire.TabInfo{{Window: "w-infra"}},
				Ports: []wire.Port{{Port: 8080, Address: "0.0.0.0", Process: "python3", Sandbox: true, Reach: "forward"}}},
		},
		Files: map[string]map[string]string{"web": {
			"README.md":                "# web\n\nThe front end.\n\n- `npm run dev` starts it\n",
			"package.json":             "{\n  \"name\": \"web\",\n  \"scripts\": { \"dev\": \"vite\" }\n}\n",
			"src/main.tsx":             "import { App } from \"./App\";\n\nrender(<App />);\n",
			"src/App.tsx":              "export function App() {\n  return <Login />;\n}\n",
			"src/login/Login.tsx":      "export function Login() {\n  return <form />;\n}\n",
			"src/login/Login.css":      "form {\n  display: grid;\n}\n",
			"public/robots.txt":        "User-agent: *\nDisallow:\n",
			"scripts/deploy.sh":        "#!/bin/sh\nset -e\nnpm run build\n",
			"docs/architecture.md":     "# Architecture\n\nOne page, no server.\n",
			".github/workflows/ci.yml": "on: push\n",
		}},
		Git: map[string]control.GitStatus{"web": {Status: vcs.Status{Repo: true, Branch: "login-form", Head: "3f2a91c", Upstream: "origin/login-form", Ahead: 1, Behind: 0,
			Remote: "origin", PushURL: "https://example.com/acme/web.git", Branches: []string{"login-form", "main"},
			Files: []vcs.File{{Path: "src/login/Login.tsx", Index: "A", Work: " "}, {Path: "src/App.tsx", Index: " ", Work: "M"}, {Path: "src/login/Login.css", Index: " ", Work: "?"}}}}},
		Places: map[string][]vcs.Place{"web": {
			{Look: "worktree/fix-css", Name: "fix-css", Branch: "fix-css", Path: "/workspace/.worktrees/fix-css"},
			{Look: "worktree/spike", Name: "spike", Branch: "spike", Path: "/tmp/spike", Why: "its folder isn't here: it's gone, or only in the agent's sandbox, as it was made outside the project's folder. Its branch can be looked at"},
			{Look: "refs/heads/fix-css", Name: "fix-css"}, {Look: "refs/heads/login-form", Name: "login-form"}, {Look: "refs/heads/main", Name: "main"},
			{Look: "refs/remotes/origin/dark-mode", Name: "origin/dark-mode"}, {Look: "refs/remotes/origin/main", Name: "origin/main"},
		}},
		Looks: map[string]map[string]Look{"web": {
			"worktree/fix-css": {Files: map[string]string{"README.md": "# web\n\nThe front end.\n", "src/App.tsx": "export function App() {\n  return <Login wide />;\n}\n", "src/grid.css": "main {\n  display: grid;\n}\n"},
				Status: vcs.Status{Repo: true, Branch: "fix-css", Head: "9b1d2ce", Base: "main", Since: []vcs.File{{Path: "src/App.tsx", Index: "M", Work: " "}}, Files: []vcs.File{{Path: "src/grid.css", Index: " ", Work: "?"}}}},
			"refs/heads/fix-css": {Files: map[string]string{"README.md": "# web\n\nThe front end.\n", "src/App.tsx": "export function App() {\n  return <Login wide />;\n}\n"},
				Status: vcs.Status{Repo: true, Branch: "fix-css", Head: "9b1d2ce", Base: "main", Since: []vcs.File{{Path: "src/App.tsx", Index: "M", Work: " "}}}},
			"refs/heads/login-form":    {Files: map[string]string{"README.md": "# web\n\nThe front end.\n"}, Status: vcs.Status{Repo: true, Branch: "login-form", Head: "3f2a91c", Base: "main"}},
			"refs/heads/main":          {Files: map[string]string{"README.md": "# web\n"}, Status: vcs.Status{Repo: true, Branch: "main", Head: "77aa01b", NoBase: "There's no other branch to compare it with."}},
			"refs/remotes/origin/main": {Files: map[string]string{"README.md": "# web\n"}, Status: vcs.Status{Repo: true, Branch: "origin/main", Head: "77aa01b", Base: "main"}},
			"refs/remotes/origin/dark-mode": {Files: map[string]string{"README.md": "# web\n\nThe front end, also dark.\n", "src/theme/dark.css": ":root {\n  color-scheme: dark;\n}\n", "src/main.tsx": "import { App } from \"./App\";\nimport \"./theme/dark.css\";\n\nrender(<App />);\n"},
				Status: vcs.Status{Repo: true, Branch: "origin/dark-mode", Head: "c0ffee1", Base: "main", Since: []vcs.File{{Path: "README.md", Index: "M", Work: " "}, {Path: "src/main.tsx", Index: "M", Work: " "}, {Path: "src/theme/dark.css", Index: "A", Work: " "}, {Path: "src/theme/old.css", Index: "D", Work: " "}}}},
		}},
		Canvas: map[string]control.CanvasScene{"web": {Agent: "web", Version: 3, Scene: json.RawMessage(`{"type":"excalidraw","version":2,"elements":[],"files":{}}`)}},
		Schedules: []schedule.Schedule{
			{ID: "s-1", Agent: "web", Name: "Nightly tests", Message: "Run all the tests, and fix what you can.", When: schedule.When{At: "02:00", Days: []time.Weekday{1, 2, 3, 4, 5}}, Created: now.Add(-90 * time.Hour), Next: now.Add(3 * time.Hour),
				Runs: []schedule.Run{{At: now.Add(-21 * time.Hour), Task: "t-12", How: schedule.Done}, {At: now.Add(-45 * time.Hour), Task: "t-4", How: schedule.Failed, Note: "web was stopped"}}},
			{ID: "s-2@devbox", Agent: "infra@devbox", Name: "Watch the disks", Message: "Say which disks are nearly full.", When: schedule.When{Every: 60}, By: "infra@devbox", Created: now.Add(-9 * time.Hour), Next: now.Add(20 * time.Minute),
				Runs: []schedule.Run{{At: now.Add(-40 * time.Minute), Task: "t-7@devbox", How: schedule.Running}}},
			{ID: "s-3", Agent: "docs", Name: "Broken links", Message: "Find links that lead nowhere.", When: schedule.When{At: "09:00", MonthDay: 1}, Created: now.Add(-900 * time.Hour), Paused: true, Why: "it failed 3 times in a row", Failed: 3,
				Runs: []schedule.Run{{At: now.Add(-70 * time.Hour), How: schedule.Failed, Note: "no network"}}},
		},
		Results: []results.Result{
			{ID: "r-4", Agent: "web", Title: "Login form: three layouts compared", Seen: 1, Versions: []results.Version{
				{N: 1, At: now.Add(-50 * time.Minute), Kind: results.Markdown, Files: []results.File{{Name: "index.md", Size: 40}}},
				{N: 2, At: now.Add(-6 * time.Minute), Note: "With the numbers from the second test", Kind: results.Markdown, Files: []results.File{{Name: "index.md", Size: 300}, {Name: "chart.png", Size: 67}}}}},
			{ID: "r-3", Agent: "web", Title: "Sign-ups by week", Seen: 1, Versions: []results.Version{{N: 1, At: now.Add(-2 * time.Hour), Kind: results.Table, Files: []results.File{{Name: "signups.csv", Size: 60}}}}},
			{ID: "r-2@devbox", Agent: "infra@devbox", Title: "Cost of the cluster", Versions: []results.Version{{N: 1, At: now.Add(-5 * time.Hour), Note: "An interactive page", Kind: results.Page, Main: 1,
				Files: []results.File{{Name: "app.js", Size: 12}, {Name: "index.html", Size: 60}}}}},
			{ID: "r-1", Agent: "gone", Title: "Old trace", Seen: 1, Versions: []results.Version{{N: 1, At: now.Add(-90 * time.Hour), Kind: results.Other, Files: []results.File{{Name: "trace.bin", Size: 9}}}}},
		},
		CodingAgents: sampleAgents(now), AgentShelf: sampleShelf(), AgentFiles: sampleAgentFiles(),
		Connectors: sampleConnectors(), ConnectorTexts: samplePlugins("github", "gmail"), Taken: samplePlugins("github", "gmail"), Plugins: samplePlugins("github", "gmail", "tracker"),
		ResultFiles: map[string][]byte{
			"r-4/1/0":        []byte("# Three layouts\n\nA first look at them.\n"),
			"r-4/2/0":        []byte("# Three layouts\n\nThe **single column** wins: people finish it faster, and make fewer mistakes.\n\n| Layout | Time | Errors |\n|---|---|---|\n| Single column | 21 s | 2% |\n| Two columns | 34 s | 7% |\n| Steps | 29 s | 3% |\n\n![Time by layout](chart.png)\n\nMore in [the test](https://example.com/test).\n"),
			"r-4/2/1":        onePixel,
			"r-3/1/0":        []byte("week,sign-ups,share\n2026-50,120,\"4,1%\"\n2026-51,180,\"5,0%\"\n"),
			"r-2@devbox/1/0": []byte("let cost = 1"), "r-2@devbox/1/1": []byte("<!doctype html><h1>Cost</h1><script src=app.js></script>"),
			"r-1/1/0": []byte("\x00binary\x00\x00"),
		},
		Settings: map[string]ui.Settings{
			"web":          {Harness: harness, Model: "opus", Description: "Vite and React front end", Isolation: "none", Auth: "reuse", Toolchains: []string{"node"}, Layers: []string{"node@24"}},
			"docs":         {Harness: harness, Inbound: "ask", Isolation: "vm", Auth: "reuse"},
			"infra@devbox": {Host: "devbox"},
			"lead":         {Harness: harness, Model: "opus", Description: "Plans the release and hands out the work", Isolation: "vm", Auth: "reuse", Coordinates: []string{"web", "api", "docs"}},
		},
		Machines: map[string]ui.Machine{"": machine("", "macOS on arm64", "darwin"), "devbox": machine("devbox", "Ubuntu 26.04 on amd64", "linux")},
		Hosts:    []ui.Host{{Name: "devbox", Target: "me@devbox.example.com", Agents: []string{"infra@devbox", "etl@devbox"}}},
		Targets:  []ui.SSHTarget{{Alias: "devbox", Host: "devbox"}, {Alias: "buildbox"}},
		Lines: []ui.LogLine{
			{ID: 1, At: now.Add(-3 * time.Hour), Kind: "daemon", What: "the daemon started"},
			{ID: 2, At: now.Add(-31 * time.Minute), Kind: "task", Agent: "api", Task: "t-11", Trace: "tr-4", Who: "web → api", What: "task created (51 bytes)"},
			{ID: 3, At: now.Add(-30 * time.Minute), Kind: "task", Agent: "api", Task: "t-11", Trace: "tr-4", Who: "api → web", What: "replied in 48 s"},
			{ID: 4, At: now.Add(-9 * time.Minute), Kind: "task", Agent: "web", Task: "t-12", Trace: "tr-4", Who: "lead → web", What: "task created (57 bytes)"},
			{ID: 5, At: now.Add(-4 * time.Minute), Kind: "state", Agent: "api", Who: "api", What: "blocked: permission prompt"},
		},
		Mac:    &macperm.Status{App: "/Applications/Example Terminal.app", Name: "Example Terminal", Rex: true, Checked: true, Accessibility: true},
		SSH:    sshagent.Status{Agent: "ssh-agent", Keys: []sshagent.Key{{Fingerprint: "SHA256:k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3y0", Type: "ssh-ed25519", Comment: "me@laptop"}}, Known: map[string]bool{"github.com": true}},
		Models: []ui.Choice{{ID: "opus", Label: "Opus", Available: true}, {ID: "sonnet", Label: "Sonnet", Available: true}},
		Folders: map[string]ui.Dirs{
			"~":      {Path: "~", Parent: "/home", Dirs: []ui.Dir{{Name: "code"}, {Name: "notes"}}},
			"~/code": {Path: "~/code", Parent: "~", Dirs: []ui.Dir{{Name: "api", Git: true}, {Name: "billing", Git: true}, {Name: "web", Git: true}}},
		},
	}
}

// AddSub adds a subagent that isn't running, by its address (web/review), right
// after its agent and that one's others; or changes one that's there.
func (m *Mesh) AddSub(agent string, x config.SubagentFields) *registry.Card {
	main := m.card(config.MainOf(agent))
	c := *main
	c.Address, c.Name, c.Parent = agent, config.SubOf(agent), main.Address
	c.State, c.StateReason, c.StartError, c.Lifecycle = state.Stopped, nil, "", "on-demand"
	c.Description, c.Inbox, c.Task, c.Trace = nil, &registry.Inbox{}, nil, nil
	if x.Harness != "" {
		c.Harness, c.Model = x.Harness, nil
	}
	if x.Model != "" {
		c.Model = &x.Model
	}
	if x.Description != "" {
		c.Description = &x.Description
	}
	if m.Subs == nil {
		m.Subs = map[string]config.SubagentFields{}
	}
	m.Subs[agent] = x
	if old := m.card(agent); old != nil {
		c.State, c.Inbox = old.State, old.Inbox
		*old = c
		return old
	}
	at := 0
	for i, y := range m.Snap.Cards {
		if config.MainOf(y.Address) == main.Address {
			at = i + 1
		}
	}
	m.Snap.Cards = slices.Insert(slices.Clone(m.Snap.Cards), at, c)
	return &m.Snap.Cards[at]
}

// AddSubs gives web and infra subagents: web/review is idle and has its window,
// web/tests works, web/docs is stopped, and so is infra/audit on devbox.
func (m *Mesh) AddSubs() {
	other := cli.FallbackMachine().Harnesses[1].ID
	m.AddSub("web/docs", config.SubagentFields{Description: "Keeps the docs in step"})
	m.AddSub("web/review", config.SubagentFields{Harness: other, Description: "Reviews each change before it's committed", Instructions: "Be strict."}).State = state.Idle
	m.AddSub("web/tests", config.SubagentFields{Model: "sonnet", Description: "Writes and runs the tests"}).State = state.Working
	m.AddSub("infra/audit@devbox", config.SubagentFields{Description: "Looks for open ports"})
	m.Windows["web"] = append(slices.Clone(m.Windows["web"]), ui.Window{ID: "w-web/review", Label: "web/review"}, ui.Window{ID: "w-web/tests", Label: "web/tests"})
}

// AddInstances gives web a subagent that works on n tasks at once, of which the
// first and the second do, and has web wait for them.
func (m *Mesh) AddInstances(n int) {
	c := m.AddSub("web/report", config.SubagentFields{Description: "Writes the weekly reports", Instances: n})
	c.State, c.Instances, c.InstancesWorking = state.Working, n, 2
	two := *c
	two.Address, two.Name, two.InstanceOf, two.Instances, two.InstancesWorking = "web/report#2", "report#2", "web/report", 0, 0
	i := slices.IndexFunc(m.Snap.Cards, func(x registry.Card) bool { return x.Address == "web/report" })
	m.Snap.Cards = slices.Insert(slices.Clone(m.Snap.Cards), i+1, two)
	web := m.card("web")
	web.State, web.Awaits = state.Waiting, 2
	m.Windows["web"] = append(slices.Clone(m.Windows["web"]), ui.Window{ID: "w-web/report", Label: "web/report"}, ui.Window{ID: "w-web/report#2", Label: "web/report#2"})
}

// onePixel is a picture: a PNG of one pixel.
var onePixel = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\b\x02\x00\x00\x00\x90wS\xde\x00\x00\x00\fIDATx\x9cc\xf8\xcf\xc0\x00\x00\x03\x01\x01\x00\xc9\xfe\x92\xef\x00\x00\x00\x00IEND\xaeB`\x82")

//go:embed plugins/*.lua
var plugins embed.FS

// samplePlugins are what the plugins repository has, in short: their tools do
// nothing.
func samplePlugins(names ...string) map[string]string {
	out := map[string]string{}
	for _, n := range names {
		b, err := plugins.ReadFile("plugins/" + n + ".lua")
		if err != nil {
			panic(err)
		}
		out[n] = string(b)
	}
	return out
}

// sampleConnectors are one of each of two, with GitHub signed in and web asking
// before it changes something there.
func sampleConnectors() []connectors.Info {
	var out []connectors.Info
	texts := samplePlugins("github", "gmail")
	for _, name := range []string{"github", "gmail"} {
		c, err := connectors.Load(context.Background(), texts[name])
		if err != nil {
			panic(err)
		}
		out = append(out, connectors.Info{ID: c.Name, Called: c.Title, Connector: *c})
	}
	out[0].Signed, out[0].Access = true, map[string]connectors.Access{"web": connectors.Ask}
	return out
}

// sampleAgents are four that the user has: one that's up to date, one that
// stays on a version and whose newer script failed, one whose newest program
// did, and one that no agent was yet.
func sampleAgents(now time.Time) []versions.Listed {
	var out []versions.Listed
	for i, a := range harness.All()[:4] {
		x := versions.Listed{Name: a.Info().Name, Label: a.Info().Label, Ran: i < 3, Any: i != 1}
		x.About, x.HarnessSummary = says(a)
		x.Program = versions.Status{Harness: x.Name, Label: x.Label, Version: "3.1.4", State: versions.Current, Looked: now.Add(-3 * time.Hour), Choices: []string{"3.1.4", "3.1.2"}}
		x.Program.Plugin = &versions.Status{Harness: harness.PluginOf(x.Name), Version: "3-aaaaaaaaaaaa", State: versions.Current, Looked: now}
		switch i {
		case 1:
			x.Program.Kept, x.Program.Newest = true, "3.2.0"
			x.Program.Plugin.State, x.Program.Plugin.Failed = versions.Refused, &versions.Failed{Version: "4-bbbbbbbbbbbb", Check: "a message in, and its reply back", Why: "it showed no reply in 60 s", At: now}
		case 2:
			x.Program.State, x.Program.Newest = versions.Refused, "3.2.0"
			x.Program.Failed = &versions.Failed{Version: "3.2.0", Check: "a message in, and its reply back", Why: "it showed no reply in 60 s", At: now}
		case 3:
			x.Program.Choices = x.Program.Choices[:1]
		}
		out = append(out, x)
	}
	return out
}

func says(a harness.Adapter) (string, pluginindex.HarnessSummary) {
	l, ok := a.(*luaharness.Adapter)
	if !ok {
		return a.Info().Detail, pluginindex.HarnessSummary{}
	}
	return scripts.Says(l)
}

// sampleShelf are two that agentyard comes with and one in a folder.
func sampleShelf() []versions.Shared {
	var out []versions.Shared
	for _, p := range scripts.Shipped() {
		out = append(out, versions.Shared{Plugin: p, Here: true})
	}
	return append(out, versions.Shared{Name: "quill", Title: "Quill", About: "A small coding agent for the terminal", Kind: pluginindex.Harness, Folder: "small_ones",
		Harness: &pluginindex.HarnessSummary{Hosts: []string{"api.quill.example"}, Logins: []string{"~/.quill/auth.json", "$QUILL_KEY"}, Isolations: []string{harness.IsolationVM, harness.IsolationNone}}},
		versions.Shared{Name: "tomorrow", Title: "Tomorrow", About: "One that needs more of agentyard", Kind: pluginindex.Harness, Newer: true, Harness: &pluginindex.HarnessSummary{}})
}

func sampleAgentFiles() map[string]map[string][]byte {
	out := map[string]map[string][]byte{}
	for _, a := range harness.All() {
		if l, ok := a.(*luaharness.Adapter); ok {
			out[a.Info().Name], _ = l.Files()
		}
	}
	return out
}
