package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/testkit"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

func TestLockPID(t *testing.T) {
	dir := t.TempDir()
	if Held(dir) {
		t.Error("held with no pid file")
	}
	unlock, err := lockPID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !Held(dir) || !Held(dir) {
		t.Error("a taken lock isn't held (or Held took it)")
	}
	if _, err := lockPID(dir); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("second lock: %v", err)
	}
	unlock()
	if Held(dir) {
		t.Error("held after unlock")
	}
	if _, err := os.Stat(PIDFile(dir)); !os.IsNotExist(err) {
		t.Errorf("pid file left: %v", err)
	}
	unlock2, err := lockPID(dir)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock2()
}

func TestInstallGuest(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "agentyard")
	os.WriteFile(src, []byte("v1"), 0o755)
	o := Options{Dir: dir, GuestBinary: src}
	if err := installGuest(o); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "guest", "agentyard")
	fi, err := os.Stat(dst)
	if err != nil || (testkit.UnixModes && fi.Mode().Perm() != 0o755) {
		t.Fatalf("guest binary: %v %v", fi, err)
	}
	os.WriteFile(src, []byte("v2"), 0o755)
	if err := installGuest(o); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "v2" {
		t.Errorf("guest binary = %q after an upgrade", b)
	}
	if err := installGuest(Options{Dir: dir, GuestBinary: filepath.Join(dir, "missing")}); err == nil || !strings.Contains(err.Error(), "make guest") {
		t.Errorf("missing guest binary: %v", err)
	}
}

// slowTemplates builds each template until it's let go.
type slowTemplates struct{ done chan struct{} }

func (s slowTemplates) Have(context.Context, spec.TemplatePlan) (bool, error) {
	select {
	case <-s.done:
		return true, nil
	default:
		return false, nil
	}
}

func (s slowTemplates) Build(ctx context.Context, _ spec.TemplatePlan) error {
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// An open waits out the building of a template, however slow the machine:
// its limit is for the start after it.
func TestOpenWaitsForTheTemplate(t *testing.T) {
	defer func(was time.Duration) { openLimit = was }(openLimit)
	openLimit = 500 * time.Millisecond
	root := t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  frontend: { path: "+root+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	tpl := slowTemplates{make(chan struct{})}
	b, err := broker.New(broker.Config{Dir: t.TempDir(), Mesh: m, VM: fake.NewVM(), Rex: fake.NewRex(), Templates: tpl, Harness: &fake.Harness{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := &Daemon{Broker: b, started: time.Now(), log: slog.New(slog.DiscardHandler), o: Options{Dir: t.TempDir()}}
	time.AfterFunc(4*openLimit, func() { close(tpl.done) })
	if r, err := d.Open(context.Background(), "frontend"); err != nil || r.SessionID == "" {
		t.Errorf("open while its template is built for longer than the limit: %+v, %v", r, err)
	}
}

// stubbornTemplates are slowTemplates whose build takes a moment to end when
// it's cancelled, as a VM's does.
type stubbornTemplates struct {
	slowTemplates
	end chan struct{}
}

func (s stubbornTemplates) Build(ctx context.Context, p spec.TemplatePlan) error {
	err := s.slowTemplates.Build(ctx, p)
	if err != nil {
		<-s.end
	}
	return err
}

// Started again, or opened, while a stop still ends its start, an agent comes
// up. (It was said to be up already, and stayed stopped.)
func TestStartedAgainWhileItStops(t *testing.T) {
	for _, how := range []string{"up", "open"} {
		t.Run(how, func(t *testing.T) {
			root := t.TempDir()
			m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  frontend: { path: "+root+" }\n"), "/home/me")
			if err != nil {
				t.Fatal(err)
			}
			tpl := stubbornTemplates{slowTemplates{make(chan struct{})}, make(chan struct{})}
			b, err := broker.New(broker.Config{Dir: t.TempDir(), Mesh: m, VM: fake.NewVM(), Rex: fake.NewRex(), Templates: tpl, Harness: &fake.Harness{}})
			if err != nil {
				t.Fatal(err)
			}
			if err := b.Start(); err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			ctx := context.Background()
			d := &Daemon{Broker: b, started: time.Now(), log: slog.New(slog.DiscardHandler), o: Options{Dir: t.TempDir()}}
			if _, err := d.Up(ctx, []string{"frontend"}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return d.stateOf(ctx, "frontend") == state.Building })
			if err := d.Stop(ctx, "frontend"); err != nil {
				t.Fatal(err)
			}
			if !b.Stopping("frontend") {
				t.Fatal("the stop is over already")
			}
			if r, err := d.OpenRunning(ctx, "frontend"); err != nil || !r.NotRunning {
				t.Errorf("opened by itself: %+v, %v", r, err)
			}
			opened := make(chan error, 1)
			if how == "up" {
				if res, err := d.Up(ctx, []string{"frontend"}); err != nil || res["frontend"] != "starting" {
					t.Errorf("up: %v, %v", res, err)
				}
				opened <- nil
			} else {
				go func() {
					_, err := d.Open(ctx, "frontend")
					opened <- err
				}()
				waitFor(t, func() bool { return !b.Stopping("frontend") })
			}
			close(tpl.done)
			close(tpl.end)
			if err := <-opened; err != nil {
				t.Error(err)
			}
			waitFor(t, func() bool { _, ok := d.AgentBlock("frontend"); return ok })
		})
	}
}

// TestUpDown drives the lifecycle methods over fake drivers: up starts
// only resident agents, a running agent is left alone, down stops them.
func TestUpDown(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"frontend", "backend"} {
		os.MkdirAll(filepath.Join(root, p), 0o755)
	}
	m, err := config.ParseMesh("mesh.yaml", []byte(`projects:
  frontend: { path: `+root+`/frontend }
  backend: { path: `+root+`/backend, lifecycle: resident }
peers: { frontend: [backend], backend: [frontend] }
`), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	specs, _ := spec.ResolveAll(m)
	tpl := fake.NewTemplates()
	for _, s := range specs {
		tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	}
	vm, rx := fake.NewVM(), fake.NewRex()
	b, err := broker.New(broker.Config{Dir: t.TempDir(), Mesh: m, VM: vm, Rex: rx, Templates: tpl, Harness: &fake.Harness{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	quit := make(chan struct{})
	d := &Daemon{Broker: b, quit: func() { close(quit) }, started: time.Now(), log: slog.New(slog.DiscardHandler), o: Options{Dir: t.TempDir()}}
	ctx := context.Background()

	// Following an agent starts none; asking for one does.
	if r, err := d.OpenRunning(ctx, "frontend"); err != nil || !r.NotRunning || d.stateOf(ctx, "frontend") != state.Stopped {
		t.Fatalf("OpenRunning of a stopped agent: %+v, %v", r, err)
	}
	res, err := d.Up(ctx, nil)
	if err != nil || len(res) != 1 || res["backend"] != "starting" {
		t.Fatalf("up = %v, %v", res, err)
	}
	waitFor(t, func() bool { _, ok := d.AgentBlock("backend"); return ok })
	if res, _ := d.Up(ctx, []string{"backend"}); !strings.HasPrefix(res["backend"], "already") {
		t.Errorf("up of a running agent = %v", res)
	}
	if _, err := d.Up(ctx, []string{"nope"}); err == nil {
		t.Error("up of an unknown agent: no error")
	}
	if r, err := d.OpenRunning(ctx, "backend"); err != nil || r.NotRunning || r.SessionID == "" {
		t.Errorf("OpenRunning of a running agent: %+v, %v", r, err)
	}
	if WasStopped(d.o.Dir) {
		t.Error("stopped before down")
	}
	res, err = d.Down(ctx)
	if err != nil || res["backend"] != "stopped" || res["frontend"] != "stopped already" {
		t.Errorf("down = %v, %v", res, err)
	}
	select {
	case <-quit:
	case <-time.After(2 * time.Second):
		t.Error("down didn't stop the daemon")
	}
	if st := d.stateOf(ctx, "backend"); st != state.Stopped {
		t.Errorf("backend after down: %s", st)
	}
	if !WasStopped(d.o.Dir) || !AllStopped(d.o.Dir) {
		t.Error("down isn't remembered: an app would take the daemon as crashed")
	}
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	for range 200 {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

// open of an agent whose start fails says why at once (not after its
// 5-minute wait), and the daemon's hub streams the start's progress.
func TestOpenStartFailure(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  backend: { path: "+root+"/backend }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	specs, _ := spec.ResolveAll(m)
	tpl := fake.NewTemplates()
	for _, s := range specs {
		tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	}
	vm := fake.NewVM()
	vm.Fail["create"] = errors.New("no space left")
	var logBuf bytes.Buffer
	lg := slog.New(slog.NewJSONHandler(&logBuf, nil))
	hub := &progress.Hub{Log: lg}
	b, err := broker.New(broker.Config{Dir: t.TempDir(), Mesh: m, VM: vm, Rex: fake.NewRex(), Templates: tpl, Harness: &fake.Harness{}, Progress: hub})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := &Daemon{Broker: b, quit: func() {}, started: time.Now(), log: lg, hub: hub}
	events, cancel := d.SubscribeEvents([]string{"backend"})
	defer cancel()
	start := time.Now()
	_, err = d.Open(context.Background(), "backend")
	// Out of disk space is deterministic: not retried until there's room.
	if err == nil || !strings.Contains(err.Error(), "start failed: no space left") || !strings.Contains(err.Error(), "isn't retried until that's fixed") || !strings.Contains(err.Error(), "agentyard clean") {
		t.Fatalf("open: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("open took %v to fail", time.Since(start))
	}
	var last, state progress.Event
	for len(events) > 0 {
		e := <-events
		if e.Spawn() {
			last = e
		} else {
			state = e
		}
	}
	if last.Op != progress.OpOpen || last.Step != progress.StepVM || last.Status != progress.Fail {
		t.Errorf("last event: %+v", last)
	}
	if state.Msg != "error (no_disk_space)" {
		t.Errorf("state event: %+v", state)
	}
	if !strings.Contains(logBuf.String(), `"step":"vm","status":"fail"`) {
		t.Errorf("daemon log:\n%s", logBuf.String())
	}
}

// fakeDaemon is a Daemon over fake drivers, wired the way Run wires the
// real one: mesh.yaml in its home, every spawn resolving through a reload.
func fakeDaemon(t *testing.T, meshText string) (*Daemon, string) {
	t.Helper()
	return fakeDaemonRex(t, meshText, fake.NewRex())
}

// fakeDaemonRex is fakeDaemon on the given fake Rex.
func fakeDaemonRex(t *testing.T, meshText string, rex *fake.Rex) (*Daemon, string) {
	t.Helper()
	return fakeDaemonOn(t, meshText, fake.NewVM(), rex)
}

func fakeDaemonOn(t *testing.T, meshText string, vm driver.VM, rex *fake.Rex) (*Daemon, string) {
	t.Helper()
	home := t.TempDir()
	path := config.MeshFile(home)
	if err := os.WriteFile(path, []byte(meshText), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp, _, _ := stampOf(path)
	m, err := config.LoadMesh(path, "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{o: Options{Dir: home, UserHome: "/home/me"}, quit: func() {}, started: time.Now(), log: slog.New(slog.DiscardHandler), meshStamp: stamp, hub: &progress.Hub{}, ctx: t.Context()}
	b, err := broker.New(broker.Config{Dir: home, Mesh: m, VM: vm, Rex: rex, Templates: allTemplates{}, Harness: &fake.Harness{}, Progress: d.hub,
		Resolve: func(addr string) (*spec.Spec, error) { d.ReloadConfig(); return spec.Resolve(d.Broker.Mesh(), addr) }})
	if err != nil {
		t.Fatal(err)
	}
	d.Broker = b
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return d, path
}

// allTemplates has every template.
type allTemplates struct{}

func (allTemplates) Have(context.Context, spec.TemplatePlan) (bool, error) { return true, nil }
func (allTemplates) Build(context.Context, spec.TemplatePlan) error        { return nil }

// rewrite replaces a file so that its stamp surely changes.
func rewrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Duration(len(text)) * time.Second)
	os.Chtimes(path, later, later)
}

// B1: a project added to mesh.yaml while the daemon runs can be started
// at once; a mesh.yaml that doesn't parse keeps the last good mesh and
// says why (in errors and in status) until it's fixed.
func TestReloadMesh(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"backend", "docs"} {
		os.MkdirAll(filepath.Join(root, p), 0o755)
	}
	one := "projects:\n  backend: { path: " + root + "/backend }\n"
	d, path := fakeDaemon(t, one)
	ctx := context.Background()
	if _, err := d.Up(ctx, []string{"docs"}); err == nil || !strings.Contains(err.Error(), `no local agent "docs"`) || !strings.Contains(err.Error(), "(agents: backend)") {
		t.Fatalf("up docs before the edit: %v", err)
	}
	rewrite(t, path, one+"  docs: { path: "+root+"/docs }\n")
	d.ReloadConfig()
	if res, err := d.Up(ctx, []string{"docs"}); err != nil || res["docs"] != "starting" {
		t.Fatalf("up docs after the edit: %v %v", res, err)
	}
	waitFor(t, func() bool { _, ok := d.AgentBlock("docs"); return ok })
	// The reloaded mesh still knows its home, so docs's VM has the
	// home's prefix (the test's home isn't the default one).
	if s, err := d.specOf("docs"); err != nil {
		t.Error(err)
	} else if !testkit.HomePrefix.MatchString(s.VMName()) {
		t.Errorf("docs's VM after a reload is %q", s.VMName())
	}

	rewrite(t, path, "projects:\n  backend: { path: "+root+"/backend, modle: x }\n")
	d.ReloadConfig()
	if i := d.Info(); !strings.Contains(i.MeshError, "modle") || i.RepoError {
		t.Errorf("status mesh error = %q, of a repo %v", i.MeshError, i.RepoError)
	}
	if _, err := d.specOf("nope"); err == nil || !strings.Contains(err.Error(), "the last edit of mesh.yaml didn't load") {
		t.Errorf("specOf with a bad mesh: %v", err)
	}
	if _, err := d.specOf("docs"); err != nil {
		t.Errorf("the last good mesh is gone: %v", err)
	}
	rewrite(t, path, one)
	d.ReloadConfig()
	if e := d.Info().MeshError; e != "" {
		t.Errorf("mesh error after the fix = %q", e)
	}
	// A project's own file is its agent's to write: it isn't mesh.yaml's fault.
	own := filepath.Join(root, "backend", ".agentyard.yaml")
	rewrite(t, own, "nosuchkey: 1\n")
	rewrite(t, path, one+"# again\n")
	d.ReloadConfig()
	if i := d.Info(); !strings.Contains(i.MeshError, "nosuchkey") || !i.RepoError {
		t.Errorf("a bad .agentyard.yaml: %q, of a repo %v", i.MeshError, i.RepoError)
	}
	os.Remove(own)
	rewrite(t, path, one)
	d.ReloadConfig()
	// docs left the mesh but still runs: stop and down still reach it.
	if _, err := d.specOf("docs"); err == nil || !strings.Contains(err.Error(), "was removed") {
		t.Errorf("specOf a removed running agent: %v", err)
	}
	if msg := d.shutdownMsg(); msg != "shutting down; 1 agent(s) keep running (docs): the next daemon adopts them" {
		t.Errorf("shutdown msg = %q", msg)
	}
	res, err := d.Down(ctx)
	if err != nil || res["docs"] != "stopped" {
		t.Errorf("down = %v, %v", res, err)
	}
	if msg := d.shutdownMsg(); msg != "shutting down after agentyard down: every agent is stopped" {
		t.Errorf("shutdown msg after down = %q", msg)
	}
}

// A mesh.yaml that's gone, empty or unreadable for a moment, as while an
// editor writes it, takes no agent out of the mesh.
func TestReloadMeshGone(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	one := "projects:\n  backend: { path: " + root + "/backend }\n"
	d, path := fakeDaemon(t, one)
	still := func(when string) {
		t.Helper()
		d.ReloadConfig()
		if len(d.Broker.Mesh().Projects) != 1 || !d.Broker.Has("backend") {
			t.Fatalf("%s: backend is gone", when)
		}
	}
	os.Remove(path)
	still("removed")
	os.Mkdir(path, 0o700)
	still("a folder")
	if e := d.Info().MeshError; e == "" {
		t.Error("a folder: no error in status")
	}
	os.Remove(path)
	rewrite(t, path, "")
	still("empty")
	rewrite(t, path, one)
	still("back, as it was")
	if e := d.Info().MeshError; e != "" {
		t.Errorf("back, as it was: %s", e)
	}
	rewrite(t, path, one+"# back\n")
	still("back")
	if e := d.Info().MeshError; e != "" {
		t.Errorf("back: %s", e)
	}
	os.Remove(path)
	still("removed again")
	d.meshGone = time.Now().Add(-goneAfter)
	d.ReloadConfig()
	if len(d.Broker.Mesh().Projects) != 0 {
		t.Error("removed for good: backend is still in the mesh")
	}
}

// up on an agent that runs, but takes no task, says why and what to do.
func TestAlreadyUp(t *testing.T) {
	for _, c := range []struct {
		l    registry.Live
		want string
	}{
		{registry.Live{State: state.Idle}, "already idle"},
		{registry.Live{State: state.Error, StartError: "402 Payment Required."}, "already error: its last turn failed: 402 Payment Required. It takes tasks again a minute after that; agentyard open web shows it"},
		{registry.Live{State: state.Error}, "already error: its last turn failed. It takes tasks again a minute after that; agentyard open web shows it"},
		{registry.Live{State: state.Error, StateReason: state.ReasonStartTimeout, StartError: "Pick a theme"}, "already error: its harness is running, but hasn't said that it's ready; its window shows: Pick a theme. agentyard open web shows it; agentyard restart web starts it again"},
		{registry.Live{State: state.Blocked, StateReason: state.ReasonSignIn}, "already blocked: it waits for you to sign in: agentyard open web"},
		{registry.Live{State: state.Blocked}, "already blocked: it waits for your answer: agentyard open web"},
	} {
		if got := alreadyUp("web", c.l.State, c.l); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.l, got, c.want)
		}
	}
	if got := broker.OnHost("already blocked: it waits for your answer: agentyard open web", "web", "far"); !strings.HasSuffix(got, "agentyard open web@far") {
		t.Errorf("on another machine: %q", got)
	}
}
