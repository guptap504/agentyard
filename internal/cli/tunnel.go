package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/npipe"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/sshexec"
)

// Another machine's terminals in the app: its agents' Rex sessions are on
// its own Rex server, which the app reaches through one ssh per machine: an
// ssh -L from a socket here to that server's socket there, or where ssh
// can't do that, agentyard's own over its stdin and stdout (tunnel_pipe.go).
// Nothing listens on a port on either side, and the user's ssh config applies.

type tunnels struct {
	mu   sync.Mutex
	m    map[string]*tunnel       // by host
	busy map[string]chan struct{} // by host: full while its tunnel is made or ended
	over chan struct{}            // closed by close
}

type tunnel struct {
	args   []string // ssh's
	local  string
	cmd    *exec.Cmd
	done   chan struct{} // closed once it's of no use any more
	stderr *strings.Builder
	made   time.Time
	pipe   *pipes // in place of the four above, where ssh can't forward (tunnel_pipe.go)
}

// hold waits for its turn at host's tunnel: only one makes or ends it at a
// time, and a machine that doesn't answer keeps nobody from the others'.
func (t *tunnels) hold(ctx context.Context, host string) (release func(), err error) {
	t.mu.Lock()
	if t.over == nil {
		t.over = make(chan struct{})
	}
	if t.m == nil {
		t.m, t.busy = map[string]*tunnel{}, map[string]chan struct{}{}
	}
	busy, over := t.busy[host], t.over
	if busy == nil {
		busy = make(chan struct{}, 1)
		t.busy[host] = busy
	}
	t.mu.Unlock()
	select {
	case busy <- struct{}{}:
		return func() { <-busy }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-over:
		return nil, errClosing
	}
}

var errClosing = errors.New("agentyard is closing")

// kept is host's tunnel if it's one that args makes, and works as far as is
// known; else it's ended.
func (t *tunnels) kept(host string, args []string) *tunnel {
	t.mu.Lock()
	defer t.mu.Unlock()
	tn := t.m[host]
	if tn == nil {
		return nil
	}
	select {
	case <-tn.done:
	default:
		if slices.Equal(tn.args, args) && (tn.pipe != nil || dialable(tn.local)) {
			return tn
		}
	}
	tn.stop()
	delete(t.m, host)
	return nil
}

// keep has tn as host's tunnel, unless they're closed by now.
func (t *tunnels) keep(host string, tn *tunnel) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-t.over:
		tn.stop()
		return errClosing
	default:
	}
	tn.made = time.Now()
	t.m[host] = tn
	return nil
}

// tunnelRun starts ssh (tests replace it).
var tunnelRun = func(ctx context.Context, args []string, stderr *strings.Builder) (*exec.Cmd, error) {
	cmd := sshexec.Command(context.Background(), args...)
	cmd.Stderr = stderr
	_, err := sshexec.Start(cmd)
	return cmd, err
}

// rexTunnel is a Rex server address here for host's server at remote
// (unix:///…, a path, or host:port, as that machine's daemon says).
func (t *tunnels) rexTunnel(ctx context.Context, env Env, h config.Host, remote string) (string, error) {
	r, err := remoteEndpoint(remote)
	if err != nil {
		return "", err
	}
	release, err := t.hold(ctx, h.Name)
	if err != nil {
		return "", err
	}
	defer release()
	if !forwards || npipe.Is(r) {
		// ssh can't forward a socket from a Windows PC, nor to a
		// Windows machine's named pipe.
		return t.pipeTunnel(ctx, h, r)
	}
	local := tunnelSocket(env.dir(), h.Name)
	args, err := link.TunnelSSHArgs(h, local, r)
	if err != nil {
		return "", err
	}
	if t.kept(h.Name, args) != nil {
		return "unix://" + local, nil
	}
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		return "", err
	}
	stopLeftover(local)
	os.Remove(local)
	tn := &tunnel{args: args, local: local, done: make(chan struct{}), stderr: &strings.Builder{}}
	if tn.cmd, err = tunnelRun(ctx, args, tn.stderr); err != nil {
		return "", fmt.Errorf("ssh to %s for its terminals: %w", h.Name, err)
	}
	if tn.cmd.Process != nil {
		os.WriteFile(local+".pid", []byte(strconv.Itoa(tn.cmd.Process.Pid)), 0o600)
	}
	go func() { tn.cmd.Wait(); close(tn.done) }()
	// Up once the socket answers; ssh exits at once if it can't forward.
	deadline := time.Now().Add(15 * time.Second)
	for !dialable(local) {
		select {
		case <-tn.done:
			why := strings.TrimSpace(tn.stderr.String())
			if why == "" {
				why = "ssh exited"
			}
			return "", fmt.Errorf("reaching %s's terminals over ssh: %s (agentyard attach <agent>@%s works in a terminal)", h.Name, why, h.Name)
		case <-ctx.Done():
			tn.stop()
			return "", ctx.Err()
		case <-t.over:
			tn.stop()
			return "", errClosing
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			tn.stop()
			return "", fmt.Errorf("reaching %s's terminals over ssh: no answer in 15 s", h.Name)
		}
	}
	return "unix://" + local, t.keep(h.Name, tn)
}

// forwards says whether ssh here forwards a unix socket: Windows' doesn't
// (tests try its way elsewhere).
var forwards = runtime.GOOS != "windows"

// tunnelWait is how long a server beyond a tunnel may take to answer, before
// the tunnel is made again (once). Its ssh takes up to a minute to notice
// that the network under it went away, and connects all the same till then.
var tunnelWait = 8 * time.Second

// recheckWait is tunnelWait once the daemon's own link says that something is
// wrong: it has waited for that machine already.
var recheckWait = 3 * time.Second

// drop ends host's tunnel, unless another one was made since at.
func (t *tunnels) drop(ctx context.Context, host string, at time.Time) {
	release, err := t.hold(ctx, host)
	if err != nil {
		return
	}
	defer release()
	t.mu.Lock()
	defer t.mu.Unlock()
	if tn := t.m[host]; tn != nil && !tn.made.After(at) {
		tn.stop()
		delete(t.m, host)
	}
}

// close ends every tunnel (the app quits).
func (t *tunnels) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over == nil {
		t.over = make(chan struct{})
	}
	select {
	case <-t.over:
	default:
		close(t.over)
	}
	for name, tn := range t.m {
		tn.stop()
		delete(t.m, name)
	}
}

func (tn *tunnel) stop() {
	if tn.pipe != nil {
		tn.pipe.close()
		return
	}
	if tn.cmd != nil && tn.cmd.Process != nil {
		tn.cmd.Process.Kill()
	}
	os.Remove(tn.local)
	os.Remove(tn.local + ".pid")
}

// stopLeftover ends the ssh of a tunnel to local that an app before this
// one left running (it was killed, or crashed, before it could end it),
// so tunnels don't pile up. Its pid file says which process; it's only
// stopped if its command line still names the socket (pids are reused).
func stopLeftover(local string) {
	b, err := os.ReadFile(local + ".pid")
	if err != nil {
		return
	}
	os.Remove(local + ".pid")
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 || pid == os.Getpid() {
		return
	}
	// -ww: the whole command line, never cut at a terminal's width.
	out, err := proc.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || !strings.Contains(string(out), local) {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}

// tunnelSocket is where host's tunnel listens here: under the agentyard
// home, or the temp folder when that path is too long for a socket.
func tunnelSocket(home, host string) string {
	p := filepath.Join(home, "run", "rex-"+host+".sock")
	if len(p) > 100 {
		p = filepath.Join(os.TempDir(), fmt.Sprintf("agentyard-%d", os.Getuid()), "rex-"+host+".sock")
	}
	return p
}

// remoteEndpoint is what ssh -L forwards to: a socket path, or host:port.
func remoteEndpoint(addr string) (string, error) {
	switch {
	case npipe.Is(addr):
		return addr, nil // agentyard pipe there takes it as it is
	case strings.HasPrefix(addr, "unix://"):
		u, err := url.Parse(addr)
		if err != nil || u.Path == "" {
			return "", fmt.Errorf("bad Rex server address %q", addr)
		}
		return u.Path, nil
	case strings.HasPrefix(addr, "/"):
		return addr, nil
	case addr == "":
		return "", errors.New("that machine's daemon didn't say where its Rex server is: update its agentyard (Machines, Update)")
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return "", fmt.Errorf("bad Rex server address %q", addr)
	}
	return addr, nil
}

func dialable(sock string) bool {
	c, err := net.DialTimeout("unix", sock, 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
