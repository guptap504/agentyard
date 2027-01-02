package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/update"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// uiBackend is ui.Backend over what the commands use, for the desktop app
// (NewGUI). Its env writes nowhere: what the commands would print, the
// app says itself.
type uiBackend struct {
	env     Env
	removed func(host string) // unless nil, is told of a machine that's removed

	logMu   sync.Mutex // apart from mu: a query can wait for the database
	db      *audit.Log
	dbIs    os.FileInfo
	printer *logPrinter

	mu      sync.Mutex
	offline map[string]registry.Live // the last offline read, and when
	offAt   time.Time
	// For Look, from the last snapshot: each agent's spec, and the
	// daemon's Rex server.
	specs     map[string]*spec.Spec
	daemonRex string
	elsewhere map[string]string // agents still on another Rex server: their server's address
	// build is the agentyard build the daemon should be (update.BuildID; the
	// GUI, which isn't agentyard itself, passes the one it ships with).
	build string
	// installs caches the hash of each build host add would copy (by path,
	// size and time): links are checked against it on every snapshot.
	installs map[string]install
	// For meshGone: the last mesh.yaml read had agents; when it went.
	hadAgents bool
	goneAt    time.Time
}

type install struct {
	size int64
	mod  time.Time
	id   string
}

// outdated says whether a linked host runs another agentyard than the one
// Update would copy there (this CLI, or its linux-<arch> build). A daemon
// whose hello has no build predates them, so it's outdated too. A host
// this build can't install (no such binary here) isn't judged.
func (b *uiBackend) outdated(l control.LinkInfo) bool {
	if !l.Up {
		return false
	}
	if l.Build == "" {
		return true
	}
	goos, arch, ok := strings.Cut(l.Platform, "/")
	if !ok {
		return false
	}
	bin, err := binaryFor(b.env.Exe, goos, arch)
	if err != nil {
		return false
	}
	fi, err := os.Stat(bin)
	if err != nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.installs[bin]
	if !ok || c.size != fi.Size() || !c.mod.Equal(fi.ModTime()) {
		c = install{size: fi.Size(), mod: fi.ModTime(), id: update.BuildIDOf(bin)}
		if b.installs == nil {
			b.installs = map[string]install{}
		}
		b.installs[bin] = c
	}
	return c.id != "" && c.id != l.Build
}

var _ ui.Backend = (*uiBackend)(nil)

func newUIBackend(env Env) *uiBackend {
	env.Stdout, env.Stderr = io.Discard, io.Discard
	env.IsTTY, env.ErrTTY = false, false
	if env.Dial == nil {
		env.Dial = func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	}
	return &uiBackend{env: env, printer: newLogPrinter(io.Discard, time.Local, false, time.Now()), build: update.BuildID()}
}

func (b *uiBackend) close() {
	b.logMu.Lock()
	defer b.logMu.Unlock()
	if b.db != nil {
		b.db.Close()
	}
}

func (b *uiBackend) meshFile() string { return config.MeshFile(b.env.dir()) }

// offlineEvery is how often, without a daemon, smolvm is asked which VMs
// run (each ask runs smolvm).
const offlineEvery = 5 * time.Second

func (b *uiBackend) Snapshot(ctx context.Context) ui.Snapshot {
	env := b.env
	s := ui.Snapshot{
		At:       time.Now(),
		MeshFile: config.AbbrevPath(b.meshFile(), env.UserHome),
		Home:     config.AbbrevPath(env.dir(), env.UserHome),
		Peers:    map[string][]string{},
	}
	versions.Load(env.dir()) // the daemon may have found newer ones
	m, err := config.LoadMesh(b.meshFile(), env.UserHome)
	if err != nil {
		return b.unread(ctx, s, err)
	}
	if err := b.meshGone(m); err != nil {
		return b.unread(ctx, s, err)
	}
	s.Warnings = append(s.Warnings, m.Warnings...)
	if aside, _ := filepath.Glob(daemon.AuditFile(env.dir()) + audit.Damaged + "*[0-9]"); len(aside) > 0 {
		last := aside[len(aside)-1]
		s.Warnings = append(s.Warnings, fmt.Sprintf("agentyard's database was damaged, so its log and tasks began anew; the damaged one is %s: delete it once you don't need it", config.AbbrevPath(last, env.UserHome)))
	}
	specs, err := spec.ResolveAll(m)
	if err != nil {
		return b.unread(ctx, s, err)
	}
	bySpec := map[string]*spec.Spec{}
	for _, sp := range specs {
		s.Warnings = append(s.Warnings, sp.Warnings...)
		if sp.Sub == "" { // links are between whole agents
			s.Peers[sp.Address()] = slices.DeleteFunc(slices.Clone(sp.Peers), func(p string) bool { return config.SubOf(p) != "" })
		}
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
			s.Daemon, s.Tasks, s.Paused, s.Links, s.Git, s.Versions = status.Daemon, status.Tasks, status.Paused, status.Links, status.GitGuard, status.Versions
			if s.Daemon == nil { // an older daemon: it runs, details unknown
				s.Daemon = &control.DaemonInfo{}
			}
			s.DaemonOlder = s.Daemon.Older(b.build)
			// An older daemon here doesn't pass the hosts' builds on: no
			// judging them until it's restarted (it says so itself).
			for i := range s.Links {
				s.Links[i].Outdated = !s.DaemonOlder && b.outdated(s.Links[i])
			}
		} else if live, err = src.Live(ctx); err != nil {
			s.Err = err
		}
	}
	s.Live = live
	s.Cards = registry.Build(specs, live, env.UserHome)
	b.mu.Lock()
	for _, sp := range registry.WithSubs(specs, live) {
		b.specs[sp.Address()] = sp
	}
	b.daemonRex, b.elsewhere = "", nil
	if s.Daemon != nil {
		b.daemonRex = s.Daemon.Rex
		if rs := s.Daemon.RexServer; rs != nil {
			b.elsewhere = rs.Elsewhere
		}
	}
	b.mu.Unlock()
	return s
}

// unread is s when mesh.yaml can't be read. The daemon goes on with the one it
// read last, and says how its agents are.
func (b *uiBackend) unread(ctx context.Context, s ui.Snapshot, err error) ui.Snapshot {
	s.Err = err
	if src, err := b.env.Dial(ctx, b.env.dir()); err == nil {
		s.Live, _ = src.Live(ctx)
	}
	return s
}

// meshGone is an error while a mesh.yaml that had agents is missing or empty:
// for a few seconds, as some editors make it so before they write it. The
// daemon waits as long (daemon.ReloadConfig).
func (b *uiBackend) meshGone(m *config.Mesh) error {
	blank := false
	if len(m.Names()) == 0 {
		data, err := config.ReadMeshFile(b.meshFile())
		blank = err != nil || strings.TrimSpace(string(data)) == ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case !blank:
		b.hadAgents, b.goneAt = len(m.Names()) > 0, time.Time{}
	case !b.hadAgents:
	case b.goneAt.IsZero():
		b.goneAt = time.Now()
		fallthrough
	case time.Since(b.goneAt) < 5*time.Second:
		return fmt.Errorf("%s is missing or empty", config.AbbrevPath(b.meshFile(), b.env.UserHome))
	}
	return nil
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
	return st.C, nil // it closes by itself, with ctx or as the daemon ends
}

func (b *uiBackend) Log(ctx context.Context, after int64, limit int) ([]ui.LogLine, error) {
	b.logMu.Lock()
	defer b.logMu.Unlock()
	path := daemon.AuditFile(b.env.dir())
	is, err := os.Stat(path)
	if err != nil {
		return nil, nil // no log yet
	}
	if b.db != nil && !os.SameFile(is, b.dbIs) { // a new one began (audit.OpenOrSetAside)
		b.db.Close()
		b.db, after = nil, 0
	}
	if b.db == nil {
		db, err := audit.Open(path)
		if err != nil {
			return nil, err
		}
		b.db, b.dbIs = db, is
	}
	es, err := b.db.Query(ctx, audit.Filter{After: after})
	if err != nil {
		return nil, err
	}
	out := make([]ui.LogLine, 0, len(es))
	for i, e := range es {
		b.printer.see(e) // every entry: later sentences need the task creation times
		if limit > 0 && i < len(es)-limit {
			continue
		}
		what, _ := b.printer.sentence(e)
		out = append(out, ui.LogLine{ID: e.ID, At: e.At, Kind: e.Kind, Agent: e.Agent, Task: e.Task, Trace: e.Trace, Who: b.printer.whoOf(e), What: what})
	}
	return out, nil
}

func (b *uiBackend) lc(ctx context.Context) (lifecycler, registry.Source, error) {
	return b.env.daemon(ctx)
}

func (b *uiBackend) Start(ctx context.Context, agents []string) (map[string]string, error) {
	lc, src, err := b.lc(ctx)
	if err != nil {
		return nil, err
	}
	names := agents
	if len(names) == 0 {
		if names, err = b.env.residents(); err != nil {
			return nil, err
		}
	}
	if err := b.env.checkOlder(ctx, src, false, names...); err != nil {
		return nil, err
	}
	return lc.Up(ctx, agents)
}

func (b *uiBackend) RepoSpec(ctx context.Context, agent string, restart bool) (spec.RepoReview, error) {
	_, src, err := b.lc(ctx)
	if err != nil {
		return spec.RepoReview{}, err
	}
	r, err := b.env.repoReview(ctx, src, agent, restart)
	if errors.Is(err, errOlderRepo) && !restart && running(ctx, src, agent) {
		return spec.RepoReview{Agent: agent, Running: true, Older: true}, nil
	}
	return r, err
}

func (b *uiBackend) RepoAnswer(ctx context.Context, agent string, allow bool, shown []string) (spec.RepoReview, error) {
	_, src, err := b.lc(ctx)
	if err != nil {
		return spec.RepoReview{}, err
	}
	ra, ok := src.(repoAsker)
	if !ok {
		return spec.RepoReview{}, errOlderRepo
	}
	r, err := ra.RepoAnswer(ctx, control.RepoAnswerParams{Agent: agent, Allow: allow, Shown: shown})
	if err != nil && strings.Contains(err.Error(), "unknown method") {
		err = errOlderRepo
	}
	return r, err
}

func (b *uiBackend) SignIn(ctx context.Context, p control.SignInParams) (control.SignInResult, error) {
	_, src, err := b.lc(ctx)
	if err != nil {
		return control.SignInResult{}, err
	}
	return signInOf(ctx, src, p)
}

func (b *uiBackend) MachineShells(ctx context.Context, p control.MachineShellsParams) (control.MachineShells, error) {
	src, err := b.env.Dial(ctx, b.env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return control.MachineShells{}, errors.New("agentyard's background process isn't running: start it, and the terminal opens")
	}
	if err != nil {
		return control.MachineShells{}, err
	}
	s, ok := src.(control.MachineSheller)
	if !ok {
		return control.MachineShells{}, ui.ErrOlderShells
	}
	r, err := s.MachineShells(ctx, p)
	if err != nil && strings.Contains(err.Error(), "unknown method") {
		err = ui.ErrOlderShells
	}
	return r, err
}

func (b *uiBackend) OwnLogin(agent, harness string) error {
	agent = config.MainOf(agent) // a subagent has its login
	if host, name, ok := b.remoteEntry(agent); ok {
		return b.manage(context.Background(), host, manageOwnLogin, ownLoginParams{Agent: name, Harness: harness}, nil)
	}
	return config.SetAuth(b.meshFile(), b.env.UserHome, agent, harness, config.HarnessAuth{Mode: spec.AuthLogin})
}

func (b *uiBackend) MoveFolder(agent, dir string) error {
	agent = config.MainOf(agent)
	if host, name, ok := b.remoteEntry(agent); ok {
		return fmt.Errorf("%s runs on %s: change its path: in the mesh.yaml there", name, host)
	}
	m, err := b.env.loadMesh()
	if err != nil {
		return err
	}
	p := m.Project(agent)
	if p == nil {
		return m.NoAgent(agent)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("no folder at %s", dir)
	}
	if err := notAboveHome(dir, b.env.UserHome, b.env.addIsolated(addRequest{Isolation: p.Overrides.Isolation.V}, m)); err != nil {
		return err
	}
	for _, o := range m.Projects {
		if o.Host == "" && o.Name != agent && config.SameFolder(o.Path, dir) {
			return fmt.Errorf("%s is already project %s's folder, and a folder has one agent", config.AbbrevPath(dir, b.env.UserHome), o.Name)
		}
	}
	at := config.AbbrevPath(dir, b.env.UserHome)
	return config.UpdateProject(b.meshFile(), b.env.UserHome, agent, config.ProjectUpdate{Path: &at})
}

func (b *uiBackend) Stop(ctx context.Context, agent string) error {
	if _, err := b.env.Dial(ctx, b.env.dir()); errors.Is(err, registry.ErrNoDaemon) && daemon.AllStopped(b.env.dir()) {
		return nil // agentyard down stopped it: no daemon starts for this
	}
	lc, _, err := b.lc(ctx)
	if err != nil {
		return err
	}
	return lc.Stop(ctx, agent)
}

func (b *uiBackend) Restart(ctx context.Context, agent string) error {
	lc, src, err := b.lc(ctx)
	if err != nil {
		return err
	}
	if err := b.env.checkOlder(ctx, src, true, agent); err != nil {
		return err
	}
	return lc.Restart(ctx, agent)
}

// Down is stopAgentyard, as agentyard down does it; the app quits after.
func (b *uiBackend) Down(ctx context.Context, say func(string)) error {
	if say == nil {
		say = func(string) {}
	}
	return stopAgentyard(ctx, b.env, nil, stopOptions{Timeout: 30 * time.Second}, say)
}

// Purge is guest uninstall --purge, for the app itself to do; the app quits
// after.
func (b *uiBackend) Purge(ctx context.Context, say func(string)) error {
	if say == nil {
		say = func(string) {}
	}
	if err := stopAgentyard(ctx, b.env, nil, stopOptions{Timeout: time.Minute, Force: true}, say); err != nil {
		return err // it's still there to try again with
	}
	// The audit log is in the home, and isn't to be opened again meanwhile.
	b.logMu.Lock()
	defer b.logMu.Unlock()
	if b.db != nil {
		b.db.Close()
		b.db = nil
	}
	if err := purgeHome(b.env); err != nil {
		return err
	}
	say("removed " + b.env.dir())
	// The harnesses it installed for unisolated agents.
	return os.RemoveAll(filepath.Join(b.env.UserHome, ".local", "share", "agentyard"))
}

// Look reads the agent's windows from its Rex server, and the end of one,
// without starting or attaching to anything.
func (b *uiBackend) Look(ctx context.Context, agent, window string, lines int) (ui.Look, error) {
	b.mu.Lock()
	sp, daemonRex := b.specs[agent], b.daemonRex
	if addr, ok := b.elsewhere[agent]; ok && addr != "" {
		daemonRex = addr // an older agentyard started it there
	}
	b.mu.Unlock()
	if sp == nil {
		return ui.Look{}, fmt.Errorf("%s isn't in the mesh", agent)
	}
	if sp.Host != "" {
		return ui.Look{}, fmt.Errorf("%s runs on %s: its windows are there", agent, sp.Host)
	}
	server, err := b.sessionServer(ctx, sp, daemonRex)
	if err != nil {
		return ui.Look{}, err
	}
	look := b.env.Look
	if look == nil {
		look = rexattach.Look
	}
	p, err := look(ctx, rexattach.LookOptions{Addr: server, Session: sp.RexSession(), Window: window, Lines: lines, Version: Version})
	if err != nil {
		return ui.Look{}, err
	}
	out := ui.Look{Window: p.Window, Lines: p.Lines}
	for _, w := range p.Windows {
		out.Windows = append(out.Windows, ui.Window{ID: w.ID, Label: w.Label, Active: w.Active})
	}
	return out, nil
}

// sessionServer is the Rex server an agent's session is on: its VM's
// under rex: vm, else the daemon's (or this run's).
func (b *uiBackend) sessionServer(_ context.Context, sp *spec.Spec, daemonRex string) (string, error) {
	if sp.RexInVM() {
		return spec.RexServerAddr(b.env.dir(), sp.Name), nil
	}
	if daemonRex != "" {
		return daemonRex, nil
	}
	return b.env.rexAddr(), nil
}

func (b *uiBackend) src(ctx context.Context) (registry.Source, error) {
	src, err := b.env.Dial(ctx, b.env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return nil, errors.New("the daemon isn't running: starting an agent starts it (or agentyard up)")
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

func (b *uiBackend) SendNow(ctx context.Context, task string) (string, error) {
	src, err := b.src(ctx)
	if err != nil {
		return "", err
	}
	d, ok := src.(deferrer)
	if !ok {
		return "", errors.New("this daemon can't send a queued message now")
	}
	return d.SendNow(ctx, task)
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

// messenger is a daemon with the task list's own calls.
type messenger interface {
	Task(ctx context.Context, id string) (wire.Task, error)
	Forget(ctx context.Context, ids []string) (control.ForgetResult, error)
	Send(ctx context.Context, to, message string) (wire.Task, error)
}

func (b *uiBackend) messenger(ctx context.Context) (messenger, error) {
	src, err := b.src(ctx)
	if err != nil {
		return nil, err
	}
	m, ok := src.(messenger)
	if !ok {
		return nil, errors.New("this daemon can't show or send tasks: agentyard daemon restart")
	}
	return m, nil
}

func (b *uiBackend) Task(ctx context.Context, id string) (wire.Task, error) {
	m, err := b.messenger(ctx)
	if err != nil {
		return wire.Task{}, err
	}
	return m.Task(ctx, id)
}

func (b *uiBackend) Forget(ctx context.Context, ids []string) ([]string, []string, error) {
	m, err := b.messenger(ctx)
	if err != nil {
		return nil, nil, err
	}
	r, err := m.Forget(ctx, ids)
	return r.Removed, r.Kept, err
}

func (b *uiBackend) Send(ctx context.Context, to, message string) (wire.Task, error) {
	m, err := b.messenger(ctx)
	if err != nil {
		return wire.Task{}, err
	}
	return m.Send(ctx, to, message)
}

func (b *uiBackend) PlanAdd(ctx context.Context, req ui.AddRequest) (ui.AddPlan, error) {
	if req.Host != "" {
		return b.planAddOn(ctx, req) // its machine works it out
	}
	if _, err := harnessAuth(req.Harness, req.Auth, ""); err != nil && req.Auth != config.AuthModes[0] {
		return ui.AddPlan{}, err
	}
	if msg := detect.PyFlavorProblem(req.Python); msg != "" {
		return ui.AddPlan{}, errors.New(msg)
	}
	if msg := detect.ToolchainProblem(req.Toolchains); msg != "" {
		return ui.AddPlan{}, errors.New(msg)
	}
	p, err := b.env.planAdd(addRequest{Path: req.Path, Name: req.Name, Harness: req.Harness, Model: req.Model, Peers: req.Peers, NoDetect: !req.Detect, Isolation: req.Isolation, Auth: req.Auth, Python: req.Python, Toolchains: req.Toolchains})
	if err != nil {
		return ui.AddPlan{}, err
	}
	out := ui.AddPlan{Request: req, Dir: p.Dir, Name: p.Name, Init: p.Entry.Init, Egress: p.Entry.Egress, Opaque: p}
	switch tp := p.Tool; {
	case !req.Detect:
		out.Skipped = "not detected (you chose skip)"
	case req.Toolchains != nil && len(req.Toolchains) == 0:
		out.Skipped = "none chosen: the template's base only (git, curl, make, a C compiler, python3)"
	case tp == nil:
		out.Skipped = "not detected: the folder's .agentyard.yaml couldn't be read"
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
	out.Repo = &spec.RepoReview{Agent: p.Name}
	if rs, err := config.LoadRepoSpec(p.Dir, b.env.UserHome); err != nil {
		out.RepoErr = err.Error()
	} else if rs != nil {
		out.Note = strings.TrimSpace(out.Note + " The folder has a " + config.SpecFileName + " of its own; settings here override it.")
		if out.Repo.Changes, err = b.env.addAsks(p, rs); err != nil {
			return ui.AddPlan{}, err
		}
		out.Repo.File, out.Repo.TooMuch = rs.File, spec.TooMuch(out.Repo.Changes)
	}
	out.YAML, err = config.EntryText(b.env.UserHome, p.Name, p.Dir, p.Entry)
	return out, err
}

func (b *uiBackend) Add(ctx context.Context, plan ui.AddPlan) error {
	if rp, ok := plan.Opaque.(remotePlan); ok {
		return b.addOn(ctx, rp)
	}
	p, ok := plan.Opaque.(addPlan)
	if !ok {
		return errors.New("that add wasn't planned here")
	}
	_, err := b.env.applyAdd(p)
	return err
}

func (b *uiBackend) Settings(agent string) (ui.Settings, error) {
	if host, name, ok := b.remoteEntry(agent); ok {
		// Its machine's mesh.yaml has its settings: ask it.
		var s ui.Settings
		if err := b.manage(context.Background(), host, manageSettings, agentParams{Agent: name}, &s); err != nil {
			return ui.Settings{Remote: true, Host: host}, nil // the sheet says it runs elsewhere
		}
		s.Remote, s.Host = false, host
		b.keyHere(&s, host, name)
		return s, nil
	}
	f, err := config.ProjectEntry(b.meshFile(), b.env.UserHome, agent)
	if err != nil {
		return ui.Settings{}, err
	}
	s := ui.Settings{
		Harness: f.Harness, Model: f.Model, Description: f.Description, Lifecycle: f.Lifecycle,
		Inbound: f.Inbound, IdleTimeout: f.IdleTimeout, Check: f.Check, Egress: f.Egress, Init: f.Init, Remote: f.Host != "",
		Coordinates: f.Coordinates, Scratch: f.Scratch, ShellStart: &f.ShellStart,
		SubagentIdle: &f.SubagentIdleTimeout, SubagentsUp: new(string),
	}
	if f.MaxRunningSubagents > 0 {
		*s.SubagentsUp = strconv.Itoa(f.MaxRunningSubagents)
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
	for _, m := range f.Mounts {
		s.Mounts = append(s.Mounts, ui.Mount{Path: m.Path, At: m.At, Writable: m.Writable})
	}
	s.SSHKeys, s.SSHHosts = f.SSH.Keys, f.SSH.Hosts
	s.Isolation = f.Isolation
	s.Layers, s.Python = f.Layers, detect.PyFlavorOf(f.Layers)
	s.Toolchains = detect.ToolchainsOf(f.Layers, f.Init)
	if f.Coordinates != nil || f.Scratch { // it has no folder to look at for others
		s.Python, s.Toolchains = "", nil
	}
	harness := f.Harness
	if harness == "" {
		harness = loginHarness().Info().Name // the default
	}
	if ha, ok := f.Auth[harness]; ok {
		s.Auth = ha.Mode
		if ha.APIKey.Scheme != "" {
			s.Auth, s.APIKey = config.AuthModes[0], ha.APIKey.String()
		}
	}
	if f.Permissions != nil {
		s.Permissions, s.Allow = f.Permissions.Mode, f.Permissions.Allow
	}
	for _, name := range slices.Sorted(maps.Keys(f.MCP)) {
		m := f.MCP[name]
		s.MCP = append(s.MCP, ui.MCPServer{Name: name, Command: m.Command, URL: m.URL, Env: m.Env})
	}
	if m, err := config.LoadMesh(b.meshFile(), b.env.UserHome); err == nil {
		if sp, err := spec.Resolve(m, agent); err == nil {
			s.Warnings = specWarnings(b.env, sp)
		}
	}
	return s, nil
}

// Subagent is what the entry of the subagent agent (web/review) sets.
func (b *uiBackend) Subagent(agent string) (config.SubagentFields, error) {
	var f config.SubagentFields
	if host, name, ok := b.remoteEntry(agent); ok {
		err := b.manage(context.Background(), host, manageSubagent, agentParams{Agent: name}, &f)
		return f, err
	}
	m, err := config.LoadMesh(b.meshFile(), b.env.UserHome)
	if err != nil {
		return f, err
	}
	a, err := config.ParseAddress(agent)
	if err != nil {
		return f, err
	}
	c := m.Subagent(a)
	if c == nil {
		return f, m.NoAgent(agent)
	}
	return c.Fields(), nil
}

// SaveSubagent writes the subagent agent's settings, "" for its main agent's;
// add makes a new one.
func (b *uiBackend) SaveSubagent(agent string, f config.SubagentFields, add bool) error {
	if host, name, ok := b.remoteEntry(agent); ok {
		err := b.manage(context.Background(), host, manageSaveSubagent, saveSubParams{Agent: name, Subagent: f, New: add}, nil)
		if err != nil && strings.Contains(err.Error(), "unknown request") {
			return fmt.Errorf("%s's agentyard is too old for subagents: update it in Machines", host)
		}
		if err == nil && f.Instances > 1 { // an older one takes them for nothing it knows
			if got, gerr := b.Subagent(agent); gerr == nil && got.Instances != f.Instances {
				return fmt.Errorf("the rest is saved, but %s's agentyard is too old for more than one instance: update it in Machines", host)
			}
		}
		return err
	}
	return config.SetSubagent(b.meshFile(), b.env.UserHome, agent, config.SubagentUpdate{
		Harness: &f.Harness, Model: &f.Model, Description: &f.Description, Instructions: &f.Instructions, Session: &f.Session, Instances: &f.Instances, New: add,
	})
}

// keyHere turns an agent's API key that its machine has from this one into
// where it's kept here.
func (b *uiBackend) keyHere(s *ui.Settings, host, name string) {
	m, err := config.LoadMesh(b.meshFile(), b.env.UserHome)
	if err != nil || s.APIKey != config.RefMachine+":"+m.NameOn(host) {
		return
	}
	s.KeyHere, s.APIKey = true, ""
	if p := m.ProjectAt(config.Address{Name: name, Host: host}); p != nil {
		if ref := p.Overrides.Auth.V[cmp.Or(s.Harness, loginHarness().Info().Name)].APIKey; ref.Scheme != "" {
			s.APIKey = ref.String()
		}
	}
}

// saveOn saves the settings of host's agent name there. Where an API key is
// kept on this computer stays here: that machine has only that it's here.
func (b *uiBackend) saveOn(host, name string, s ui.Settings) error {
	m, err := config.LoadMesh(b.meshFile(), b.env.UserHome)
	if err != nil {
		return err
	}
	at := config.RefMachine + ":" + m.NameOn(host)
	kept := config.SecretRef{}
	if s.Auth == config.AuthModes[0] && s.KeyHere {
		ha, err := harnessAuth(s.Harness, s.Auth, s.APIKey)
		if err != nil {
			return err
		}
		if h := m.Host(host); h != nil && !h.ForwardLogin {
			return fmt.Errorf("auth: %s doesn't forward keys to %s: turn on its logins for %s in Machines, or keep the key on %s", m.SelfName(), host, host, host)
		}
		kept, s.APIKey = ha.APIKey, at
	}
	harness := cmp.Or(s.Harness, loginHarness().Info().Name)
	if s.Was != nil {
		was := *s.Was
		if was.KeyHere {
			was.APIKey = at
		}
		was.Host, was.KeyHere = "", false
		s.Was = &was
		if h := cmp.Or(was.Harness, loginHarness().Info().Name); h != harness {
			if err := b.setKept(m, host, name, h, config.SecretRef{}); err != nil {
				return err
			}
		}
	}
	if err := b.setKept(m, host, name, harness, kept); err != nil {
		return err
	}
	s.Host, s.KeyHere = "", false
	err = b.manage(context.Background(), host, manageSaveSettings, saveParams{Agent: name, Settings: s}, nil)
	if err != nil && strings.Contains(err.Error(), "unknown secret scheme") {
		return fmt.Errorf("%s's agentyard is too old to use a key kept here: update it in Machines", host)
	}
	return err
}

func (b *uiBackend) setKept(m *config.Mesh, host, name, harness string, ref config.SecretRef) error {
	at := config.Address{Name: name, Host: host}
	p := m.ProjectAt(at)
	switch {
	case p == nil && ref.Scheme != "":
		return fmt.Errorf("%s isn't in %s, so a key kept here can't be named for it", at, config.AbbrevPath(b.meshFile(), b.env.UserHome))
	case p == nil || p.Overrides.Auth.V[harness].APIKey == ref:
		return nil
	}
	return config.SetKeptKey(b.meshFile(), b.env.UserHome, at.String(), harness, ref)
}

func (b *uiBackend) SaveSettings(agent string, s ui.Settings) error {
	if host, name, ok := b.remoteEntry(agent); ok {
		return b.saveOn(host, name, s)
	}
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
		Inbound: &s.Inbound, IdleTimeout: &s.IdleTimeout, Check: &s.Check, CPUs: cpus, Memory: mem, Egress: &egress, Init: &init,
	}
	reads, ports, instr := s.Reads, s.Ports, s.Instructions
	u.Reads, u.Ports, u.Instructions = &reads, &ports, &instr
	u.ShellStart, u.SubagentIdleTimeout = s.ShellStart, s.SubagentIdle
	if s.SubagentsUp != nil {
		if u.MaxRunningSubagents, err = num("Subagents running at once", *s.SubagentsUp); err != nil {
			return err
		}
	}
	if s.Coordinates != nil {
		of := s.Coordinates
		u.Coordinates, u.Reads, u.Scratch = &of, nil, new(bool)
	}
	if s.Scratch {
		u.Coordinates, u.Reads, u.Scratch = nil, nil, &s.Scratch
	}
	mounts, err := mountsOf(s.Mounts)
	if err != nil {
		return err
	}
	u.Mounts = &mounts
	sshCfg := config.SSH{Keys: s.SSHKeys, Hosts: s.SSHHosts}
	if sshCfg.On() && len(sshCfg.Hosts) == 0 {
		return errors.New("SSH: say which servers it may log in to with your keys, such as github.com")
	}
	u.SSH = &sshCfg
	switch s.Permissions {
	case "", config.PermSkip, config.PermAuto, config.PermDefault:
		u.Permissions = &config.Permissions{Mode: s.Permissions}
	case config.PermAllow:
		if len(s.Allow) == 0 {
			return errors.New("tools: allow needs at least one rule, such as Bash(go test:*) (or choose ask)")
		}
		u.Permissions = &config.Permissions{Mode: config.PermAllow, Allow: s.Allow}
	default:
		return fmt.Errorf("tools: %q is none of skip, auto, default and allow", s.Permissions)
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
	iso := s.Isolation
	u.Isolation = &iso
	harness := s.Harness
	if harness == "" {
		harness = loginHarness().Info().Name // the default
	}
	ha, err := harnessAuth(s.Harness, s.Auth, s.APIKey)
	if err != nil {
		return err
	}
	u.Auth = map[string]config.HarnessAuth{harness: ha}
	if s.Was != nil {
		leaveAlone(&u, s, *s.Was)
	}
	if msg := detect.PyFlavorProblem(s.Python); msg != "" {
		return errors.New(msg)
	}
	if msg := detect.ToolchainProblem(s.Toolchains); msg != "" {
		return errors.New(msg)
	}
	before, err := config.ProjectEntry(b.meshFile(), b.env.UserHome, agent)
	if err != nil {
		return err
	}
	if err := config.UpdateProject(b.meshFile(), b.env.UserHome, agent, u); err != nil {
		return err
	}
	had := detect.ToolchainsOf(before.Layers, before.Init)
	toolsChanged := s.Toolchains != nil && !sameSet(s.Toolchains, had) && (s.Was == nil || !sameSet(s.Toolchains, s.Was.Toolchains))
	pyChanged := s.Python != "" && s.Python != detect.PyFlavorOf(before.Layers) && (s.Was == nil || s.Python != s.Was.Python)
	if !toolsChanged && !pyChanged {
		return nil
	}
	want := s.Toolchains
	if !toolsChanged {
		// A Python change alone keeps the toolchains it has: what's in the
		// folder now is the agent's, and would bring its hosts along.
		if want = had; !slices.Contains(had, "python") {
			want = append(slices.Clone(had), "python")
		}
	}
	return b.retool(agent, want, s.Python)
}

// leaveAlone takes out of u what the user didn't change from was to s.
func leaveAlone(u *config.ProjectUpdate, s, was ui.Settings) {
	str := func(p **string, now, then string) {
		if now == then {
			*p = nil
		}
	}
	list := func(p **[]string, now, then []string) {
		if slices.Equal(now, then) {
			*p = nil
		}
	}
	str(&u.Harness, s.Harness, was.Harness)
	str(&u.Model, s.Model, was.Model)
	str(&u.Description, s.Description, was.Description)
	str(&u.Lifecycle, s.Lifecycle, was.Lifecycle)
	str(&u.Inbound, s.Inbound, was.Inbound)
	str(&u.IdleTimeout, s.IdleTimeout, was.IdleTimeout)
	str(&u.Check, s.Check, was.Check)
	str(&u.Instructions, s.Instructions, was.Instructions)
	if s.ShellStart != nil && was.ShellStart != nil {
		str(&u.ShellStart, *s.ShellStart, *was.ShellStart)
	}
	if s.SubagentIdle != nil && was.SubagentIdle != nil {
		str(&u.SubagentIdleTimeout, *s.SubagentIdle, *was.SubagentIdle)
	}
	if s.SubagentsUp != nil && was.SubagentsUp != nil && *s.SubagentsUp == *was.SubagentsUp {
		u.MaxRunningSubagents = nil
	}
	str(&u.Isolation, s.Isolation, was.Isolation)
	list(&u.Egress, s.Egress, was.Egress)
	list(&u.Init, s.Init, was.Init)
	list(&u.Reads, s.Reads, was.Reads)
	list(&u.Coordinates, s.Coordinates, was.Coordinates)
	if s.Scratch == was.Scratch {
		u.Scratch = nil
	}
	list(&u.Ports, s.Ports, was.Ports)
	if s.CPUs == was.CPUs {
		u.CPUs = nil
	}
	if s.Memory == was.Memory {
		u.Memory = nil
	}
	if s.Approval == was.Approval {
		u.ApprovalRequired, u.ClearApprovalRequired = nil, false
	}
	if slices.Equal(s.Mounts, was.Mounts) {
		u.Mounts = nil
	}
	if slices.Equal(s.SSHKeys, was.SSHKeys) && slices.Equal(s.SSHHosts, was.SSHHosts) {
		u.SSH = nil
	}
	if s.Permissions == was.Permissions && slices.Equal(s.Allow, was.Allow) {
		u.Permissions = nil
	}
	if slices.EqualFunc(s.MCP, was.MCP, func(a, b ui.MCPServer) bool {
		return a.Name == b.Name && a.URL == b.URL && slices.Equal(a.Command, b.Command) && maps.Equal(a.Env, b.Env)
	}) {
		u.MCP = nil
	}
	if s.Harness == was.Harness && s.Auth == was.Auth && s.APIKey == was.APIKey {
		u.Auth = nil
	}
}

func sameSet(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x string) bool { return !slices.Contains(b, x) })
}

// retool re-runs detection on the agent's folder with these toolchains
// (nil: what the folder has) and Python environment, and writes what
// changes (its layers, init and hosts), as agentyard detect --apply does.
func (b *uiBackend) retool(agent string, want []string, python string) error {
	m, err := config.LoadMesh(b.meshFile(), b.env.UserHome)
	if err != nil {
		return err
	}
	p := m.Project(agent)
	if p == nil {
		return fmt.Errorf("%s: its toolchains are set where it runs", agent)
	}
	rs, err := config.LoadRepoSpec(p.Path, b.env.UserHome)
	if err != nil {
		return err
	}
	sp, err := spec.Resolve(m, p.Name)
	if err != nil {
		return err
	}
	tp := planToolchain(sp, p, rs, p.Path, detect.Options{Python: python, Want: want, Releases: detect.LoadReleases(b.env.dir())})
	if tp.Skipped != "" {
		return fmt.Errorf("toolchains: %s", tp.Skipped)
	}
	if !tp.changed() {
		return nil
	}
	why := "agentyard (toolchains: " + strings.Join(want, ", ") + ")"
	if want == nil {
		why = "agentyard (Python: " + python + ")"
	}
	return config.SetEntryLists(b.meshFile(), b.env.UserHome, p.Name, tp.entry(p.Name, why),
		tp.toolchainChanged(), len(tp.AddEgress)+len(tp.DropEgress) > 0)
}

func (b *uiBackend) Peer(a, c string, oneWay bool) error {
	_, err := config.Peer(b.meshFile(), b.env.UserHome, a, c, oneWay)
	return err
}

func (b *uiBackend) Unpeer(a, c string, oneWay bool) error {
	_, err := config.Unpeer(b.meshFile(), b.env.UserHome, a, c, oneWay)
	return err
}

// AllowLinks has host write the links in its own mesh.yaml.
func (b *uiBackend) AllowLinks(ctx context.Context, host, self string, links [][2]string) error {
	var p allowParams
	for _, l := range links {
		p.Links = append(p.Links, [2]string{config.AddressThere(self, host, l[0]), config.AddressThere(self, host, l[1])})
	}
	err := b.manage(ctx, host, manageAllow, p, nil)
	if err != nil && strings.Contains(err.Error(), nameTakenThere) {
		// An agentyard before 0.9.1 lists agents by name alone, so it can't
		// list ours beside its own of the same name.
		return fmt.Errorf("%s runs an older agentyard, which can't list two agents of one name: update it in Machines, then link them again (it said: %s)", host, firstLine(err.Error()))
	}
	return err
}

// nameTakenThere is how an agentyard before 0.9.1 refuses to list another
// machine's agent whose name one of its own has.
const nameTakenThere = "is already an agent's name here"

// Removal says what removing an agent takes with it: asked of its own
// machine.
func (b *uiBackend) Removal(ctx context.Context, agent string) (ui.Removal, error) {
	if host, name, ok := b.remoteEntry(agent); ok {
		var r ui.Removal
		err := b.manage(ctx, host, manageRemoval, agentParams{Agent: name}, &r)
		return r, err
	}
	var r ui.Removal
	if config.SubOf(agent) != "" { // the tabs are its main agent's, and so is the sandbox
		m, err := config.LoadMesh(b.meshFile(), b.env.UserHome)
		if err != nil {
			return r, err
		}
		s, err := spec.Resolve(m, agent)
		if err == nil && isDir(s.StateDir(b.env.dir())) {
			r.Purge = &ui.Purge{State: true}
		}
		return r, err
	}
	src, err := b.env.Dial(ctx, b.env.dir())
	if err == nil {
		r.Terminals, _, err = terminals(ctx, src, agent, false)
	} else if errors.Is(err, registry.ErrNoDaemon) {
		err = nil
	}
	if err != nil {
		return r, err
	}
	r.Purge, err = b.env.purgeOf(ctx, agent)
	return r, err
}

// Remove takes an agent out of the mesh, stopped and with its terminals
// closed first; purge also deletes its sandbox and state. Another
// machine's is removed there, and from this one's list.
func (b *uiBackend) Remove(ctx context.Context, agent string, purge bool) error {
	host, name, ok := b.remoteEntry(agent)
	if !ok {
		return b.env.removeAgent(ctx, agent, purge)
	}
	method := manageRemove
	if purge {
		method = managePurge // an older agentyard there refuses it, rather than only removing
	}
	if err := b.manage(ctx, host, method, agentParams{Agent: name}, nil); err != nil {
		return fmt.Errorf("removing %s on %s: %w", name, host, err)
	}
	if config.SubOf(name) != "" {
		return nil // it's in the mesh.yaml there alone
	}
	_, err := config.RemoveProject(b.meshFile(), b.env.UserHome, config.Address{Name: name, Host: host}.String())
	return err
}

func (b *uiBackend) AddOrchestrator(ctx context.Context, req ui.OrchestratorRequest) error {
	if req.Isolation == "none" && req.Scratch {
		return errors.New("a scratch agent needs a sandbox: it has no folder to work in, so it never runs unisolated")
	}
	if req.Isolation == "none" {
		return errors.New("an orchestrator needs a sandbox: it manages agentyard for you, so it never runs unisolated")
	}
	ha, err := harnessAuth(req.Harness, req.Auth, req.APIKey)
	if err != nil {
		return err
	}
	var auth map[string]config.HarnessAuth
	if req.Auth != "" {
		harness := req.Harness
		if harness == "" {
			harness = loginHarness().Info().Name // the default
		}
		auth = map[string]config.HarnessAuth{harness: ha}
	}
	_ = config.RegisterHome(b.env.UserHome, b.env.dir())
	err = config.SetOrchestrator(b.meshFile(), b.env.UserHome, req.Name, config.OrchestratorEntry{
		Scratch: req.Scratch, Coordinates: req.Coordinates, Harness: req.Harness, Model: req.Model, Isolation: req.Isolation, Description: req.Description, Auth: auth, New: true,
	})
	if err != nil {
		return err
	}
	// Adding it here means using it, as with a project.
	if lc, _, err := b.lc(ctx); err == nil {
		_, _ = lc.Up(ctx, []string{req.Name})
	}
	return nil
}

// RestartDaemon restarts the daemon (agentyard daemon restart): agents keep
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

// Recheck runs setup again, which finds what an admin step changed (a
// group, the AppArmor profile, Podman), restarts the daemon so its agents
// get it, and says what changed. Running agents keep their sandbox until
// their next start. Its steps go to ctx's Reporter (progress.With), if any.
func (b *uiBackend) Recheck(ctx context.Context) (string, error) {
	dir := b.env.dir()
	before, _ := setup.Load(dir)
	rep := progress.From(ctx)
	if rep == nil {
		rep = progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil)
	}
	m, err := setup.Ensure(ctx, setup.Options{Home: dir, User: b.env.UserHome}, rep)
	if err != nil {
		return "", fmt.Errorf("setting this machine up again: %w", err)
	}
	if _, err := b.RestartDaemon(ctx); err != nil {
		return "", err
	}
	return recheckSummary(before, m), nil
}

// recheckSummary says what a second setup changed.
func recheckSummary(before, after setup.Manifest) string {
	var got []string
	if after.Sandbox != before.Sandbox {
		switch after.Sandbox {
		case setup.SandboxSmolvm:
			got = append(got, "agents now run in smolvm microVMs by default")
		case setup.SandboxGVisor:
			got = append(got, "agents now run in gVisor sandboxes by default")
		}
	}
	if after.GVisor.Ready() && !before.GVisor.Ready() && after.Sandbox != setup.SandboxGVisor {
		got = append(got, "gVisor sandboxes are available")
	}
	if after.Container.Ready() && !before.Container.Ready() {
		got = append(got, "dev containers are available")
	}
	if len(got) > 0 {
		return strings.Join(got, "; ") + ". Running agents keep their isolation until their next start."
	}
	why := after.SandboxWhy
	if why == "" {
		why = "the same sandboxes as before"
	}
	return "Nothing changed (" + why + "). If the step added you to a group, log out and back in (a new ssh session on a remote machine), then check again."
}

// harnessAuth is the auth entry for a settings form's Auth and APIKey of the
// harness of ("": the default):
// "" removes it (the default: reuse this machine's login).
func harnessAuth(of, mode, key string) (config.HarnessAuth, error) {
	switch mode {
	case "":
		return config.HarnessAuth{}, nil
	case config.AuthModes[0]: // api_key
		if key == "" {
			return config.HarnessAuth{}, fmt.Errorf("auth: an API key needs a reference to where it's kept, such as %s (never the key itself)", keyHint(of))
		}
		ref, err := config.ParseSecretRef(key)
		if err != nil {
			return config.HarnessAuth{}, fmt.Errorf("auth: %w", err)
		}
		return config.HarnessAuth{Mode: mode, APIKey: ref}, nil
	}
	if !slices.Contains(config.AuthModes, mode) {
		return config.HarnessAuth{}, fmt.Errorf("auth: %q is none of %s", mode, strings.Join(config.AuthModes, ", "))
	}
	return config.HarnessAuth{Mode: mode}, nil
}

// mountsOf checks the settings' folders: each needs a folder and a place
// in the sandbox, and no two share a place.
func mountsOf(in []ui.Mount) ([]config.Mount, error) {
	out := []config.Mount{}
	seen := map[string]bool{}
	for _, m := range in {
		p, at := strings.TrimSpace(m.Path), strings.TrimSpace(m.At)
		if p == "" && at == "" {
			continue // an empty row
		}
		if p == "" {
			return nil, fmt.Errorf("folders: choose the folder to mount at %s", at)
		}
		if why := config.MountAtProblem(at); why != "" {
			if at == "" {
				return nil, fmt.Errorf("folders: say where %s appears in the sandbox, such as /data", p)
			}
			return nil, fmt.Errorf("folders: %s can't be mounted at %s: %s", p, at, why)
		}
		at = path.Clean(at)
		if seen[at] {
			return nil, fmt.Errorf("folders: two folders are mounted at %s", at)
		}
		seen[at] = true
		out = append(out, config.Mount{Path: p, At: at, Writable: m.Writable})
	}
	return out, nil
}
