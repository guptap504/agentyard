package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/wire"
)

// MCPOptions is one `agentyard guest mcp` run.
type MCPOptions struct {
	In      io.ReadCloser  // MCP stdio from the harness
	Out     io.WriteCloser // and to it
	Log     io.Writer      // diagnostics (stderr, which a harness may keep in its own log). nil = discard
	Getenv  func(string) string
	Version string
	// Role is --role: RoleOrchestrator adds the agentyard_* tools.
	Role string
	// HelloTimeout bounds connecting to the broker (default 3 s).
	HelloTimeout time.Duration
}

// ServeMCP runs the stdio MCP server until In closes or ctx ends. It keeps no
// state: every tool call is forwarded to the broker over the agent socket,
// on one connection dialled when first needed and redialled after a failure.
func ServeMCP(ctx context.Context, o MCPOptions) error {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	if o.HelloTimeout <= 0 {
		o.HelloTimeout = 3 * time.Second
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	b := &bridge{
		sock:    envOr(o.Getenv, "AGENTYARD_SOCK", DefaultSock),
		hint:    o.Getenv("AGENTYARD_AGENT"),
		harness: o.Getenv("AGENTYARD_HARNESS"),
		role:    o.Role,
		hello:   o.HelloTimeout,
		log:     log.New(o.Log, "agentyard guest mcp: ", log.LstdFlags|log.Lmicroseconds),
	}
	defer b.close()
	if err := plugins.UseStarted(envOr(o.Getenv, "AGENTYARD_STATE", DefaultState)); err != nil {
		b.log.Printf("the plugin its agent was started with, so the one agentyard comes with is used: %v", err)
	}
	s := NewMCPServer(b, o.Version)
	err := s.Run(ctx, &mcp.IOTransport{Reader: o.In, Writer: o.Out})
	b.inflight.Wait() // let cancelled calls tell the broker before we go
	if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// NewMCPServer is the MCP server with the six a2a tools (and for an
// orchestrator the agentyard_* ones), forwarding to b.
func NewMCPServer(b *bridge, version string) *mcp.Server {
	instr, defs := instructions, tools()
	if a := b.adapter(); a != nil {
		hc := a.Context()
		if hc.MCPInstructions != "" {
			instr = hc.MCPInstructions
		}
		if hc.Tools != nil {
			defs = adaptTools(hc.Tools, defs)
		}
	}
	if b.role == RoleOrchestrator {
		defs = append(defs, adminTools()...)
		instr += ` As an orchestrator you also manage agentyard with the agentyard_* tools: seeing how your agents are doing (agentyard_status, agentyard_inspect), starting, stopping and restarting yourself and the projects you coordinate, their tabs, adding and removing agents (in a folder or with none) and subagents, their settings and links, what each machine has, and pausing delivery. Give each a reason.`
	} else {
		sub := strings.Contains(b.hint, "/")
		defs = append(defs, selfTools(sub)...)
		instr += ` The agentyard_* tools manage your own agent: restart or stop yourself, and open, read and close the tabs of your session (a dev server, a watcher, a long build). Give each a reason.`
		if !sub {
			instr += ` You may also have subagents, agents of your own that work beside you and keep their conversations: add one yourself (agentyard_add_subagent), give it work with a2a_send_task, and see, change, stop and remove it with the other tools.`
		}
	}
	defs, instr = append(defs, canvasTools()...), instr+canvasInstructions
	defs = append(defs, filesTools()...) // the brief of one that isn't alone tells of them
	defs, instr = append(defs, resultTools()...), instr+resultInstructions
	defs, instr = append(defs, browserTools()...), instr+browserInstructions
	defs, instr = append(defs, connectorTools()...), instr+connectorInstructions
	defs, instr = append(defs, pluginTools()...), instr+pluginInstructions
	s := mcp.NewServer(&mcp.Implementation{Name: "agentyard", Title: "agentyard", Version: version}, &mcp.ServerOptions{
		Instructions: instr,
		Capabilities: &mcp.ServerCapabilities{}, // tools only (inferred); no logging
	})
	for _, td := range defs {
		b.tools = append(b.tools, td.tool.Name)
		s.AddTool(td.tool, b.handler(td))
	}
	s.AddReceivingMiddleware(b.watch)
	return s
}

// ToolNames are the names of the tools an agent has, for the broker to tell
// whether a session's are older.
func ToolNames(orchestrator, sub bool) []string {
	defs := tools()
	if orchestrator {
		defs = append(defs, adminTools()...)
	} else {
		defs = append(defs, selfTools(sub)...)
	}
	defs = slices.Concat(defs, canvasTools(), filesTools(), resultTools(), browserTools(), connectorTools(), pluginTools())
	out := make([]string, len(defs))
	for i, d := range defs {
		out[i] = d.tool.Name
	}
	return out
}

// watch tells the broker of each call that failed, for the user's log: also
// one it never got, such as of a tool that doesn't exist.
func (b *bridge) watch(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		call, ok := req.GetParams().(*mcp.CallToolParamsRaw)
		if !ok || ctx.Err() != nil {
			return res, err
		}
		p := wire.ToolFailedParams{Tool: call.Name}
		r, _ := res.(*mcp.CallToolResult)
		switch {
		case err != nil:
			p.Error = err.Error()
		case r != nil && r.IsError:
			if e := r.GetError(); e != nil {
				p.Error = e.Error()
				_, p.Answered = errors.AsType[*answered](e)
			}
		default:
			return res, err
		}
		b.inflight.Go(func() {
			c, _, err := b.get(context.WithoutCancel(ctx))
			if err != nil {
				return
			}
			if n, err := wire.NewNotification(wire.MethodToolFailed, p); err == nil {
				_ = c.w.Send(n)
			}
		})
		return res, err
	}
}

// answered is an error the broker answered with.
type answered struct{ error }

// bridge forwards tool calls to the broker. The connection is a cache, not
// state: losing it loses nothing but the calls in flight.
type bridge struct {
	sock, hint string
	harness    string // AGENTYARD_HARNESS: "" (the default harness) or another
	role       string // --role: "" or RoleOrchestrator
	hello      time.Duration
	log        *log.Logger
	tools      []string // the names of those it offers

	mu       sync.Mutex
	cur      *conn
	inflight sync.WaitGroup
}

// adapter is its agent's harness (nil: one this agentyard doesn't know).
func (b *bridge) adapter() harness.Adapter {
	if b.harness == "" {
		return harness.Default()
	}
	a, _ := harness.Get(b.harness)
	return a
}

func (b *bridge) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cur != nil {
		b.cur.close()
	}
}

// get returns a live connection, dialling if there's none or it died.
// fresh reports whether it was just dialled.
func (b *bridge) get(ctx context.Context) (c *conn, fresh bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cur != nil && b.cur.alive() {
		return b.cur, false, nil
	}
	if b.cur != nil {
		b.log.Printf("broker connection lost: %v", b.cur.err)
		b.cur = nil
	}
	dctx, cancel := context.WithTimeout(ctx, b.hello)
	defer cancel()
	c, err = dial(dctx, b.sock, wire.RoleMCP, b.hint, b.tools...)
	if err != nil {
		return nil, false, err
	}
	b.log.Printf("connected to the broker at %s as %s", b.sock, c.agent)
	b.cur = c
	return c, true, nil
}

// forward sends one call and waits for the answer. A write that fails on a
// connection that looked alive is retried once on a fresh one, since
// nothing was sent.
func (b *bridge) forward(ctx context.Context, method string, params any, progress func(wire.ProgressParams)) (json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		c, fresh, err := b.get(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &errNotSent{err}
		}
		raw, err := c.call(ctx, method, params, progress)
		var ns *errNotSent
		if errors.As(err, &ns) && !fresh && attempt == 0 {
			continue
		}
		return raw, err
	}
}

func (b *bridge) handler(td toolDef) mcp.ToolHandler {
	name := td.tool.Name
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		b.inflight.Add(1)
		defer b.inflight.Done()
		toolUseID := callID(req.Params.GetMeta())
		params, err := td.params(req.Params.Arguments, toolUseID)
		if err != nil {
			return toolError("%s: %v", name, err), nil
		}
		if td.local != nil {
			out, err := td.local(ctx, params)
			if err != nil {
				return toolError("%v", err), nil
			}
			var text strings.Builder
			e := json.NewEncoder(&text)
			e.SetEscapeHTML(false)
			if err := e.Encode(out); err != nil {
				return toolError("%s: %v", name, err), nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.TrimSpace(text.String())}}}, nil
		}
		token := req.Params.GetProgressToken()
		var (
			pmu    sync.Mutex
			taskID string
			last   float64
		)
		progress := func(p wire.ProgressParams) {
			pmu.Lock()
			if p.TaskID != "" {
				taskID = p.TaskID
			}
			if p.Progress <= last { // MCP progress must increase
				p.Progress = last + 1
			}
			last = p.Progress
			pmu.Unlock()
			if token == nil || req.Session == nil {
				return // the client didn't ask for progress
			}
			np := &mcp.ProgressNotificationParams{ProgressToken: token, Progress: p.Progress, Message: p.Message}
			if p.Total > 0 {
				np.Total = p.Total
			}
			if err := req.Session.NotifyProgress(ctx, np); err != nil {
				b.log.Printf("%s: relaying progress: %v", name, err)
			}
		}
		start := time.Now()
		if td.first != nil {
			send := func(method string, params any) (json.RawMessage, error) { return b.forward(ctx, method, params, nil) }
			params, err = td.first(params, send)
		}
		var raw json.RawMessage
		if err == nil {
			raw, err = b.forward(ctx, name, params, progress)
		}
		pmu.Lock()
		id := taskID
		pmu.Unlock()
		var (
			we   *wire.Error
			ns   *errNotSent
			lost *errLost
		)
		switch {
		case err == nil && td.result != nil:
			return td.result(raw), nil
		case err == nil:
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil
		case ctx.Err() != nil:
			// The client cancelled (Esc, Ctrl-C, TaskStop, stdin closed): the
			// broker has been told; the task itself goes on.
			b.log.Printf("%s cancelled by the client after %s", name, time.Since(start).Round(time.Millisecond))
			return nil, ctx.Err()
		case errors.As(err, &we):
			if we.Code == wire.CodeToolError {
				r := &mcp.CallToolResult{}
				r.SetError(&answered{errors.New(we.Message)})
				return r, nil
			}
			return toolError("agentyard broker error (%d): %s", we.Code, we.Message), nil
		case errors.As(err, &ns):
			b.log.Printf("%s: broker unreachable: %v", name, ns.err)
			return toolError("agentyard broker unreachable (%s: %v). Nothing was sent. The host side is down or restarting: retry in a few seconds.", b.sock, ns.err), nil
		case errors.As(err, &lost):
			b.log.Printf("%s: lost the broker after %s: %v", name, lost.after.Round(time.Millisecond), lost.err)
			return toolError("Lost the connection to the agentyard broker %s into this call (%v), so its outcome is unknown. The host may be restarting. %s",
				roughly(lost.after), lost.err, td.lost(id)), nil
		default:
			return toolError("%s: %v", name, err), nil
		}
	}
}

func toolError(format string, args ...any) *mcp.CallToolResult {
	r := &mcp.CallToolResult{}
	r.SetError(fmt.Errorf(format, args...))
	return r
}

// roughly is a duration for the model to read: 500ms, 3s, 2m14s.
func roughly(d time.Duration) time.Duration {
	if d < time.Second {
		return d.Round(100 * time.Millisecond)
	}
	return d.Round(time.Second)
}

// callID is the harness's id for a tool call, from its _meta, which the
// broker logs in the audit trail, tying a task to the transcript: a
// harness's tool-use id (Context.ToolUseMeta), or else the conversation
// of one that sends none (Context.Meta, as IDPrefix + the id).
func callID(meta map[string]any) string {
	for _, a := range harness.All() {
		if k := a.Context().ToolUseMeta; k != "" {
			if id, _ := meta[k].(string); id != "" {
				return id
			}
		}
	}
	for _, a := range harness.All() {
		if c := a.Context(); c.Meta != "" {
			if conv, _ := meta[c.Meta].(string); conv != "" {
				return c.IDPrefix + conv
			}
		}
	}
	return ""
}

// adaptTools gives each tool's description and schema in a harness's
// terms (Context.Tools).
func adaptTools(f func(name, desc string, schema []byte) (string, []byte), defs []toolDef) []toolDef {
	for i := range defs {
		t := *defs[i].tool
		b, err := json.Marshal(t.InputSchema)
		d, nb := f(t.Name, t.Description, b)
		t.Description = d
		if err == nil {
			var schema map[string]any
			if json.Unmarshal(nb, &schema) == nil {
				t.InputSchema = schema
			}
		}
		defs[i].tool = &t
	}
	return defs
}
