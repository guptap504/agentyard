package relay

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/testkit"
)

// echo serves ln, answering each line with prefix + the line.
func echo(ln net.Listener, prefix string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			l, _ := bufio.NewReader(c).ReadString('\n')
			io.WriteString(c, prefix+l)
		}()
	}
}

func ask(t *testing.T, network, addr, line string) string {
	t.Helper()
	var c net.Conn
	var err error
	for range 50 { // the guest's listeners come up asynchronously
		if c, err = net.Dial(network, addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer c.Close()
	// A relay that never ends the answer fails here, not at go test's
	// timeout.
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintln(c, line)
	if network == "unix" && runtime.GOOS == "windows" {
		// The answer's line, not its end: Windows doesn't always tell a Unix
		// socket's reader of an end that follows the last write at once,
		// closed or half-closed (about 1 in 100 on GitHub's machines; never
		// with TCP, nor on macOS). The relay's end that takes these
		// connections runs in Linux sandboxes only.
		l, err := bufio.NewReader(c).ReadString('\n')
		if err != nil {
			t.Errorf("reading the answer to %q: %v", line, err)
		}
		return l
	}
	b, err := io.ReadAll(c)
	if err != nil {
		t.Errorf("reading the answer to %q: %v", line, err)
	}
	return string(b)
}

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestRelayCarriesHooksEgressAndPorts(t *testing.T) {
	dir := testkit.ShortDir(t)
	agentSock := filepath.Join(dir, "agent.sock")
	hookLn, err := net.Listen("unix", agentSock)
	if err != nil {
		t.Fatal(err)
	}
	defer hookLn.Close()
	go echo(hookLn, "daemon: ")
	sshSock := filepath.Join(dir, "ssh.sock")
	sshLn, err := net.Listen("unix", sshSock)
	if err != nil {
		t.Fatal(err)
	}
	defer sshLn.Close()
	go echo(sshLn, "ssh agent: ")
	old := GuestSSH
	GuestSSH = filepath.Join(dir, "gs.sock")
	defer func() { GuestSSH = old }()
	// The agent's dev server, "in the container".
	devLn, _ := net.Listen("tcp", "127.0.0.1:0")
	defer devLn.Close()
	go echo(devLn, "dev server: ")
	devPort := devLn.Addr().(*net.TCPAddr).Port

	ctx := t.Context()
	a, b := net.Pipe()
	guestSock := filepath.Join(dir, "g.sock")
	proxy := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	hostPort := freePort(t)
	guestDone := make(chan struct{})
	go func() { Guest(ctx, a, guestSock, proxy, nil); close(guestDone) }()
	h := Host{
		Hook: func() (net.Conn, error) { return net.Dial("unix", agentSock) },
		Egress: func(c net.Conn) {
			defer c.Close()
			l, _ := bufio.NewReader(c).ReadString('\n')
			io.WriteString(c, "proxy: "+l)
		},
		Ports: [][2]int{{hostPort, devPort}},
		SSH:   func() (net.Conn, error) { return net.Dial("unix", sshSock) },
	}
	done := make(chan error, 1)
	go func() { done <- h.Serve(ctx, b) }()

	if got := ask(t, "unix", guestSock, "SessionStart"); got != "daemon: SessionStart\n" {
		t.Errorf("hook: %q", got)
	}
	if fi, err := os.Stat(guestSock); err != nil || fi.Mode().Perm() != 0o666 {
		t.Errorf("the agent socket should be any uid's in the container: %v %v", fi.Mode(), err)
	}
	if got := ask(t, "unix", GuestSSH, "list"); got != "ssh agent: list\n" {
		t.Errorf("ssh: %q", got)
	}
	if got := ask(t, "tcp", proxy, "CONNECT api.anthropic.com:443"); !strings.HasPrefix(got, "proxy: CONNECT") {
		t.Errorf("egress: %q", got)
	}
	if got := ask(t, "tcp", fmt.Sprintf("127.0.0.1:%d", hostPort), "GET /"); got != "dev server: GET /\n" {
		t.Errorf("port: %q", got)
	}
	// The container's end going away ends the host's.
	a.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve didn't return when the guest went away")
	}
	// The guest's end returns too, before the next test swaps watchPorts.
	select {
	case <-guestDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Guest didn't return when its stream closed")
	}
	if _, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", hostPort)); err == nil {
		t.Error("the port's listener outlived the relay")
	}
}

// A second relay into a sandbox whose relay runs (a command that isn't
// the daemon's started one) finds the proxy port taken and ends, leaving
// the running relay's agent socket where it is: removing it would cut
// the agent's hooks and MCP off from the daemon.
func TestASecondGuestLeavesTheSocket(t *testing.T) {
	dir := testkit.ShortDir(t)
	old := GuestSSH
	GuestSSH = filepath.Join(dir, "gs.sock")
	defer func() { GuestSSH = old }()
	sock := filepath.Join(dir, "g.sock")
	live, err := net.Listen("unix", sock) // the running relay's
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	go echo(live, "first: ")
	taken, err := net.Listen("tcp", "127.0.0.1:0") // its proxy port
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	a, b := net.Pipe()
	defer b.Close()
	go (&Host{}).Serve(t.Context(), b)
	if err := Guest(t.Context(), a, sock, taken.Addr().String(), nil); err == nil {
		t.Fatal("a second relay started on a taken proxy port")
	}
	if got := ask(t, "unix", sock, "SessionStart"); got != "first: SessionStart\n" {
		t.Errorf("the running relay's socket: %q", got)
	}
}

// What a harness in a VM asks of its own loopback reaches the daemon
// through the relay; with nobody to answer on the host, it's closed.
func TestRelayAnswers(t *testing.T) {
	old := watchPorts
	watched := make(chan struct{}, 2)
	watchPorts = func(ctx context.Context, _ time.Duration, _ int, _ func([]driver.ListenPort)) error {
		<-ctx.Done()
		watched <- struct{}{}
		return ctx.Err()
	}
	run := func(answer func(net.Conn)) (addr string, up chan struct{}, stop func()) {
		ctx, cancel := context.WithCancel(t.Context())
		addr = fmt.Sprintf("127.0.0.1:%d", freePort(t))
		up = make(chan struct{})
		a, b := net.Pipe()
		done := make(chan struct{}, 2)
		go func() { GuestPorts(ctx, a, addr, nil); done <- struct{}{} }()
		h := Host{Answer: answer, Up: func() { close(up) }, OnPorts: func([]driver.ListenPort) {}}
		go func() { h.Serve(ctx, b); done <- struct{}{} }()
		return addr, up, func() { cancel(); a.Close(); b.Close(); <-done; <-done }
	}
	addr, up, stop := run(func(c net.Conn) {
		defer c.Close()
		l, _ := bufio.NewReader(c).ReadString('\n')
		io.WriteString(c, "daemon: "+l)
	})
	select {
	case <-up:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay never said it's up")
	}
	// Up means it listens: no retry here.
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("up, but not listening: %v", err)
	}
	c.Close()
	if got := ask(t, "tcp", addr, "GET /x"); got != "daemon: GET /x\n" {
		t.Errorf("answer: %q", got)
	}
	stop()
	addr, _, stop = run(nil)
	c = nil
	for i := 0; c == nil && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
		c, _ = net.Dial("tcp", addr)
	}
	if c == nil {
		t.Fatal("not listening")
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(c); len(b) != 0 || err != nil && strings.Contains(err.Error(), "timeout") {
		t.Errorf("nobody answers, but got %q %v", b, err)
	}
	c.Close()
	stop()
	<-watched
	<-watched
	watchPorts = old
}

// A VM's relay (GuestPorts) carries only the guest's news of what listens
// inside, as it changes, and the host's own connections to any of those
// ports: a real TCP server "in the sandbox", dialled with no published
// port.
func TestRelayPorts(t *testing.T) {
	devLn, _ := net.Listen("tcp", "127.0.0.1:0")
	defer devLn.Close()
	go echo(devLn, "dev server: ")
	devPort := devLn.Addr().(*net.TCPAddr).Port

	news := make(chan []driver.ListenPort, 1)
	old := watchPorts
	watchPorts = func(ctx context.Context, _ time.Duration, skip int, fn func([]driver.ListenPort)) error {
		if skip != os.Getpid() {
			t.Errorf("the relay's own sockets aren't skipped: %d", skip)
		}
		for {
			select {
			case ps := <-news:
				fn(ps)
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	defer func() { watchPorts = old }()

	ctx := t.Context()
	a, b := net.Pipe()
	guestDone := make(chan struct{})
	go func() { GuestPorts(ctx, a, "127.0.0.1:0", nil); close(guestDone) }()
	got := make(chan []driver.ListenPort, 4)
	dials := make(chan func(int) (net.Conn, error), 4)
	h := Host{OnPorts: func(ps []driver.ListenPort) { got <- ps }, Session: func(d func(int) (net.Conn, error)) { dials <- d }}
	done := make(chan error, 1)
	go func() { done <- h.Serve(ctx, b) }()

	dial := <-dials
	news <- []driver.ListenPort{{Port: devPort, Address: "127.0.0.1", PID: 7, Process: "vite"}}
	select {
	case ps := <-got:
		if len(ps) != 1 || ps[0].Port != devPort || ps[0].Process != "vite" {
			t.Fatalf("ports = %+v", ps)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ports news")
	}
	c, err := dial(devPort)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(c, "GET /")
	reply, _ := io.ReadAll(c)
	if string(reply) != "dev server: GET /\n" {
		t.Errorf("through the relay: %q", reply)
	}
	news <- []driver.ListenPort{}
	if ps := <-got; len(ps) != 0 {
		t.Errorf("after it closed: %+v", ps)
	}
	a.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve didn't return")
	}
	select {
	case <-guestDone:
	case <-time.After(5 * time.Second):
		t.Fatal("GuestPorts didn't return when its stream closed")
	}
	if d := <-dials; d != nil {
		t.Error("the session's dial outlived it")
	}
}
