package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// agentyard mcp is an MCP server on stdio for programs outside agentyard
// (a desktop assistant, an editor, a script) to manage it. It acts as the user,
// as the app and the CLI do, over every agent: it runs the app's own
// backend, so each tool does what the app's button does. Approving an
// orchestrator's held request, signing in, and what an agent may do with a
// connector stay with the user, in the app or the CLI.
// Destructive tools say so (MCP annotations), so a client asks first.

func mcpUsage() string {
	var out strings.Builder
	out.WriteString(mcpUsageText)
	for _, a := range harness.All() {
		if in := a.Info(); in.AddMCP != "" {
			out.WriteString(" For " + in.Label + ": " + in.AddMCP + "\n")
		}
	}
	return strings.TrimRight(out.String(), "\n") + "\n"
}

const mcpUsageText = `usage: agentyard mcp

An MCP server on stdin and stdout, for programs outside agentyard to
manage it: list, start, stop and restart agents, add them in a folder or
with none (scratch agents, orchestrators), remove them, change settings
and links, send any agent a task and read its reply, read what agents
published, use the tabs and ports of an agent's session, and see to your
other machines and the versions of the coding agents. It acts as you, like
the app.

Add it to an MCP client as the command "agentyard" with the argument
"mcp".`

func runMCP(ctx context.Context, args []string, env Env) int {
	if len(args) > 0 {
		fmt.Fprint(env.Stderr, mcpUsage())
		if args[0] == "-h" || args[0] == "--help" {
			return exitOK
		}
		return exitUsage
	}
	in, ok := env.Stdin.(io.ReadCloser)
	if !ok {
		in = io.NopCloser(env.Stdin)
	}
	s := newHostMCP(newUIBackend(env), Version)
	err := s.Run(ctx, &mcp.IOTransport{Reader: &noBOM{r: bufio.NewReader(in), c: in}, Writer: nopWriteCloser{env.Stdout}})
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(env.Stderr, "agentyard mcp: %v\n", err)
		return exitFail
	}
	return exitOK
}

// noBOM is a client's input without the byte order mark that some begin
// it with: Windows PowerShell does, for a program it starts where the
// console's encoding is UTF-8.
type noBOM struct {
	r      *bufio.Reader
	c      io.Closer
	looked bool
}

func (n *noBOM) Read(p []byte) (int, error) {
	if !n.looked {
		n.looked = true
		if b, _ := n.r.Peek(3); string(b) == "\ufeff" {
			n.r.Discard(3)
		}
	}
	return n.r.Read(p)
}

func (n *noBOM) Close() error { return n.c.Close() }

// hostTool is one tool and what it runs; args is the call's arguments
// (an empty object when none were given).
type hostTool struct {
	tool *mcp.Tool
	run  func(ctx context.Context, args json.RawMessage) (any, error)
}

func newHostMCP(b *uiBackend, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "agentyard", Title: "agentyard", Version: version}, &mcp.ServerOptions{
		Instructions: "agentyard runs coding agents, each in its own sandbox with its own project, and lets them send each other tasks. " +
			"These tools manage it as the user would in the agentyard app: agentyard_status first, to see every agent and its address. " +
			"To have an agent do something, agentyard_send_task, then agentyard_get_task for its reply.",
		Capabilities: &mcp.ServerCapabilities{},
	})
	for _, t := range hostTools(b) {
		s.AddTool(t.tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.Params.Arguments
			if len(args) == 0 || string(args) == "null" {
				args = json.RawMessage("{}")
			}
			out, err := t.run(ctx, args)
			if err != nil {
				r := &mcp.CallToolResult{}
				r.SetError(fmt.Errorf("%s: %v", t.tool.Name, err))
				return r, nil
			}
			text, ok := out.(string)
			if !ok {
				j, _ := json.MarshalIndent(out, "", "  ")
				text = string(j)
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
		})
	}
	return s
}

// defTool makes a hostTool. kind is read, change or destructive.
type defTool func(name, title, desc string, schema map[string]any, kind string, run func(context.Context, json.RawMessage) (any, error)) hostTool

// The arguments' schemas.
func argStr(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
func argBool(d string) map[string]any {
	return map[string]any{"type": "boolean", "description": d}
}
func argInt(d string) map[string]any {
	return map[string]any{"type": "integer", "description": d}
}
func argStrs(d string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": d}
}
func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func hostTools(b *uiBackend) []hostTool {
	admin := orchAdmin{b: b, user: true} // the app's backend, with the daemon started when needed
	f, t := false, true
	var def defTool = func(name, title, desc string, schema map[string]any, kind string, run func(context.Context, json.RawMessage) (any, error)) hostTool {
		ann := &mcp.ToolAnnotations{Title: title, OpenWorldHint: &f}
		switch kind {
		case "read":
			ann.ReadOnlyHint, ann.IdempotentHint = true, true
		case "destructive":
			ann.DestructiveHint = &t
		default:
			ann.DestructiveHint = &f
		}
		return hostTool{tool: &mcp.Tool{Name: name, Description: desc, InputSchema: schema, Annotations: ann}, run: run}
	}
	agentArg := obj(map[string]any{"agent": argStr("The agent's address, as agentyard_status gives it: a name, or name@machine.")}, "agent")
	agentOf := func(args json.RawMessage) (string, error) {
		var p struct{ Agent string }
		if err := json.Unmarshal(args, &p); err != nil {
			return "", err
		}
		if p.Agent == "" {
			return "", errors.New("name the agent")
		}
		return p.Agent, nil
	}
	linkArg := func(what string) map[string]any {
		return obj(map[string]any{"from": argStr("An agent's address."), "to": argStr("Another agent's address."), "one_way": argBool(what)}, "from", "to")
	}
	type linkP struct {
		From, To string
		OneWay   bool `json:"one_way"`
	}

	return append([]hostTool{
		def("agentyard_status", "agentyard status",
			"Every agent agentyard runs, on this computer and the machines it's linked to, how many are in each state, and who waits for the user (need_user). Of each: address, kind (project, scratch or orchestrator), state, "+
				"harness, model, isolation, its folder, who it may send tasks to, whether a restart would apply changed settings (stale) "+
				"and why its start failed (start_error). Also the other machines and whether each is linked, the open and recent tasks, and whether delivery is paused.",
			obj(map[string]any{}), "read", func(ctx context.Context, _ json.RawMessage) (any, error) {
				snap := b.Snapshot(ctx)
				if snap.Err != nil && len(snap.Cards) == 0 {
					return nil, snap.Err
				}
				var agents []map[string]any
				summary, need := map[string]int{}, []string{}
				for _, c := range snap.Cards {
					if c.Kind == spec.KindWorker {
						continue
					}
					j, _ := json.Marshal(c)
					var m map[string]any
					_ = json.Unmarshal(j, &m)
					m["may_send_to"] = snap.Peers[c.Address]
					agents = append(agents, m)
					if summary[string(c.State)]++; ui.NeedsYou(c) {
						need = append(need, c.Address)
					}
				}
				machines := []map[string]any{}
				hosts, _ := b.Hosts()
				for _, h := range hosts {
					m := map[string]any{"name": h.Name, "linked": false}
					for _, l := range snap.Links {
						if l.Host == h.Name {
							m["linked"] = l.Up
							if !l.Up && l.LastError != "" {
								m["error"] = l.LastError
							}
						}
					}
					machines = append(machines, m)
				}
				out := map[string]any{"summary": summary, "need_user": need, "agents": agents, "machines": machines, "tasks": snap.Tasks, "daemon_running": snap.Daemon != nil}
				if snap.Paused != nil {
					out["paused"] = snap.Paused
				}
				if len(snap.Warnings) > 0 {
					out["warnings"] = snap.Warnings
				}
				return out, nil
			}),
		def("agentyard_start", "Start an agent",
			"Start an agent, with its harness and session where it left off. A task sent to a stopped agent starts it anyway.",
			agentArg, "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				a, err := agentOf(args)
				if err != nil {
					return nil, err
				}
				did, err := admin.Start(ctx, a)
				return a + ": " + did, err
			}),
		def("agentyard_stop", "Stop an agent",
			"Stop an agent: its harness, and its sandbox if it has one. The task it's working on goes back to its sender.",
			agentArg, "destructive", func(ctx context.Context, args json.RawMessage) (any, error) {
				a, err := agentOf(args)
				if err != nil {
					return nil, err
				}
				return "stopped " + a, admin.Stop(ctx, a)
			}),
		def("agentyard_restart", "Restart an agent",
			"Restart an agent: its harness starts again, continuing its conversation, from its current settings, so a stale agent picks up changed "+
				"settings. When the settings changed what its sandbox is made of, the restart replaces its VM.",
			agentArg, "destructive", func(ctx context.Context, args json.RawMessage) (any, error) {
				a, err := agentOf(args)
				if err != nil {
					return nil, err
				}
				return "restarting " + a, admin.Restart(ctx, a)
			}),
		def("agentyard_send_task", "Send an agent a task",
			"Send an agent a message as a task, as agentyard's Messages does: it starts the agent if it's stopped, and the agent replies "+
				"with a summary, a commit and any deviations. Returns the task; wait_seconds waits that long for the reply (at most 600). "+
				"Otherwise read it later with agentyard_get_task.",
			obj(map[string]any{"to": argStr("The agent's address, as agentyard_status gives it."), "message": argStr("What it should do, said in full."),
				"wait_seconds": map[string]any{"type": "integer", "description": "How long to wait for the reply, in seconds (0 to 600). Default 0: don't wait."}}, "to", "message"),
			"change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct {
					To, Message string
					Wait        int `json:"wait_seconds"`
				}
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				if p.To == "" || strings.TrimSpace(p.Message) == "" {
					return nil, errors.New("give to and message")
				}
				task, err := b.Send(ctx, p.To, p.Message)
				if err != nil {
					return nil, err
				}
				return waitTask(ctx, b, task, min(max(p.Wait, 0), 600))
			}),
		def("agentyard_get_task", "Read a task",
			"A task's status and, once it's done, the reply: its summary and artifacts (files, commit, branch, tests, deviations, breaking). "+
				"wait_seconds waits for it to finish (at most 600).",
			obj(map[string]any{"task_id": argStr("The task's id, like t-12."), "wait_seconds": map[string]any{"type": "integer", "description": "How long to wait for it to finish, in seconds (0 to 600). Default 0."}}, "task_id"),
			"read", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct {
					ID   string `json:"task_id"`
					Wait int    `json:"wait_seconds"`
				}
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				task, err := b.Task(ctx, p.ID)
				if err != nil {
					return nil, err
				}
				return waitTask(ctx, b, task, min(max(p.Wait, 0), 600))
			}),
		def(wire.MethodReadTab, "Read an agent's tab",
			"List an agent's tabs (its own, where its harness runs, and the shells and programs beside it) and read one's output as text: "+
				"its last lines, or with scroll further back. earlier says there's more above: scroll by lines to read it. Default tab: the agent's own.",
			obj(map[string]any{
				"agent":  argStr("The agent's address."),
				"tab":    argStr("The tab to read, by its id or label. Default: the agent's own."),
				"lines":  map[string]any{"type": "integer", "description": "How many lines to read (default 60, at most 400)."},
				"scroll": map[string]any{"type": "integer", "description": "How many lines up from the end to start: 0 (the default) reads the latest output; scroll back by adding lines."},
			}, "agent"),
			"read", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.TabParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				if p.Agent == "" {
					return nil, errors.New("name the agent")
				}
				p.By = ""
				return admin.ReadTab(ctx, p)
			}),
		def(wire.MethodOpenTab, "Open a tab in an agent's session",
			"Open a tab in an agent's session, in its sandbox and folder, as the app's + does: a login shell, or command (a dev server, a watcher, "+
				"a long build). The command runs in the login shell, and the tab first prints it, as `$ npm run dev`, so the user knows what the "+
				"new tab is running: don't add an echo of your own. It starts the agent if it's stopped. Read it with agentyard_read_tab.",
			obj(map[string]any{
				"agent":   argStr("The agent's address."),
				"command": argStrs(`What to run, as argv: ["npm", "run", "dev"]. A shell line: ["sh", "-c", "make 2>&1 | tee build.log"]. Default: a login shell.`),
				"label":   argStr("The tab's name. Default: the command's name, or shell."),
			}, "agent"),
			"change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.TabParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				if p.Agent == "" {
					return nil, errors.New("name the agent")
				}
				p.By = ""
				return admin.OpenTab(ctx, p)
			}),
		def(wire.MethodCloseTab, "Close a tab in an agent's session",
			"Close one of an agent's tabs, ending what runs in it, as the tab's × in the app does. Not the agent's own tab: agentyard_stop stops the agent.",
			obj(map[string]any{"agent": argStr("The agent's address."), "tab": argStr("The tab, by its id or label, as agentyard_read_tab lists them.")}, "agent", "tab"),
			"destructive", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.TabParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				if p.Agent == "" {
					return nil, errors.New("name the agent")
				}
				p.By = ""
				t, err := admin.CloseTab(ctx, p)
				return "closed tab " + t.Label + " in " + p.Agent, err
			}),
		def(wire.MethodAddAgent, "Add an agent",
			wire.AddAgentAbout+"A project's agent starts with its first task; the others start at once.",
			obj(wire.AddAgentArgs()), "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.AddAgentParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				if err := p.Check(); err != nil {
					return nil, err
				}
				addr, err := admin.AddAgent(ctx, p)
				if p.Kind != wire.AddProject {
					return "added " + p.What() + ", " + addr + ": it's starting", err
				}
				return "added " + addr + ": it starts with its first task, or agentyard_start", err
			}),
		def(wire.MethodAddSubagent, "Add a subagent",
			wire.AddSubagentAbout+"The other tools take its address as any agent's: agentyard_get_settings and _set_settings change it, agentyard_start, _stop and _restart run it, and agentyard_remove_agent removes it.",
			obj(withArg(wire.AddSubagentArgs(), "agent", argStr("The agent it's a subagent of.")), "agent", "name", "description"), "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.AddSubagentParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				addr, err := admin.AddSubagent(ctx, p)
				return "added " + addr + ": it starts with its first message", err
			}),
		def(wire.MethodRemoveAgent, "Remove an agent",
			"Take an agent out of agentyard, a project's, a scratch one or an orchestrator: it stops and takes no more tasks, and the terminals open in its session close. Its VM, logins and history are kept, "+
				"so adding it again carries on; purge deletes them too, and can't be undone. Its folder is never touched.",
			obj(map[string]any{"agent": argStr("The agent's address."), "purge": argBool("Also delete its VM, logins and conversation history.")}, "agent"),
			"destructive", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct {
					Agent string
					Purge bool
				}
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				did := "removed " + p.Agent
				if p.Purge {
					did += ", with its VM, logins and history"
				}
				return did, admin.RemoveAgent(ctx, p.Agent, p.Purge)
			}),
		def("agentyard_get_settings", "Get an agent's settings",
			wire.SettingsAbout,
			agentArg, "read", func(ctx context.Context, args json.RawMessage) (any, error) {
				a, err := agentOf(args)
				if err != nil {
					return nil, err
				}
				raw, err := admin.Settings(ctx, a)
				return json.RawMessage(raw), err
			}),
		def("agentyard_set_settings", "Change an agent's settings",
			"Change some of an agent's settings: the keys of agentyard_get_settings's result, with their new values; the rest stay. "+
				"A running agent uses them from its next restart. coordinates, a list, are the agents an orchestrator manages: setting it makes a scratch agent an orchestrator, "+
				"and null makes an orchestrator a scratch agent. How an agent signs in (auth) is chosen in the app only.",
			obj(map[string]any{"agent": argStr("The agent's address."),
				"settings": map[string]any{"type": "object", "description": "The keys to change, as agentyard_get_settings names them, with their new values."}}, "agent", "settings"),
			"change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct {
					Agent    string
					Settings map[string]json.RawMessage
				}
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				if len(p.Settings) == 0 {
					return nil, errors.New("settings is empty: name the keys to change")
				}
				return "changed " + p.Agent + "'s settings: a running agent uses them from its next restart", admin.SetSettings(ctx, p.Agent, p.Settings)
			}),
		def("agentyard_link", "Link two agents",
			"Let from send tasks to to, and to to from unless one_way. A link from an orchestrator makes the project one of its own.",
			linkArg("Only from sends to to."), "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p linkP
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				return "linked " + p.From + " → " + p.To, admin.Link(p.From, p.To, p.OneWay)
			}),
		def("agentyard_unlink", "Unlink two agents",
			"Take back a link: from may no longer send tasks to to, nor to to from unless one_way. Tasks already sent carry on.",
			linkArg("Only from's link to to."), "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p linkP
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				return "unlinked " + p.From + " → " + p.To, admin.Unlink(p.From, p.To, p.OneWay)
			}),
		def("agentyard_pause", "Pause delivery",
			"Hold new tasks until agentyard_resume: one trace (tr-N), or with none all of them. Work already delivered carries on.",
			obj(map[string]any{"trace": argStr("The trace to pause, like tr-3. Default: all delivery.")}), "change",
			func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct{ Trace string }
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				return b.Pause(ctx, p.Trace)
			}),
		def("agentyard_resume", "Resume delivery",
			"Deliver again what agentyard_pause held: one trace, or with none all of them.",
			obj(map[string]any{"trace": argStr("The trace to resume. Default: all delivery.")}), "change",
			func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct{ Trace string }
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				return b.Resume(ctx, p.Trace)
			}),
	}, hostMoreTools(b, admin, def)...)
}

// waitTask polls task until it closes or wait seconds pass.
func waitTask(ctx context.Context, b *uiBackend, task wire.Task, wait int) (wire.Task, error) {
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for taskOpen(task.Status) && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return task, ctx.Err()
		case <-time.After(time.Second):
		}
		t, err := b.Task(ctx, task.TaskID)
		if err != nil {
			return task, err
		}
		task = t
	}
	if taskOpen(task.Status) {
		task.Note = "Still open: agentyard_get_task " + task.TaskID + " (with wait_seconds) reads the reply when it's in."
	}
	return task, nil
}

func taskOpen(status string) bool {
	return status != wire.TaskCompleted && status != wire.TaskCanceled && status != wire.TaskFailed
}

func withArg(args map[string]any, name string, arg any) map[string]any {
	args[name] = arg
	return args
}
