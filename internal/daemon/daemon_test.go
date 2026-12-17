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

	"github.com/smolmesh/smolmesh/internal/broker"
	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/driver/fake"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/spec"
	"github.com/smolmesh/smolmesh/internal/state"
)

func TestLockPID(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockPID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockPID(dir); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("second lock: %v", err)
	}
	unlock()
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
	src := filepath.Join(t.TempDir(), "smolmesh")
	os.WriteFile(src, []byte("v1"), 0o755)
	o := Options{Dir: dir, GuestBinary: src}
	if err := installGuest(o); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "guest", "smolmesh")
	fi, err := os.Stat(dst)
	if err != nil || fi.Mode().Perm() != 0o755 {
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
	d := &Daemon{Broker: b, mesh: m, specs: specs, quit: func() { close(quit) }, started: time.Now(), log: slog.New(slog.DiscardHandler)}
	ctx := context.Background()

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
	d := &Daemon{Broker: b, mesh: m, specs: specs, quit: func() {}, started: time.Now(), log: lg, hub: hub}
	events, cancel := d.SubscribeEvents([]string{"backend"})
	defer cancel()
	start := time.Now()
	_, err = d.Open(context.Background(), "backend")
	if err == nil || !strings.Contains(err.Error(), "start failed: no space left") || !strings.Contains(err.Error(), "smolmesh log --agent backend") {
		t.Fatalf("open: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("open took %v to fail", time.Since(start))
	}
	var last progress.Event
	for len(events) > 0 {
		last = <-events
	}
	if last.Op != progress.OpOpen || last.Step != progress.StepVM || last.Status != progress.Fail {
		t.Errorf("last event: %+v", last)
	}
	if !strings.Contains(logBuf.String(), `"step":"vm","status":"fail"`) {
		t.Errorf("daemon log:\n%s", logBuf.String())
	}
}
