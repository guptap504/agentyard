// Package monkey tries to break the app: a crawler that reaches every
// element there is and presses it (crawl_test.go), and a monkey that does
// anything in any order (monkey_test.go), each step followed by what must
// always hold (check_test.go). Both run on uitest's headless app; the
// monkey also runs on the real one (real_test.go).
//
//	go test ./uitest/monkey                       # a short run, the same each time
//	AGENTYARD_MONKEY=20m go test ./uitest/monkey -run Monkey -timeout 0
//	AGENTYARD_MONKEY_SEED=1234 go test ./uitest/monkey -run Monkey -v
package monkey

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	aui "github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

// hostile is text from agents, files and people that has broken programs.
var hostile = []string{
	"",
	" ",
	"a",
	strings.Repeat("W", 300),
	strings.Repeat("long words that wrap ", 400),
	"line one\nline two\r\nline three\rfour",
	"tab\tand\vvertical\ffeed",
	"nul\x00inside",
	"\x1b[31mred\x1b[0m\x1b]0;title\x07",
	"ends early\u202Etxt.exe\u202C \u2066isolated\u2069",
	"مرحبا بالعالم שלום עולם abc 123",
	"👩‍👩‍👧‍👦🏳️‍🌈👍🏽🇮🇳 e\u0301\u0301\u0301\u0301",
	"Z\u0300\u0301\u0302\u0303\u0304\u0305\u0306\u0307\u0308\u0309a\u0310\u0311l\u0312\u0313g\u0314o",
	"line\u2028separator\u2029paragraph",
	"\ufeffbom \u200bzero\u200dwidth\u00a0nbsp\u00adsoft",
	"\xff\xfe not \xc3\x28 utf-8 \xed\xa0\x80",
	"<script>alert(1)</script> & \"quotes\" 'single' `tick` $(id) ; false", // the real app's monkey types it into real shells
	"../../../../etc/passwd",
	`C:\Users\me\..\x`,
	"[link](javascript:alert(1)) ![img](file:///etc/passwd) **bold** `code`",
	"%s %d %n %!v(MISSING) {{.}} ${HOME}",
	strings.Repeat("深", 200),
	strings.Repeat("a\n", 500),
	"-1", "0", "65536", "99999999999999999999", "5173", "1e9",
	"api.example.com", "*.example.com", "user@host -p 22", "-oProxyCommand=id",
}

// words find things in lists and fill fields as people do.
var words = []string{"a", "web", "api", "theme dark", "canvas", "editor", "restart", "stop", "t-15", "main", "fix the login", "opus", "devbox", "me@devbox.example.com", "~/code/web", "login", "README", "x"}

var states = []state.State{state.Idle, state.Working, state.Blocked, state.Waiting, state.Starting, state.Building, state.Error, state.Stopped, state.Unknown, "", "of a newer version"}

// meshes are the states a mesh starts in, by name.
var meshes = map[string]func() *coretest.Mesh{
	"sample": coretest.Sample,
	"none": func() *coretest.Mesh {
		m := coretest.Sample()
		m.Snap.Cards, m.Snap.Tasks, m.Snap.Peers, m.Snap.Links = nil, nil, nil, nil
		m.Windows, m.Hosts, m.Lines = map[string][]aui.Window{}, nil, nil
		return m
	},
	"one": func() *coretest.Mesh {
		m := coretest.Sample()
		m.Snap.Cards, m.Snap.Links, m.Hosts = m.Snap.Cards[1:2], nil, nil
		m.Snap.Tasks, m.Snap.Peers = nil, nil
		return m
	},
	"subagents": func() *coretest.Mesh { // and one whose agent isn't there
		m := coretest.Sample()
		m.AddSubs()
		m.AddSub("etl/lost@devbox", config.SubagentFields{Description: "Its agent isn't there"})
		m.Snap.Cards = slices.DeleteFunc(m.Snap.Cards, func(x registry.Card) bool { return x.Address == "etl@devbox" })
		return m
	},
	"many": func() *coretest.Mesh {
		m := coretest.Sample()
		for i := range 60 {
			c := m.Snap.Cards[1+i%5]
			c.Name = fmt.Sprintf("agent-%d", i)
			if i%7 == 0 {
				c.Name = "a-very-long-name-of-forty-characters-" + fmt.Sprint(100+i)
			}
			c.Address, c.RexSession, c.State = c.Name, c.Name, states[i%len(states)]
			m.Snap.Cards = append(m.Snap.Cards, c)
			m.Windows[c.Name] = []aui.Window{{ID: "w-" + c.Name, Label: c.Name, Active: true}}
		}
		for i := range 120 {
			t := m.Snap.Tasks[i%5]
			t.TaskID = fmt.Sprintf("t-%d", 1000+i)
			m.Snap.Tasks = append(m.Snap.Tasks, t)
		}
		for i := range 300 {
			l := m.Lines[i%5]
			l.ID = int64(10 + i)
			m.Lines = append(m.Lines, l)
		}
		for i := range 12 {
			m.Windows["web"] = append(m.Windows["web"], aui.Window{ID: fmt.Sprintf("x-%d", i), Label: fmt.Sprintf("shell %d", i)})
		}
		return m
	},
	"states": func() *coretest.Mesh { // every state, on this machine and another
		m := coretest.Sample()
		for i, s := range states {
			for _, c := range []registry.Card{m.Snap.Cards[1], m.Snap.Cards[6]} {
				c.Name = fmt.Sprintf("s%d", i)
				c.Address, c.State = c.Name, s
				if c.Host != nil {
					c.Address += "@" + *c.Host
				}
				m.Snap.Cards = append(m.Snap.Cards, c)
			}
		}
		return m
	},
	"hostile": func() *coretest.Mesh {
		m := coretest.Sample()
		h := func(i int) string { return hostile[i%len(hostile)] }
		for i := range m.Snap.Cards {
			c := &m.Snap.Cards[i]
			c.Description, c.Model, c.StateReason, c.StartError = new(h(3+i)), new(h(5+i)), new(h(7+i)), h(9+i)
			c.Changes, c.NewVM = []string{h(4 + i), h(10 + i)}, h(3)
			c.Stale = new(true)
		}
		for i := range hostile {
			t := m.Snap.Tasks[i%len(m.Snap.Tasks)]
			t.TaskID, t.Message, t.Summary, t.Error = fmt.Sprintf("t-%d", 200+i), h(i), h(i+1), h(i+2)
			m.Snap.Tasks = append(m.Snap.Tasks, t)
			m.Lines = append(m.Lines, aui.LogLine{ID: int64(100 + i), At: time.Now(), Kind: "task", Who: h(i), What: h(i + 1)})
			m.Windows["web"] = append(m.Windows["web"], aui.Window{ID: fmt.Sprintf("h-%d", i), Label: h(i)})
			if name := strings.Trim(strings.ReplaceAll(h(i), "\x00", ""), "/."); name != "" {
				m.Files["web"][name] = h(i + 1)
				g := m.Git["web"]
				g.Files = append(g.Files, vcs.File{Path: name, Index: " ", Work: "M"})
				g.Branches = append(g.Branches, h(i))
				m.Git["web"] = g
				at := "refs/heads/" + name
				m.Places["web"] = append([]vcs.Place{{Look: at, Name: name}, {Look: "worktree/" + name, Name: name, Path: "/" + name, Branch: h(i + 1), Why: h(i + 2)}}, m.Places["web"]...)
				m.Looks["web"][at] = coretest.Look{Files: map[string]string{name: h(i + 1)}, Status: vcs.Status{Repo: true, Branch: name, Base: h(i + 3), Since: []vcs.File{{Path: name, Index: "R", Work: " ", Orig: h(i + 4)}}}}
			}
		}
		m.Snap.Warnings = []string{h(3), h(4), h(9)}
		return m
	},
	"no daemon": func() *coretest.Mesh {
		m := coretest.Sample()
		m.Snap.Daemon = nil
		return m
	},
	"asks": func() *coretest.Mesh { // what projects' own files ask for, before a start
		m := coretest.Sample()
		some := []spec.RepoChange{
			{Key: "egress", Name: "Host it may reach", New: "db.example.com", Widens: true, Why: "it can send anything there"},
			{Key: "model", Name: "Model", Old: "opus", New: "sonnet"},
		}
		all := slices.Clone(some)
		for i, x := range hostile {
			all = append(all, spec.RepoChange{Key: "egress", Name: x, Old: x, New: fmt.Sprint(i, x), Widens: i%2 == 0, Why: x})
		}
		m.Asks = map[string][]spec.RepoChange{"web": some, "billing": all[:12], "docs": all, "mobile": some}
		m.PlanAsks = map[string][]spec.RepoChange{"~/code/web": some, "web": all}
		m.Refused = map[string]bool{"mobile": true}
		return m
	},
	"signed out": func() *coretest.Mesh { // logins that are missing or refused, before a start and in one
		m := coretest.Sample()
		m.Needs = map[string]*signin.Need{}
		reasons := []state.Reason{state.ReasonNoLogin, state.ReasonLoginRefused, state.ReasonSignIn, state.ReasonLoginRefused}
		for i := range m.Snap.Cards {
			c := &m.Snap.Cards[i]
			m.Needs[c.Address] = need(c.Address, i)
			if n := i % 5; n < len(reasons) {
				c.StateReason, c.StartError = new(string(reasons[n])), ""
				if c.State = state.Blocked; n < 2 {
					c.State, c.StartError = state.Error, m.Needs[c.Address].Title()+". Looked in: "+hostile[3+i%3]
				}
			} else {
				c.OwnLogin = true
			}
		}
		for i, h := range []string{"claude", "codex@devbox"} {
			m.Needs[h] = need("", i)
		}
		return m
	},
	"older daemon": func() *coretest.Mesh {
		m := coretest.Sample()
		m.Snap.DaemonOlder = true
		return m
	},
	"chats": func() *coretest.Mesh { // bots the user writes to their agents with
		m := coretest.Sample()
		texts := map[string]string{"telegram": `connector { api = 5, name = "telegram", title = "Telegram", hosts = { "api.telegram.org" }, sign_in = key { path = "/bot{key}" } }
local no = function() end
chat { open = no, send = no, edit = no, poll = no }
tool { name = "send", about = "Sends", run = function() return "" end }`}
		maps.Copy(texts, m.ConnectorTexts)
		c, err := connectors.Load(context.Background(), texts["telegram"])
		if err != nil {
			panic(err)
		}
		talk := connectors.Talk{Agents: []string{"api", "web"}, Act: true, Tell: true, Topics: true}
		bot := func(id string, t connectors.TalkInfo) connectors.Info {
			return connectors.Info{ID: id, Called: id, Connector: *c, Signed: true, Talk: &t}
		}
		paired := talk
		paired.User = &connectors.TalkUser{ID: "1", Name: hostile[1], Bot: "9"}
		night := paired
		night.Standby = "devbox"
		m.ConnectorTexts = texts
		m.Connectors = []connectors.Info{
			bot("new bot", connectors.TalkInfo{}),
			bot("work bot", connectors.TalkInfo{Talk: paired, On: true, Bot: "@yard_bot", Note: hostile[2]}),
			bot("night bot", connectors.TalkInfo{Talk: night, Bot: "@yard_bot", Standing: hostile[2]}),
			bot("lost bot", connectors.TalkInfo{Talk: paired, Bot: "@yard_bot", Trouble: hostile[3]}),
		}
		return m
	},
	"machines down": func() *coretest.Mesh {
		m := coretest.Sample()
		m.Snap.Links[0].Up, m.Snap.Links[0].LastError = false, "ssh: connect to host devbox.example.com port 22: Operation timed out"
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Host != nil {
				c.State, c.StateReason = state.Unknown, new("link_down")
			}
		}
		return m
	},
	"setup": func() *coretest.Mesh {
		m := coretest.Sample()
		m.SetupNeeded, m.Snap.Daemon, m.Snap.Cards = true, nil, nil
		return m
	},
	"updated": func() *coretest.Mesh { // the next version's daemon runs: open puts its command in place
		m := coretest.Sample()
		d := *m.Snap.Daemon
		d.Build = nextBuild
		m.Snap.Daemon = &d
		return m
	},
	"steps": func() *coretest.Mesh { // an administrator's step would isolate agents here
		m := coretest.Sample()
		here := m.Machines[""]
		here.Default = "none"
		here.Sandboxes = []aui.Sandbox{
			{ID: "vm", Label: "smolvm microVM", Why: "you can't use /dev/kvm yet", Upgrade: &aui.Upgrade{Command: "sudo usermod -aG kvm $USER", Gives: "microVMs", Relogin: true}},
			{ID: "gvisor", Label: "gVisor", Why: "it isn't installed", Upgrade: &aui.Upgrade{Command: "sudo install-runsc"}},
			{ID: "none", Label: "No isolation", Available: true},
		}
		m.Machines[""] = here
		return m
	},
	"paused": func() *coretest.Mesh {
		m := coretest.Sample()
		m.Snap.Paused = &control.PauseInfo{All: true}
		return m
	},
}

// need is what's wrong with an agent's login, the ith of all kinds.
func need(agent string, i int) *signin.Need {
	n := &signin.Need{Agent: agent, Harness: "codex", Label: "Codex", OS: []string{"darwin", "windows", "linux"}[i%3], State: []signin.State{signin.Missing, signin.Expired, signin.Ending, signin.Refused, signin.Unusable}[i%5],
		Detail: hostile[i%len(hostile)], Command: "codex login", AgentHow: "Sign in on the screen Codex shows in its window.",
		Places: []harness.Place{{Kind: harness.PlaceFile, Name: "/Users/me/.codex/auth.json"}, {Kind: harness.PlaceItem, Name: hostile[(i+3)%len(hostile)], Store: "macOS Keychain"}, {Kind: harness.PlaceEnv, Name: "OPENAI_API_KEY"}}}
	switch i % 4 {
	case 1:
		n.Pick = []harness.SignInPick{{ID: "a", Label: "Anthropic"}, {ID: "b", Label: hostile[(i+4)%len(hostile)]}}
	case 2:
		n.Command, n.Instead = "", hostile[(i+2)%len(hostile)]+" is on another machine"
	case 3:
		n.Command, n.NotInstalled, n.AgentHow, n.AgentWhy = "", true, "", "it can't be kept in a sandbox yet"
	}
	return n
}

func meshNames() []string {
	var out []string
	for n := range meshes {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// methods are the daemon's calls that can fail or be slow.
var methods = []string{"Snapshot", "Events", "Log", "Report", "FileNames", "FileSearch", "Start", "Stop", "Restart", "Down", "RestartDaemon", "Recheck", "CanvasLoad", "CanvasSave", "Results", "ReadResult", "SeeResult", "AskOfResult", "DeleteResult", "Schedules", "Schedule save", "Schedule pause", "Schedule resume", "Schedule delete", "Schedule run", "CodingAgents", "CodingAgentsAway", "AgentShelf", "AddPluginRepo", "DropPluginRepo", "AddAgentRepo", "DropAgentRepo", "LookAtAgentShelf", "AddCodingAgent", "RemoveCodingAgent", "SetCodingAgent", "LookForCodingAgents", "CheckCodingAgent", "CodingAgentFiles", "SaveCodingAgent", "RestoreCodingAgent", "CodingAgentEverywhere", "AgentRepoEverywhere", "PluginEverywhere", "PluginRepoEverywhere", "Connectors", "SetConnectorKey", "SignInConnector", "SignOutConnector", "LetUse", "SetTalk", "PairTalk", "UnpairTalk", "ReadConnector", "ReadServer", "LookAgain", "AddPlugin", "MakeConnector", "RenameConnector", "MoveConnector", "RemoveConnector", "RemovePlugin", "NewPlugin", "ConnectorText", "SaveConnector", "Plugins", "LookForPlugins", "CheckConnector", "TryConnector", "FileList", "FileRead", "FileWrite", "FileStat",
	"GitStatus", "GitDiff", "GitDo", "TabState", "Forward", "SetForwardPorts", "Accept", "Approve", "Defer", "SendNow", "Deny", "Pause", "Resume", "Kill", "Task", "Forget", "Send", "PlanAdd", "Toolchains", "Dirs",
	"Add", "AddOrchestrator", "Settings", "SaveSettings", "Subagent", "SaveSubagent", "Peer", "Unpeer", "Remove", "Removal", "MacPermissions", "SSHStatus", "Machine", "Models", "CheckVersions", "InstallBrowser", "ForwardLogin", "DefaultIsolation", "UseLogins", "Hosts", "AddHost", "RemoveHost", "HostRemoval", "EnsureDaemon",
	"Open", "Windows", "CloseWindow", "Shell", "RepoSpec", "RepoAnswer", "OpenRunning", "SignIn", "SignInTarget", "MachineShells", "ShellsTarget", "OwnLogin"}

// gate holds the calls of some methods until it's told to answer them, in
// any order.
type gate struct {
	mu    sync.Mutex
	hold  map[string]bool
	calls []*call
	asked map[string]int // how often each method was called
}

type call struct {
	method string
	answer chan error
}

func (g *gate) wait(ctx context.Context, method string) error {
	g.mu.Lock()
	if g.asked == nil {
		g.asked = map[string]int{}
	}
	g.asked[method]++
	if !g.hold[method] {
		g.mu.Unlock()
		return nil
	}
	c := &call{method, make(chan error, 1)}
	g.calls = append(g.calls, c)
	g.mu.Unlock()
	select {
	case err := <-c.answer:
		return err
	case <-ctx.Done():
		g.mu.Lock()
		g.calls = slices.DeleteFunc(g.calls, func(x *call) bool { return x == c })
		g.mu.Unlock()
		return ctx.Err()
	}
}

func (g *gate) set(method string, on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hold == nil {
		g.hold = map[string]bool{}
	}
	g.hold[method] = on
}

// answer ends the nth call held of a method, with err or as usual.
func (g *gate) answer(n int, err error) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.calls) == 0 {
		return false
	}
	slices.SortStableFunc(g.calls, func(a, b *call) int { return strings.Compare(a.method, b.method) })
	i := n % len(g.calls)
	g.calls[i].answer <- err
	g.calls = slices.Delete(g.calls, i, i+1)
	return true
}

func (g *gate) held() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func (g *gate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hold = nil
	for _, c := range g.calls {
		c.answer <- nil
	}
	g.calls = nil
}

var errs = []error{
	errors.New("the daemon didn't answer in time"),
	errors.New(strings.Repeat("a very long reason ", 60)),
	errors.New("first line\nsecond line\nthird"),
	errors.New("unbroken" + strings.Repeat("x", 400)),
	context.DeadlineExceeded,
}

// change does one thing that a mesh does by itself, or that others do to it.
func change(m *coretest.Mesh, r *rand.Rand) {
	card := func() *registry.Card {
		if len(m.Snap.Cards) == 0 {
			return &registry.Card{}
		}
		m.Snap.Cards = slices.Clone(m.Snap.Cards)
		return &m.Snap.Cards[r.IntN(len(m.Snap.Cards))]
	}
	text := func() string { return hostile[r.IntN(len(hostile))] }
	switch r.IntN(27) {
	case 0, 1, 2, 3:
		c := card()
		c.State, c.StateReason, c.StartError = states[r.IntN(len(states))], nil, ""
		if r.IntN(2) == 0 {
			c.StateReason, c.StartError = new(text()), text()
		}
	case 4:
		if n := len(m.Snap.Cards); n > 0 {
			i := r.IntN(n)
			m.Snap.Cards = slices.Delete(slices.Clone(m.Snap.Cards), i, i+1)
		}
	case 5:
		all := coretest.Sample().Snap.Cards
		c := all[r.IntN(len(all))]
		if !slices.ContainsFunc(m.Snap.Cards, func(x registry.Card) bool { return x.Address == c.Address }) {
			m.Snap.Cards = append(slices.Clone(m.Snap.Cards), c)
		}
	case 6:
		c := card()
		c.Description, c.Model = new(text()), new(text())
	case 7:
		c := card()
		c.Stale, c.Changes, c.NewVM = new(r.IntN(2) == 0), []string{text(), text()}, text()
	case 8, 9:
		t := wire.Task{TaskID: fmt.Sprintf("t-%d", 500+r.IntN(500)), Status: []string{"submitted", "working", "completed", "failed", "canceled", "input-required"}[r.IntN(6)],
			Held: []string{"", "accept", "approval", "deferred", "paused"}[r.IntN(5)], From: "lead", To: card().Address, Message: text(), Summary: text(), Error: text(), Created: time.Now().UTC().Format(time.RFC3339), Trace: "tr-9"}
		if !slices.ContainsFunc(m.Snap.Tasks, func(x wire.Task) bool { return x.TaskID == t.TaskID }) {
			m.Snap.Tasks = append(slices.Clone(m.Snap.Tasks), t)
		}
	case 10:
		if n := len(m.Snap.Tasks); n > 0 {
			i := r.IntN(n)
			m.Snap.Tasks = slices.Delete(slices.Clone(m.Snap.Tasks), i, i+1)
		}
	case 11:
		if m.Snap.Daemon == nil {
			m.Snap.Daemon = coretest.Sample().Snap.Daemon
		} else {
			m.Snap.Daemon = nil
		}
	case 12:
		m.Snap.DaemonOlder = !m.Snap.DaemonOlder
	case 13:
		if len(m.Snap.Links) > 0 {
			m.Snap.Links = slices.Clone(m.Snap.Links)
			l := &m.Snap.Links[0]
			l.Up, l.LastError, l.Outdated = !l.Up, text(), r.IntN(2) == 0
		} else {
			m.Snap.Links = coretest.Sample().Snap.Links
		}
	case 14, 15:
		a := card().Address
		m.Windows[a] = append(slices.Clone(m.Windows[a]), aui.Window{ID: fmt.Sprintf("n-%d", r.IntN(1000)), Label: text()})
	case 16:
		a := card().Address
		if n := len(m.Windows[a]); n > 0 {
			i := r.IntN(n)
			m.Windows[a] = slices.Delete(slices.Clone(m.Windows[a]), i, i+1)
		}
	case 17:
		a := card().Address
		var ts wire.TabState
		ts.Agent, ts.Running = a, true
		for _, w := range m.Windows[a] {
			ts.Tabs = append(ts.Tabs, wire.TabInfo{Window: w.ID, Program: text(), Bells: r.IntN(4), Progress: &wire.TabProgress{State: []string{"set", "error", "indeterminate", "paused", ""}[r.IntN(5)], Percent: r.IntN(200) - 50}})
		}
		for range r.IntN(20) {
			ts.Ports = append(ts.Ports, wire.Port{Port: r.IntN(65536), Address: "0.0.0.0", Process: text(), Reach: []string{"local", "forward", "none", ""}[r.IntN(4)]})
		}
		m.Tabs[a] = ts
	case 18:
		if f := m.Files["web"]; f != nil {
			f["src/App.tsx"] = text()
		}
	case 19:
		delete(m.Files["web"], "README.md")
		for at := range m.Looks["web"] { // or a branch
			if r.IntN(4) == 0 {
				delete(m.Looks["web"], at)
			}
		}
	case 20:
		g := m.Git["web"]
		g.Branch, g.Ahead, g.Behind, g.Repo = text(), r.IntN(3), r.IntN(3), r.IntN(5) > 0
		if r.IntN(2) == 0 {
			g.Files = append(slices.Clone(g.Files), vcs.File{Path: "src/" + strings.ReplaceAll(text(), "\x00", ""), Index: " ", Work: string("MDU?"[r.IntN(4)])})
		}
		m.Git["web"] = g
	case 21:
		if m.Snap.Paused == nil {
			m.Snap.Paused = &control.PauseInfo{All: r.IntN(2) == 0, Traces: []string{"tr-4"}}
		} else {
			m.Snap.Paused = nil
		}
	case 22:
		m.Lines = append(m.Lines, aui.LogLine{ID: int64(1000 + len(m.Lines)), At: time.Now(), Kind: "state", Agent: "web", Who: text(), What: text()})
	case 23:
		m.Snap.Warnings = []string{text()}
	case 24: // a login goes, or comes back
		c := card()
		m.Needs, m.Seen = maps.Clone(m.Needs), fmt.Sprint(r.IntN(1000))
		if m.Needs == nil {
			m.Needs = map[string]*signin.Need{}
		}
		if m.Needs[c.Address] != nil {
			delete(m.Needs, c.Address)
		} else {
			m.Needs[c.Address] = need(c.Address, r.IntN(60))
		}
	case 25: // a sign-in goes on
		for _, x := range m.SignIns {
			x.Exited, x.Code = r.IntN(2) == 0, r.IntN(2)
			if x.Exited && r.IntN(2) == 0 {
				x.Found, m.Needs = "~/.codex/auth.json", nil
			}
		}
	case 26:
		c := card()
		c.StateReason, c.OwnLogin = new(string([]state.Reason{state.ReasonNoLogin, state.ReasonLoginRefused, state.ReasonSignIn}[r.IntN(3)])), r.IntN(2) == 0
		c.State = []state.State{state.Error, state.Blocked}[r.IntN(2)]
	}
}

// event is a step the daemon says by itself.
func event(r *rand.Rand) progress.Event {
	steps := []string{progress.StepTabsChanged, progress.StepPortsChanged, progress.StepVM, progress.StepReady, progress.StepTaskHeld, progress.StepCanvas, progress.StepResult, progress.StepResults, progress.StepState}
	ops := []progress.Op{progress.OpUp, progress.OpCanvas, progress.OpResult, progress.OpTasks, progress.OpState, progress.OpSetup, progress.OpTabs}
	return progress.Event{Time: time.Now(), Agent: []string{"web", "api", "lead", "docs", "infra@devbox", "gone", ""}[r.IntN(7)], Op: ops[r.IntN(len(ops))], Step: steps[r.IntN(len(steps))],
		Status: []progress.Status{progress.Start, progress.OK, progress.Fail, progress.Info}[r.IntN(4)], Msg: hostile[r.IntN(len(hostile))]}
}

// probe is the testing.TB an app under the monkey gets: a failure is kept,
// to be shrunk before it's reported.
type probe struct {
	testing.TB
	mu    sync.Mutex
	fails []string
	clean []func()
}

type stopped struct{}

func (p *probe) Helper() {}
func (p *probe) fail(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fails = append(p.fails, s)
}
func (p *probe) Error(a ...any)            { p.fail(strings.TrimSpace(fmt.Sprintln(a...))) }
func (p *probe) Errorf(f string, a ...any) { p.fail(fmt.Sprintf(f, a...)) }
func (p *probe) Fatal(a ...any)            { p.Error(a...); panic(stopped{}) }
func (p *probe) Fatalf(f string, a ...any) { p.Errorf(f, a...); panic(stopped{}) }
func (p *probe) Log(...any)                {}
func (p *probe) Logf(string, ...any)       {}
func (p *probe) Name() string              { return "monkey" }
func (p *probe) Cleanup(fn func())         { p.clean = append(p.clean, fn) }
func (p *probe) Failed() bool              { p.mu.Lock(); defer p.mu.Unlock(); return len(p.fails) > 0 }
func (p *probe) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.fails
	p.fails = nil
	return f
}
func (p *probe) end() {
	for _, v := range slices.Backward(p.clean) {
		v()
	}
	p.clean = nil
}
