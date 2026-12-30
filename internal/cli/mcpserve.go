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

	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// agentyard mcp is an MCP server on stdio for programs outside agentyard
// (Claude Desktop, an editor, a script) to manage it. It acts as the user,
// as the app and the CLI do, over every agent: it runs the app's own
// backend, so each tool does what the app's button does. Approving an
// orchestrator's held request stays with the user, in the app or the CLI.
// Destructive tools say so (MCP annotations), so a client asks first.

const mcpUsage = `usage: agentyard mcp

An MCP server on stdin and stdout, for programs outside agentyard to
manage it: list, start, stop and restart agents, add and remove
projects and orchestrators, change settings and links, send any agent a
task and read its reply, and open, read and close the tabs of an agent's
session. It acts as you, like the app.

Add it to an MCP client as the command "agentyard" with the argument
"mcp". For Claude Code: claude mcp add agentyard -- agentyard mcp
`

func runMCP(ctx context.Context, args []string, env Env) int {
	if len(args) > 0 {
		fmt.Fprint(env.Stderr, mcpUsage)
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

func hostTools(b *uiBackend) []hostTool {
	admin := orchAdmin{b: b} // the app's backend, with the daemon started when needed
	f, t := false, true
	def := func(name, title, desc string, schema map[string]any, kind string, run func(context.Context, json.RawMessage) (any, error)) hostTool {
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
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	boolean := func(d string) map[string]any { return map[string]any{"type": "boolean", "description": d} }
	strs := func(d string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": d}
	}
	obj := func(props map[string]any, required ...string) map[string]any {
		s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	agentArg := obj(map[string]any{"agent": str("The agent's address, as agentyard_status gives it: a name, or name@machine.")}, "agent")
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
		return obj(map[string]any{"from": str("An agent's address."), "to": str("Another agent's address."), "one_way": boolean(what)}, "from", "to")
	}
	type linkP struct {
		From, To string
		OneWay   bool `json:"one_way"`
	}

	return []hostTool{
		def("agentyard_status", "agentyard status",
			"Every agent agentyard runs, on this computer and the machines it's linked to: address, kind (project, scratch or orchestrator), state, "+
				"harness, model, isolation, its folder, who it may send tasks to, whether a restart would apply changed settings (stale) "+
				"and why its start failed (start_error). Also the open and recent tasks, and whether delivery is paused.",
			obj(map[string]any{}), "read", func(ctx context.Context, _ json.RawMessage) (any, error) {
				snap := b.Snapshot(ctx)
				if snap.Err != nil && len(snap.Cards) == 0 {
					return nil, snap.Err
				}
				var agents []map[string]any
				for _, c := range snap.Cards {
					if c.Kind == spec.KindWorker {
						continue
					}
					j, _ := json.Marshal(c)
					var m map[string]any
					_ = json.Unmarshal(j, &m)
					m["may_send_to"] = snap.Peers[c.Address]
					agents = append(agents, m)
				}
				out := map[string]any{"agents": agents, "tasks": snap.Tasks, "daemon_running": snap.Daemon != nil}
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
			obj(map[string]any{"to": str("The agent's address, as agentyard_status gives it."), "message": str("What it should do, said in full."),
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
			obj(map[string]any{"task_id": str("The task's id, like t-12."), "wait_seconds": map[string]any{"type": "integer", "description": "How long to wait for it to finish, in seconds (0 to 600). Default 0."}}, "task_id"),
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
				"agent":  str("The agent's address."),
				"tab":    str("The tab to read, by its id or label. Default: the agent's own."),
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
				"agent":   str("The agent's address."),
				"command": strs(`What to run, as argv: ["npm", "run", "dev"]. A shell line: ["sh", "-c", "make 2>&1 | tee build.log"]. Default: a login shell.`),
				"label":   str("The tab's name. Default: the command's name, or shell."),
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
			obj(map[string]any{"agent": str("The agent's address."), "tab": str("The tab, by its id or label, as agentyard_read_tab lists them.")}, "agent", "tab"),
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
		def("agentyard_add_project", "Add a project",
			"Add a folder as a project with its own agent, as the app's Add a project does: on this computer, or on host (a machine "+
				"agentyard_status lists). Its agent starts with its first task.",
			obj(map[string]any{
				"path":        str("The folder: absolute, or starting with ~/."),
				"name":        str("Its agent's name ([a-z0-9-], unique). Default: the folder's name."),
				"host":        str("Another machine to add it on. Default: this computer."),
				"description": str("What the project is, in a line, for the other agents."),
				"harness":     str(harnessList("(the default)") + "."),
				"model":       str("The model. Default: the harness's."),
				"isolation":   str("vm, gvisor, container or none (runs as the user, with their files). Default: the machine's best sandbox."),
				"toolchains":  strs("Toolchains its sandbox gets: go, node, python, rust, ruby, java, cmake. Default: what the folder's files call for."),
			}, "path"), "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.AddProjectParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				addr, err := admin.AddProject(ctx, p)
				return "added " + addr + ": it starts with its first task, or agentyard_start", err
			}),
		def("agentyard_add_orchestrator", "Add an orchestrator",
			"Add an orchestrator: an agent with no project of its own that plans across the projects it coordinates, sends their agents "+
				"tasks and may start, stop and restart them. It always runs in a sandbox.",
			obj(map[string]any{
				"name":        str("Its name ([a-z0-9-], unique). Default: lead."),
				"coordinates": strs("The projects it coordinates, by address. Default: none yet."),
				"description": str("What it's for, in a line."),
				"harness":     str(harnessList("(the default)") + "."),
				"model":       str("The model. Default: the harness's."),
				"isolation":   str("vm, gvisor or container. Default: the machine's best sandbox."),
			}), "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct {
					Name, Description, Harness, Model, Isolation string
					Coordinates                                  []string
				}
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				if p.Name == "" {
					p.Name = "lead"
				}
				err := b.AddOrchestrator(ctx, ui.OrchestratorRequest{Name: p.Name, Description: p.Description, Coordinates: p.Coordinates,
					Harness: p.Harness, Model: p.Model, Isolation: p.Isolation})
				return "added orchestrator " + p.Name, err
			}),
		def("agentyard_add_scratch", "Add a scratch agent",
			"Add a scratch agent: one with no project folder, for a question or an experiment. It works in its own sandbox, always, and manages no other agent.",
			obj(map[string]any{
				"name":        str("Its name ([a-z0-9-], unique)."),
				"description": str("What it's for, in a line."),
				"harness":     str(harnessList("(the default)") + "."),
				"model":       str("The model. Default: the harness's."),
				"isolation":   str("vm, gvisor or container. Default: the machine's best sandbox."),
			}, "name"), "change", func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct{ Name, Description, Harness, Model, Isolation string }
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				err := b.AddOrchestrator(ctx, ui.OrchestratorRequest{Scratch: true, Name: p.Name, Description: p.Description, Harness: p.Harness, Model: p.Model, Isolation: p.Isolation})
				return "added scratch agent " + p.Name, err
			}),
		def("agentyard_remove_project", "Remove a project",
			"Take a project, a scratch agent or an orchestrator out of agentyard: its agent stops and takes no more tasks, and the terminals open in its session close. Its VM, logins and history are kept, "+
				"so adding it again carries on; purge deletes them too, and can't be undone. Its folder is never touched.",
			obj(map[string]any{"agent": str("The agent's address."), "purge": boolean("Also delete its VM, logins and conversation history.")}, "agent"),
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
				return did, admin.RemoveProject(ctx, p.Agent, p.Purge)
			}),
		def("agentyard_get_settings", "Get an agent's settings",
			"An agent's settings, as the app's settings sheet shows them: description, harness, model, isolation, lifecycle, inbound, "+
				"approval_required, toolchains, egress, reads and the rest. agentyard_set_settings takes the same keys.",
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
				"A running agent uses them from its next restart. Logins (auth, api_key) are changed in the app only.",
			obj(map[string]any{"agent": str("The agent's address."),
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
			obj(map[string]any{"trace": str("The trace to pause, like tr-3. Default: all delivery.")}), "change",
			func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct{ Trace string }
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				return b.Pause(ctx, p.Trace)
			}),
		def("agentyard_resume", "Resume delivery",
			"Deliver again what agentyard_pause held: one trace, or with none all of them.",
			obj(map[string]any{"trace": str("The trace to resume. Default: all delivery.")}), "change",
			func(ctx context.Context, args json.RawMessage) (any, error) {
				var p struct{ Trace string }
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				return b.Resume(ctx, p.Trace)
			}),
	}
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
