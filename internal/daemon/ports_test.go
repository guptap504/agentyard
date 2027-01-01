package daemon

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/gitsafe"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/ports"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// The test binary is the fake ssh too (AGENTYARD_FAKE_SSH): it does what
// ssh -N -L 127.0.0.1:<here>:<there> does, over real TCP.
func TestMain(m *testing.M) {
	gitsafe.UnsetEnv() // throwaway repos stay throwaway under a git hook or `git rebase -x`
	if os.Getenv("AGENTYARD_FAKE_SSH") == "1" {
		fakeSSH(os.Args[1:])
		return
	}
	lowBattery = func() bool { return false } // whatever this computer's is at
	os.Exit(m.Run())
}

func fakeSSH(args []string) {
	i := slices.Index(args, "-L")
	if i < 0 || !slices.Contains(args, "ExitOnForwardFailure=yes") || !slices.Contains(args, "-N") {
		fmt.Fprintln(os.Stderr, "fake ssh: not a forward:", args)
		os.Exit(2)
	}
	spec := args[i+1] // 127.0.0.1:<here>:<there>
	bind, target, _ := strings.Cut(strings.TrimPrefix(spec, "127.0.0.1:"), ":")
	if !strings.HasPrefix(spec, "127.0.0.1:") {
		fmt.Fprintln(os.Stderr, "fake ssh: binds", spec)
		os.Exit(2)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+bind)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bind [127.0.0.1]:"+bind+": Address already in use")
		os.Exit(255)
	}
	ports.Serve(ln, func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", target)
	})
}

// echo is a program listening "inside": it says hello and echoes.
func echo(t *testing.T) (port int, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				fmt.Fprintln(c, "hello")
				io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() { ln.Close() }
}

func roundTrip(t *testing.T, port int) {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatalf("dial the forward on %d: %v", port, err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	if l, err := r.ReadString('\n'); l != "hello\n" {
		t.Fatalf("through the forward: %q, %v", l, err)
	}
	fmt.Fprintln(c, "ping")
	if l, err := r.ReadString('\n'); l != "ping\n" {
		t.Fatalf("echo through the forward: %q, %v", l, err)
	}
}

// sandboxVM is the fake VM with a relay into each VM: news of what
// listens in it, and dials to 127.0.0.1:<the test's port for it>.
type sandboxVM struct {
	*fake.VM
	mu    sync.Mutex
	news  func(vm string, ps []driver.ListenPort)
	ports map[int]int // port in the VM → where the test's program listens
	dials int
}

func (v *sandboxVM) OnPorts(fn func(string, []driver.ListenPort)) {
	v.mu.Lock()
	v.news = fn
	v.mu.Unlock()
}

func (v *sandboxVM) DialPort(ctx context.Context, vm string, port int) (net.Conn, error) {
	v.mu.Lock()
	real, ok := v.ports[port]
	v.dials++
	v.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("nothing listens on %d in %s", port, vm)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", real))
}

func (v *sandboxVM) listen(vm string, ps map[int]int, procs map[int]string) {
	v.mu.Lock()
	v.ports = ps
	fn := v.news
	v.mu.Unlock()
	var list []driver.ListenPort
	for p := range ps {
		list = append(list, driver.ListenPort{Port: p, Address: "127.0.0.1", Process: procs[p]})
	}
	fn(vm, list)
}

func portsDaemon(t *testing.T, meshText string, vm driver.VM) *Daemon {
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
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d := &Daemon{o: Options{Dir: home, UserHome: "/home/me"}, quit: func() {}, started: time.Now(), log: slog.New(slog.DiscardHandler), meshStamp: stamp, hub: &progress.Hub{}, ctx: ctx}
	b, err := broker.New(broker.Config{Dir: home, Mesh: m, VM: vm, Rex: fake.NewRex(), Templates: allTemplates{}, Harness: &fake.Harness{}, Progress: d.hub,
		Resolve: func(addr string) (*spec.Spec, error) { d.ReloadConfig(); return spec.Resolve(d.Broker.Mesh(), addr) }})
	if err != nil {
		t.Fatal(err)
	}
	d.Broker = b
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return d
}

// webVM is the test daemon's VM of agent web: its home's prefix first.
func webVM(d *Daemon) string {
	return spec.AgentVM(spec.VMPrefix(d.Broker.Mesh().Dir, d.Broker.Mesh().Home), "web")
}

func portOf(st wire.TabState, port int) *wire.Port {
	for i := range st.Ports {
		if st.Ports[i].Port == port {
			return &st.Ports[i]
		}
	}
	return nil
}

func waitState(t *testing.T, d *Daemon, agent string, ok func(wire.TabState) bool) wire.TabState {
	t.Helper()
	var st wire.TabState
	for range 300 {
		var err error
		st, err = d.TabState(context.Background(), agent)
		if err == nil && ok(st) {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out; last %+v", st)
	return st
}

// A port only inside an agent's VM: never forwarded by itself (that's a
// way in its settings don't have), forwarded on your click through the
// VM's relay to 127.0.0.1 here, remembered, and closed with the port. A
// port its settings publish is on localhost already.
func TestPortsSandbox(t *testing.T) {
	oldSettle := portsSettle
	portsSettle = 10 * time.Millisecond
	t.Cleanup(func() { portsSettle = oldSettle })
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "web"), 0o755)
	vm := &sandboxVM{VM: fake.NewVM()}
	d := portsDaemon(t, "version: 1\nprojects:\n  web: { path: "+root+"/web, lifecycle: resident, ports: [\"8080:3000\"] }\n", vm)
	ctx := context.Background()
	defer d.startPorts(d.ctx)()
	events, unsub := d.hub.Subscribe([]string{"web"})
	defer unsub()
	if _, err := d.Up(ctx, []string{"web"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, ok := d.AgentBlock("web"); return ok })
	// The test's home isn't the default one, so its VM's name has the
	// home's prefix: the daemon's mesh knows its home.
	if !testkit.HomePrefix.MatchString(webVM(d)) {
		t.Fatalf("web's VM is %q, without its home's prefix", webVM(d))
	}

	// Ports there when an agent is first read are no news: these open later.
	waitFor(t, func() bool {
		m := d.ports()
		m.mu.Lock()
		defer m.mu.Unlock()
		_, read := m.views["web"]
		return read
	})

	vite, stopVite := echo(t)
	node, stopNode := echo(t)
	defer stopNode()
	// What a sandboxed program binds is a port number in the VM; the test's
	// listeners stand in for them.
	vm.listen(webVM(d), map[int]int{5173: vite, 3000: node}, map[int]string{5173: "vite", 3000: "node"})
	st := waitState(t, d, "web", func(st wire.TabState) bool { return len(st.Ports) == 2 })
	if p := portOf(st, 5173); p.Reach != "forward" || p.Forward != nil || !p.Sandbox || p.Process != "vite" {
		t.Errorf("an unpublished VM port: %+v", p)
	}
	if p := portOf(st, 3000); p.Reach != "local" || p.URL != "http://localhost:8080" || p.Forward != nil {
		t.Errorf("a published VM port: %+v", p)
	}

	// Activity says so, and nothing is a notification.
	var msgs []string
	timeout := time.After(3 * time.Second)
	for len(msgs) < 2 {
		select {
		case e := <-events:
			if e.Op == progress.OpPorts && e.Step == progress.StepPort {
				msgs = append(msgs, e.Msg)
			}
		case <-timeout:
			t.Fatalf("activity: %q", msgs)
		}
	}
	slices.Sort(msgs)
	if !strings.Contains(msgs[0], "port 3000 opened by node, on localhost:8080") || !strings.Contains(msgs[1], "port 5173 opened by vite in its sandbox") {
		t.Errorf("activity: %q", msgs)
	}

	// You forward it: this machine's 127.0.0.1, through the relay.
	st, err := d.Forward(ctx, control.ForwardParams{Agent: "web", Port: 5173, Open: true})
	if err != nil {
		t.Fatal(err)
	}
	p := portOf(st, 5173)
	if p.Forward == nil || p.Forward.Via != viaRelay || p.Forward.Auto || p.Forward.Local == 0 || p.Forward.Error != "" || p.URL != fmt.Sprintf("http://localhost:%d", p.Forward.Local) {
		t.Fatalf("forwarded: %+v %+v", p, p.Forward)
	}
	roundTrip(t, p.Forward.Local)
	local := p.Forward.Local
	if _, err := d.Forward(ctx, control.ForwardParams{Agent: "web", Port: 3000, Open: true}); err == nil || !strings.Contains(err.Error(), "localhost:8080") {
		t.Errorf("forwarding a published port: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(d.o.Dir, "forwards.json"))
	if !strings.Contains(string(b), `"port": 5173`) {
		t.Errorf("forwards.json: %s", b)
	}

	// The port closes: the forward goes with it, but stays yours, and
	// comes back on the same port here when it listens again.
	stopVite()
	vm.listen(webVM(d), map[int]int{3000: node}, nil)
	waitState(t, d, "web", func(st wire.TabState) bool { return portOf(st, 5173) == nil })
	// The state shows the port gone a moment before its forward stops.
	for deadline := time.Now().Add(5 * time.Second); ; {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", local), time.Second)
		if err != nil {
			break
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Error("the forward outlived its port")
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	vite2, stopVite2 := echo(t)
	defer stopVite2()
	vm.listen(webVM(d), map[int]int{5173: vite2, 3000: node}, nil)
	st = waitState(t, d, "web", func(st wire.TabState) bool { p := portOf(st, 5173); return p != nil && p.Forward != nil })
	if p := portOf(st, 5173); p.Forward.Local != local || p.Forward.Auto {
		t.Errorf("came back as %+v (was on %d)", p.Forward, local)
	}
	roundTrip(t, local)

	// You close it: gone, and forgotten.
	st, err = d.Forward(ctx, control.ForwardParams{Agent: "web", Port: 5173})
	if err != nil || portOf(st, 5173).Forward != nil {
		t.Fatalf("closed: %+v %v", portOf(st, 5173), err)
	}
	b, _ = os.ReadFile(filepath.Join(d.o.Dir, "forwards.json"))
	if strings.Contains(string(b), "5173") {
		t.Errorf("forwards.json after close: %s", b)
	}
}

// An agent of another machine: ssh -L from this machine's 127.0.0.1 to
// the port on that machine's loopback, restarted when ssh dies, and on
// another port here when its own is taken.
func TestPortsSSH(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := sshCommand
	sshCommand = func(ctx context.Context, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Env = append(os.Environ(), "AGENTYARD_FAKE_SSH=1")
		return cmd
	}
	t.Cleanup(func() { sshCommand = old })
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "web"), 0o755)
	d := portsDaemon(t, "version: 1\nhosts:\n  box: { url: \"ssh://me@box\" }\nprojects:\n  web: { path: "+root+"/web }\n  api: { host: box, path: /home/me/api }\n", fake.NewVM())
	m := d.ports()
	defer m.closeAll()

	there, stop := echo(t) // the program on the other machine
	defer stop()
	// Its own port here is taken (by something of yours, say).
	taken, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", there))
	if err == nil {
		defer taken.Close()
	}
	st := wire.TabState{Agent: "api@box", Host: "box", Running: true, Ports: []wire.Port{{Port: there, Address: "0.0.0.0", Process: "vite"}}}
	f := m.open("api@box", st, st.Ports[0], there, true)
	<-f.ready
	local, ferr := m.state(f)
	if ferr != "" || local == 0 || local == there {
		t.Fatalf("forward: local %d (theirs %d), %q", local, there, ferr)
	}
	roundTrip(t, local)

	// Not yours: an automatic forward isn't remembered.
	m.mu.Lock()
	_, kept := m.wanted[fwdKey{"api@box", there}]
	m.mu.Unlock()
	if kept {
		t.Error("an automatic forward was remembered")
	}
	f.stop()
	<-f.done
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", local), time.Second); err == nil {
		c.Close()
		t.Error("the forward's ssh outlived it")
	}
}

// What a forward's ssh gets: this machine's loopback only, no command,
// failing at once when it can't listen.
func TestForwardSSHArgs(t *testing.T) {
	m, err := config.ParseMesh("mesh.yaml", []byte("version: 1\nhosts:\n  box: { url: \"ssh://me@box:2222\" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	args, err := link.ForwardSSHArgs(*m.Host("box"), 5173, "127.0.0.1:5173")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	for _, want := range []string{"-N", "ExitOnForwardFailure=yes", "BatchMode=yes", "-p 2222", "-L 127.0.0.1:5173:127.0.0.1:5173", "-- me@box"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "0.0.0.0") || strings.Contains(got, "GatewayPorts") {
		t.Errorf("a forward on every interface: %s", got)
	}
}
