package relay

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	fmt.Fprintln(c, line)
	b, _ := io.ReadAll(c)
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
	dir, err := os.MkdirTemp("", "relay") // short: a socket path has a length limit
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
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
	go Guest(ctx, a, guestSock, proxy, nil)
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
	if _, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", hostPort)); err == nil {
		t.Error("the port's listener outlived the relay")
	}
}

// A second relay into a sandbox whose relay runs (a command that isn't
// the daemon's started one) finds the proxy port taken and ends, leaving
// the running relay's agent socket where it is: removing it would cut
// the agent's hooks and MCP off from the daemon.
func TestASecondGuestLeavesTheSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "relay")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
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
