package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/smolmesh/smolmesh/internal/buildid"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/smolmesh/smolmesh/internal/audit"
	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/daemon"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/rexattach"
	"github.com/smolmesh/smolmesh/internal/spec"
	"github.com/smolmesh/smolmesh/internal/tui"
)

// runUI is `smolmesh ui`: the terminal dashboard.
func runUI(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("ui", "ui", env)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("ui takes no arguments")
	}
	if _, _, ok := env.terminal(); !ok {
		return errors.New("ui needs a terminal (smolmesh list --json and smolmesh events --json are for scripts)")
	}
	b := newUIBackend(env)
	defer b.close()
	return tui.Run(ctx, b)
}

// uiBackend is tui.Backend over what the commands use. Its env writes
// nowhere: what the commands would print, the UI says itself.
type uiBackend struct {
	env Env

	mu      sync.Mutex
	db      *audit.Log
	printer *logPrinter
	offline map[string]registry.Live // the last offline read, and when
	offAt   time.Time
	// For Look, from the last snapshot: each agent's spec, and the
	// daemon's Rex server.
	specs      map[string]*spec.Spec
	daemonRex  string
	defaultRex string // the default Rex server's address, once asked
	// build is the smolmesh build the daemon should be (buildid.ID; the
	// GUI, which isn't smolmesh itself, passes the one it ships with).
	build string
}

var _ tui.Backend = (*uiBackend)(nil)

func newUIBackend(env Env) *uiBackend {
	env.Stdout, env.Stderr = io.Discard, io.Discard
	env.IsTTY, env.ErrTTY = false, false
	if env.Dial == nil {
		env.Dial = func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	}
	return &uiBackend{env: env, printer: newLogPrinter(io.Discard, time.Local, false, time.Now()), build: buildid.ID()}
}

func (b *uiBackend) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.db != nil {
		b.db.Close()
	}
}

func (b *uiBackend) meshFile() string { return config.MeshFile(b.env.dir()) }

// offlineEvery is how often, without a daemon, smolvm is asked which VMs
// run (each ask runs smolvm).
const offlineEvery = 5 * time.Second

func (b *uiBackend) Snapshot(ctx context.Context) tui.Snapshot {
	env := b.env
	s := tui.Snapshot{
		At:       time.Now(),
		MeshFile: config.AbbrevPath(b.meshFile(), env.UserHome),
		Home:     config.AbbrevPath(env.dir(), env.UserHome),
		Peers:    map[string][]string{},
	}
	m, err := config.LoadMesh(b.meshFile(), env.UserHome)
	if err != nil {
		s.Err = err
		return s
	}
	s.Warnings = append(s.Warnings, m.Warnings...)
	specs, err := spec.ResolveAll(m)
	if err != nil {
		s.Err = err
		return s
	}
	bySpec := map[string]*spec.Spec{}
	for _, sp := range specs {
		s.Warnings = append(s.Warnings, sp.Warnings...)
		s.Peers[sp.Address()] = sp.Peers
		bySpec[sp.Address()] = sp
	}
	b.mu.Lock()
	b.specs = bySpec
	b.mu.Unlock()
	src, err := env.Dial(ctx, env.dir())
	var live map[string]registry.Live
	switch {
	case errors.Is(err, registry.ErrNoDaemon):
		b.mu.Lock()
		if b.offline == nil || time.Since(b.offAt) > offlineEvery {
			b.offline, b.offAt = env.offlineLive(ctx, specs), time.Now()
		}
		live = b.offline
		b.mu.Unlock()
	case err != nil:
		s.Err = err
	default:
		b.mu.Lock()
		b.offline = nil
		b.mu.Unlock()
		if st, ok := src.(statuser); ok {
			status, err := st.Status(ctx)
			if err != nil {
				s.Err = err
				break
			}
			live = status.Live
			s.Daemon, s.Tasks, s.Paused, s.Links, s.Git = status.Daemon, status.Tasks, status.Paused, status.Links, status.GitGuard
			if s.Daemon == nil { // an older daemon: it runs, details unknown
				s.Daemon = &control.DaemonInfo{}
			}
			s.DaemonOlder = s.Daemon.Older(b.build)
		} else if live, err = src.Live(ctx); err != nil {
			s.Err = err
		}
	}
	s.Live = live
	s.Cards = registry.Build(specs, live, env.UserHome)
	b.mu.Lock()
	b.daemonRex = ""
	if s.Daemon != nil {
		b.daemonRex = s.Daemon.Rex
	}
	b.mu.Unlock()
	return s
}

func (b *uiBackend) Events(ctx context.Context) (<-chan progress.Event, error) {
	src, err := b.env.Dial(ctx, b.env.dir())
	if err != nil {
		return nil, err
	}
	st, err := subscribe(ctx, src, nil)
	if err != nil {
		return nil, err
	}
	go func() { <-ctx.Done(); st.Close() }()
	return st.C, nil
}

func (b *uiBackend) Log(ctx context.Context, after int64, limit int) ([]tui.LogLine, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.db == nil {
		path := daemon.AuditFile(b.env.dir())
		if _, err := os.Stat(path); err != nil {
			return nil, nil // no log yet
		}
		db, err := audit.Open(path)
		if err != nil {
			return nil, err
		}
		b.db = db
	}
	es, err := b.db.Query(ctx, audit.Filter{After: after})
	if err != nil {
		return nil, err
	}
	out := make([]tui.LogLine, 0, len(es))
	for i, e := range es {
		b.printer.see(e) // every entry: later sentences need the task creation times
		if limit > 0 && i < len(es)-limit {
			continue
		}
		what, _ := b.printer.sentence(e)
		out = append(out, tui.LogLine{ID: e.ID, At: e.At, Kind: e.Kind, Agent: e.Agent, Task: e.Task, Trace: e.Trace, Who: b.printer.whoOf(e), What: what})
	}
	return out, nil
}

func (b *uiBackend) lc(ctx context.Context) (lifecycler, registry.Source, error) {
	return b.env.daemon(ctx)
}

func (b *uiBackend) Start(ctx context.Context, agents []string) (map[string]string, error) {
	lc, _, err := b.lc(ctx)
	if err != nil {
		return nil, err
	}
	return lc.Up(ctx, agents)
}

func (b *uiBackend) Stop(ctx context.Context, agent string) error {
	lc, _, err := b.lc(ctx)
	if err != nil {
		return err
	}
	return lc.Stop(ctx, agent)
}

func (b *uiBackend) Restart(ctx context.Context, agent string) error {
	lc, _, err := b.lc(ctx)
	if err != nil {
		return err
	}
	return lc.Restart(ctx, agent)
}

func (b *uiBackend) ShowInRex(ctx context.Context, agent string) (string, error) {
	lc, _, err := b.lc(ctx)
	if err != nil {
		return "", err
	}
	res, err := lc.Open(ctx, agent)
	if err != nil {
		return "", err
	}
	switch {
	case res.RemoteHost != "":
		return remoteRexHint(agent, res), nil
	case res.RexServer != "":
		return rexVMAttach(b.env, agent, res.Session, res.RexServer), nil
	}
	if focused, hint := focusInRex(ctx, b.env, res.Session, res.SessionID, ""); !focused && hint != "" {
		return hint, nil
	}
	return agent + " shown in Rex.app (session " + res.Session + ")", nil
}

func (b *uiBackend) Down(ctx context.Context) error {
	src, err := b.env.Dial(ctx, b.env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return nil // nothing runs
	}
	if err != nil {
		return err
	}
	lc, ok := src.(lifecycler)
	if !ok {
		return errors.New("this daemon can't stop agents")
	}
	_, err = lc.Down(ctx)
	return err
}

func (b *uiBackend) AttachCommand(req tui.AttachRequest) (*exec.Cmd, func() tui.Spot) {
	exe, err := os.Executable()
	if err != nil {
		exe = "smolmesh"
	}
	var args []string
	if b.env.RexServer != "" {
		args = append(args, "-S", b.env.RexServer)
	}
	args = append(args, "attach")
	switch {
	case req.Shell:
		args = append(args, "--shell")
	case req.Window != "":
		args = append(args, "--window", req.Window)
	}
	// Where the user left: they may switch agents and windows while
	// attached, and the dashboard follows them back.
	report := ""
	if f, err := os.CreateTemp("", "smolmesh-attach-*.json"); err == nil {
		report = f.Name()
		f.Close()
		os.Remove(report) // attach writes it; none means it ended early
		args = append(args, "--report", report)
	}
	args = append(args, req.Agent)
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "SMOLMESH_HOME="+b.env.dir())
	return cmd, func() tui.Spot { return readReport(report) }
}

// readReport reads (and removes) where attach left the user.
func readReport(path string) tui.Spot {
	if path == "" {
		return tui.Spot{}
	}
	defer os.Remove(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return tui.Spot{}
	}
	var r struct{ Agent, Window string }
	if json.Unmarshal(data, &r) != nil {
		return tui.Spot{}
	}
	return tui.Spot{Agent: r.Agent, Window: r.Window}
}

// Look reads the agent's windows from its Rex server, and the end of one,
// without starting or attaching to anything.
func (b *uiBackend) Look(ctx context.Context, agent, window string, lines int) (tui.Look, error) {
	b.mu.Lock()
	sp, daemonRex := b.specs[agent], b.daemonRex
	b.mu.Unlock()
	if sp == nil {
		return tui.Look{}, fmt.Errorf("%s isn't in the mesh", agent)
	}
	if sp.Host != "" {
		return tui.Look{}, fmt.Errorf("%s runs on %s: its windows are there", agent, sp.Host)
	}
	server, err := b.sessionServer(ctx, sp, daemonRex)
	if err != nil {
		return tui.Look{}, err
	}
	look := b.env.Look
	if look == nil {
		look = rexattach.Look
	}
	p, err := look(ctx, rexattach.LookOptions{Addr: server, Session: sp.RexSession(), Window: window, Lines: lines, Version: Version})
	if err != nil {
		return tui.Look{}, err
	}
	out := tui.Look{Window: p.Window, Lines: p.Lines}
	for _, w := range p.Windows {
		out.Windows = append(out.Windows, tui.Window{ID: w.ID, Label: w.Label, Active: w.Active})
	}
	return out, nil
}

// sessionServer is the Rex server an agent's session is on: its VM's
// under rex: vm, else the daemon's (or this run's, or the default one).
func (b *uiBackend) sessionServer(ctx context.Context, sp *spec.Spec, daemonRex string) (string, error) {
	if sp.RexInVM() {
		return spec.RexServerAddr(b.env.dir(), sp.Name), nil
	}
	if daemonRex != "" {
		return daemonRex, nil
	}
	if s := b.env.rexServer(); s != "" {
		return s, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.defaultRex == "" {
		s, err := defaultRexServer(ctx)
		if err != nil {
			return "", err
		}
		b.defaultRex = s
	}
	return b.defaultRex, nil
}

func (b *uiBackend) src(ctx context.Context) (registry.Source, error) {
	src, err := b.env.Dial(ctx, b.env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return nil, errors.New("the daemon isn't running: starting an agent starts it (or smolmesh up)")
	}
	return src, err
}

func (b *uiBackend) Accept(ctx context.Context, task string) error {
	return b.hand(ctx, func(c controller) error { return c.Accept(ctx, task) })
}

func (b *uiBackend) Approve(ctx context.Context, task string) error {
	return b.hand(ctx, func(c controller) error { return c.Approve(ctx, task) })
}

func (b *uiBackend) Deny(ctx context.Context, task string) error {
	return b.hand(ctx, func(c controller) error { return c.Deny(ctx, task) })
}

func (b *uiBackend) hand(ctx context.Context, fn func(controller) error) error {
	src, err := b.src(ctx)
	if err != nil {
		return err
	}
	c, ok := src.(controller)
	if !ok {
		return errors.New("this daemon can't hand over tasks")
	}
	return fn(c)
}

func (b *uiBackend) Defer(ctx context.Context, task string) error {
	src, err := b.src(ctx)
	if err != nil {
		return err
	}
	d, ok := src.(deferrer)
	if !ok {
		return errors.New("this daemon can't defer tasks")
	}
	return d.Defer(ctx, task)
}

func (b *uiBackend) emergency(ctx context.Context, fn func(emergency) ([]string, error)) ([]string, error) {
	src, err := b.src(ctx)
	if err != nil {
		return nil, err
	}
	e, ok := src.(emergency)
	if !ok {
		return nil, errors.New("this daemon has no emergency stops")
	}
	return fn(e)
}

func (b *uiBackend) Pause(ctx context.Context, trace string) ([]string, error) {
	return b.emergency(ctx, func(e emergency) ([]string, error) { return e.Pause(ctx, trace) })
}

func (b *uiBackend) Resume(ctx context.Context, trace string) ([]string, error) {
	return b.emergency(ctx, func(e emergency) ([]string, error) { return e.Resume(ctx, trace) })
}

func (b *uiBackend) Kill(ctx context.Context, trace string) ([]string, error) {
	return b.emergency(ctx, func(e emergency) ([]string, error) { return e.Kill(ctx, trace) })
}

func (b *uiBackend) PlanAdd(ctx context.Context, req tui.AddRequest) (tui.AddPlan, error) {
	p, err := b.env.planAdd(addRequest{Path: req.Path, Name: req.Name, Harness: req.Harness, Model: req.Model, Peers: req.Peers, NoDetect: !req.Detect})
	if err != nil {
		return tui.AddPlan{}, err
	}
	out := tui.AddPlan{Request: req, Dir: p.Dir, Name: p.Name, Already: p.Already, Init: p.Entry.Init, Egress: p.Entry.Egress, Opaque: p}
	if p.Already != "" {
		return out, nil
	}
	switch tp := p.Tool; {
	case !req.Detect:
		out.Skipped = "not detected (you chose skip)"
	case tp == nil:
		out.Skipped = "not detected: the folder's .smolmesh.yaml couldn't be read"
	case tp.Skipped != "":
		out.Skipped = tp.Skipped
	default:
		for _, f := range tp.Proposal.Findings {
			out.Found = append(out.Found, f.Title)
		}
		for _, f := range tp.Covered {
			out.Found = append(out.Found, f.Title+" (already installed)")
		}
		if !tp.ImageOK && tp.changed() {
			out.Note = "The detected install commands are for debian:trixie and this project's image is " + tp.Image + ", so none are written: add them under Setup."
		}
	}
	if rs, err := config.LoadRepoSpec(p.Dir, b.env.UserHome); err == nil && rs != nil {
		out.Note = strings.TrimSpace(out.Note + " The folder's own " + rs.File + " applies too; settings here override it.")
	}
	out.YAML, err = config.EntryText(b.env.UserHome, p.Name, p.Dir, p.Entry)
	return out, err
}

func (b *uiBackend) Add(ctx context.Context, plan tui.AddPlan) error {
	p, ok := plan.Opaque.(addPlan)
	if !ok {
		return errors.New("that add wasn't planned here")
	}
	_, err := b.env.applyAdd(p)
	return err
}

func (b *uiBackend) Settings(agent string) (tui.Settings, error) {
	f, err := config.ProjectEntry(b.meshFile(), b.env.UserHome, agent)
	if err != nil {
		return tui.Settings{}, err
	}
	s := tui.Settings{
		Harness: f.Harness, Model: f.Model, Description: f.Description, Lifecycle: f.Lifecycle,
		Inbound: f.Inbound, IdleTimeout: f.IdleTimeout, Egress: f.Egress, Init: f.Init, Remote: f.Host != "",
	}
	if f.ApprovalRequired != nil {
		s.Approval = strconv.FormatBool(*f.ApprovalRequired)
	}
	if f.CPUs > 0 {
		s.CPUs = strconv.Itoa(f.CPUs)
	}
	if f.Memory > 0 {
		s.Memory = strconv.Itoa(f.Memory)
	}
	s.Reads, s.Ports, s.Instructions = f.Reads, f.Ports, f.Instructions
	if f.Permissions != nil {
		s.Permissions, s.Allow = f.Permissions.Mode, f.Permissions.Allow
	}
	for _, name := range slices.Sorted(maps.Keys(f.MCP)) {
		m := f.MCP[name]
		s.MCP = append(s.MCP, tui.MCPServer{Name: name, Command: m.Command, URL: m.URL, Env: m.Env})
	}
	return s, nil
}

func (b *uiBackend) SaveSettings(agent string, s tui.Settings) error {
	num := func(key, v string) (*int, error) {
		if v == "" {
			return new(int), nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%s: %q isn't a whole number", key, v)
		}
		return &n, nil
	}
	cpus, err := num("CPUs", s.CPUs)
	if err != nil {
		return err
	}
	mem, err := num("Memory", strings.TrimSuffix(strings.ToLower(s.Memory), "mib"))
	if err != nil {
		return err
	}
	egress, init := s.Egress, s.Init
	u := config.ProjectUpdate{
		Harness: &s.Harness, Model: &s.Model, Description: &s.Description, Lifecycle: &s.Lifecycle,
		Inbound: &s.Inbound, IdleTimeout: &s.IdleTimeout, CPUs: cpus, Memory: mem, Egress: &egress, Init: &init,
	}
	reads, ports, instr := s.Reads, s.Ports, s.Instructions
	u.Reads, u.Ports, u.Instructions = &reads, &ports, &instr
	switch s.Permissions {
	case "", config.PermSkip, config.PermDefault:
		u.Permissions = &config.Permissions{Mode: s.Permissions}
	case config.PermAllow:
		if len(s.Allow) == 0 {
			return errors.New("tools: allow needs at least one rule, such as Bash(go test:*) (or choose ask)")
		}
		u.Permissions = &config.Permissions{Mode: config.PermAllow, Allow: s.Allow}
	default:
		return fmt.Errorf("tools: %q is none of skip, default and allow", s.Permissions)
	}
	mcp := map[string]config.MCPServer{}
	for _, m := range s.MCP {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			return errors.New("MCP: every server needs a name")
		}
		if _, dup := mcp[name]; dup {
			return fmt.Errorf("MCP: two servers are called %s", name)
		}
		mcp[name] = config.MCPServer{Command: m.Command, URL: m.URL, Env: m.Env}
	}
	u.MCP = &mcp
	switch s.Approval {
	case "":
		u.ClearApprovalRequired = true
	case "true", "false":
		v := s.Approval == "true"
		u.ApprovalRequired = &v
	default:
		return fmt.Errorf("approval: %q is neither true nor false", s.Approval)
	}
	return config.UpdateProject(b.meshFile(), b.env.UserHome, agent, u)
}

func (b *uiBackend) Peer(a, c string, oneWay bool) error {
	_, err := config.Peer(b.meshFile(), b.env.UserHome, a, c, oneWay)
	return err
}

func (b *uiBackend) Unpeer(a, c string, oneWay bool) error {
	_, err := config.Unpeer(b.meshFile(), b.env.UserHome, a, c, oneWay)
	return err
}

func (b *uiBackend) Remove(ctx context.Context, agent string) error {
	m, err := config.LoadMesh(b.meshFile(), b.env.UserHome)
	if err != nil {
		return err
	}
	if p := m.Project(agent); p != nil && p.Host == "" {
		if err := b.env.stopForRemove(ctx, agent, true); err != nil {
			return err
		}
	}
	_, err = config.RemoveProject(b.meshFile(), b.env.UserHome, agent)
	return err
}

// RestartDaemon restarts the daemon (smolmesh daemon restart): agents keep
// running and the new one adopts them.
func (b *uiBackend) RestartDaemon(ctx context.Context) (string, error) {
	old, err := b.env.restartDaemon(ctx)
	if err != nil {
		return "", err
	}
	if old == 0 {
		return "started the daemon", nil
	}
	return fmt.Sprintf("restarted the daemon (pid %d was another build); agents kept running", old), nil
}
