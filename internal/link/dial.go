package link

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/sshexec"
)

// Conn is one dialled link: a byte stream to the other daemon, plus what
// the transport said when it ended (ssh's exit code and stderr).
type Conn interface {
	io.Reader
	io.Writer
	Close() error
	// Why explains the end of a connection that never got a hello
	// answer: "" when there's nothing to add.
	Why() string
}

// DialFunc opens a link to a host.
type DialFunc func(ctx context.Context, h config.Host) (Conn, error)

// SSHArgs is the ssh command line for a host's link (P7):
//   - -T: a pty echoes the stream back;
//   - BatchMode: fail in milliseconds instead of waiting on a prompt
//     nobody sees;
//   - no ControlMaster: a stuck master hangs redials, and its fd passing
//     hides EOF;
//   - ServerAlive: only a backstop to the app-level ping.
//
// The user's ~/.ssh/config still applies (Host aliases, ProxyJump,
// IdentityFile): command-line -o wins over it.
func SSHArgs(h config.Host) ([]string, error) {
	u, err := url.Parse(h.URL)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return nil, fmt.Errorf("hosts.%s: %q is not an ssh:// URL", h.Name, h.URL)
	}
	args := []string{"-T", "-e", "none",
		"-o", "BatchMode=yes", "-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=10"}
	if p := u.Port(); p != "" {
		args = append(args, "-p", p)
	}
	args = append(args, h.SSHArgs...)
	target := u.Hostname()
	if u.User != nil && u.User.Username() != "" {
		target = u.User.Username() + "@" + target
	}
	return append(args, "--", target, RemoteCommand(h)), nil
}

// AttachSSHArgs is the ssh command line for `agentyard attach` on the
// agent's host: ssh -t, so the host's agentyard gets a terminal, and no
// BatchMode, so ssh may ask for a passphrase. The host's own ssh config
// and hosts: ssh_args apply as for the link.
func AttachSSHArgs(h config.Host, agent, window string, readOnly bool, detachKey string) ([]string, error) {
	u, err := url.Parse(h.URL)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return nil, fmt.Errorf("hosts.%s: %q is not an ssh:// URL", h.Name, h.URL)
	}
	args := []string{"-t", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=10"}
	if p := u.Port(); p != "" {
		args = append(args, "-p", p)
	}
	args = append(args, h.SSHArgs...)
	target := u.Hostname()
	if u.User != nil && u.User.Username() != "" {
		target = u.User.Username() + "@" + target
	}
	bin := h.Agentyard
	if bin == "" {
		bin = "agentyard"
	}
	w := wordFor(h)
	cmd := []string{w(bin), "attach"}
	if h.Home != "" {
		cmd = append(cmd, "--home", w(h.Home))
	}
	if window != "" {
		cmd = append(cmd, "--window", w(window))
	}
	if readOnly {
		cmd = append(cmd, "--read-only")
	}
	if detachKey != "" && detachKey != `ctrl-\` {
		cmd = append(cmd, "--detach-key", w(detachKey))
	}
	cmd = append(cmd, w(agent))
	return append(args, "--", target, strings.Join(cmd, " ")), nil
}

// RunSSHArgs is the ssh command line that runs command, as h's shell
// reads it, on a terminal here (ssh -t): a sign-in there.
func RunSSHArgs(h config.Host, command string) ([]string, error) {
	args, err := AttachSSHArgs(h, "x", "", false, "")
	if err != nil {
		return nil, err
	}
	args[len(args)-1] = command
	return args, nil
}

// TunnelSSHArgs is the ssh command line that forwards local, a unix
// socket here, to remote on the host: its Rex server's socket (or
// host:port), so the app can show that host's terminals. No command runs
// there (-N); a forward that can't be set up fails ssh at once.
func TunnelSSHArgs(h config.Host, local, remote string) ([]string, error) {
	u, err := url.Parse(h.URL)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return nil, fmt.Errorf("hosts.%s: %q is not an ssh:// URL", h.Name, h.URL)
	}
	args := []string{"-N", "-T", "-e", "none",
		"-o", "BatchMode=yes", "-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ExitOnForwardFailure=yes", "-o", "StreamLocalBindUnlink=yes",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=10"}
	if p := u.Port(); p != "" {
		args = append(args, "-p", p)
	}
	args = append(args, h.SSHArgs...)
	target := u.Hostname()
	if u.User != nil && u.User.Username() != "" {
		target = u.User.Username() + "@" + target
	}
	return append(args, "-L", local+":"+remote, "--", target), nil
}

// ForwardSSHArgs is the ssh command line for one forwarded port: this
// machine's 127.0.0.1:local (never every interface) to target on h, a
// host:port there ([::1]:3000 for IPv6) or the path of a socket its
// daemon serves into a sandbox. No command runs there (-N); a forward
// that can't be set up (the port was taken meanwhile) fails ssh at once.
// Windows' OpenSSH does this as well: the local end is TCP.
func ForwardSSHArgs(h config.Host, local int, target string) ([]string, error) {
	u, err := url.Parse(h.URL)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return nil, fmt.Errorf("hosts.%s: %q is not an ssh:// URL", h.Name, h.URL)
	}
	args := []string{"-N", "-T", "-e", "none",
		"-o", "BatchMode=yes", "-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ExitOnForwardFailure=yes", "-o", "ClearAllForwardings=no",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=10"}
	if p := u.Port(); p != "" {
		args = append(args, "-p", p)
	}
	args = append(args, h.SSHArgs...)
	dest := u.Hostname()
	if u.User != nil && u.User.Username() != "" {
		dest = u.User.Username() + "@" + dest
	}
	return append(args, "-L", fmt.Sprintf("127.0.0.1:%d:%s", local, target), "--", dest), nil
}

// PipeSSHArgs are ssh's arguments for `agentyard pipe sock` on h: a
// connection to sock there, over ssh's stdin and stdout, or with shared any
// number of them (--shared). Windows' ssh can't forward a unix socket
// (TunnelSSHArgs), so the app reaches another machine's Rex server this way
// there.
func PipeSSHArgs(h config.Host, sock string, shared bool) ([]string, error) {
	u, err := url.Parse(h.URL)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return nil, fmt.Errorf("hosts.%s: %q is not an ssh:// URL", h.Name, h.URL)
	}
	args := []string{"-T", "-e", "none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"}
	if p := u.Port(); p != "" {
		args = append(args, "-p", p)
	}
	args = append(args, h.SSHArgs...)
	target := u.Hostname()
	if u.User != nil && u.User.Username() != "" {
		target = u.User.Username() + "@" + target
	}
	bin := h.Agentyard
	if bin == "" {
		bin = "agentyard"
	}
	w := wordFor(h)
	cmd := w(bin) + " pipe "
	if shared {
		cmd += "--shared "
	}
	return append(args, "--", target, cmd+w(sock)), nil
}

// RemoteCommand is what sshd runs on the host, through the user's login
// shell (bash, zsh or fish): `agentyard link --stdio --autostart`.
func RemoteCommand(h config.Host) string {
	bin := h.Agentyard
	if bin == "" {
		bin = "agentyard"
	}
	w := wordFor(h)
	parts := []string{w(bin), "link", "--stdio"}
	if !h.NoAutostart {
		parts = append(parts, "--autostart")
	}
	if h.Home != "" {
		parts = append(parts, "--home", w(h.Home))
	}
	return strings.Join(parts, " ")
}

// wordFor is how to quote a word for the shell sshd starts on h: cmd.exe
// on a Windows host (one whose agentyard is a Windows path, as host add
// writes it), else a POSIX shell or fish.
func wordFor(h config.Host) func(string) string {
	if config.IsWindowsPath(h.Agentyard) {
		return WindowsWord
	}
	return shellWord
}

// WindowsWord quotes s for cmd.exe: as it is when nothing in it is
// special there (also what PowerShell runs as a command), else in double
// quotes.
func WindowsWord(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"&|<>^%!()") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// shellWord quotes s for a POSIX shell and fish alike: single quotes, which
// both read literally when s holds no quote or backslash (config refuses
// those). A leading ~/ stays outside the quotes so it expands.
func shellWord(s string) string {
	safe := func(s string) bool {
		for _, r := range s {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+=:,@%", r)) {
				return false
			}
		}
		return true
	}
	if safe(s) {
		return s
	}
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		if safe(rest) {
			return s
		}
		return "~/'" + rest + "'"
	}
	return "'" + s + "'"
}

// SSH dials a host's link with the system ssh.
func SSH(ctx context.Context, h config.Host) (Conn, error) {
	args, err := SSHArgs(h)
	if err != nil {
		return nil, err
	}
	cmd := sshexec.Command(context.Background(), args...)
	return dialExec(cmd, h)
}

// execConn is a link through a child process (ssh): its stdin and stdout
// are the stream.
type execConn struct {
	host    string
	r       *os.File
	w       *os.File
	proc    *os.Process
	stderr  *tailBuf
	exited  chan struct{}
	exitErr error
	once    sync.Once
}

// dialExec starts cmd on pipes of its own. stderr gets its own os.Pipe
// too: with an io.Writer, exec.Cmd.Wait waits for EOF on it, which a mux
// client's master can hold open forever (P7).
func dialExec(cmd *exec.Cmd, h config.Host) (*execConn, error) {
	inW, inR, err := sshexec.Pipe(true)
	if err != nil {
		return nil, err
	}
	outR, outW, err := sshexec.Pipe(false)
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	errR, errW, err := sshexec.Pipe(false)
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{inR, inW, outR, outW, errR, errW} {
			f.Close()
		}
		return nil, fmt.Errorf("starting ssh: %w", err)
	}
	inR.Close()
	outW.Close()
	errW.Close()
	c := &execConn{host: h.Name, r: outR, w: inW, proc: cmd.Process, stderr: &tailBuf{}, exited: make(chan struct{})}
	go func() { io.Copy(c.stderr, errR); errR.Close() }()
	go func() {
		c.exitErr = cmd.Wait()
		close(c.exited)
	}()
	return c, nil
}

func (c *execConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *execConn) Write(p []byte) (int, error) { return c.w.Write(p) }

// Close ends the link: stdin closed, then SIGTERM, then SIGKILL after
// 300 ms.
func (c *execConn) Close() error {
	c.once.Do(func() {
		c.w.Close()
		_ = c.proc.Signal(syscall.SIGTERM)
		select {
		case <-c.exited:
		case <-time.After(300 * time.Millisecond):
			_ = c.proc.Kill()
			<-c.exited
		}
		c.r.Close()
	})
	return nil
}

// Why turns ssh's exit into a sentence: 127 is "agentyard isn't installed
// there", 255 an ssh failure (auth, network), 3 `link --stdio` finding no
// daemon. It waits briefly for the process to exit.
func (c *execConn) Why() string {
	select {
	case <-c.exited:
	case <-time.After(2 * time.Second):
		return ""
	}
	time.Sleep(20 * time.Millisecond) // let the stderr copy finish
	last := c.stderr.lastLine()
	code := -1
	if ee, ok := errors.AsType[*exec.ExitError](c.exitErr); ok {
		code = ee.ExitCode()
	} else if c.exitErr == nil {
		code = 0
	}
	switch code {
	case 127:
		return fmt.Sprintf("agentyard isn't installed on %s, or isn't on its non-interactive PATH: set hosts.%s.agentyard to its absolute path (%s)", c.host, c.host, or(last, "exit 127"))
	case 255:
		return fmt.Sprintf("ssh to %s failed: %s", c.host, or(last, "exit 255"))
	case -1:
		return ""
	}
	if code == 0 && last == "" {
		return "" // nothing to add
	}
	if last != "" {
		return fmt.Sprintf("the link command on %s exited %d: %s", c.host, code, last)
	}
	return fmt.Sprintf("the link command on %s exited %d", c.host, code)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// tailBuf keeps the last 16 KiB written to it.
type tailBuf struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 16<<10 {
		t.b = t.b[len(t.b)-16<<10:]
	}
	return len(p), nil
}

// lastLine is the last non-empty stderr line, minus sshd's BSM audit noise.
func (t *tailBuf) lastLine() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := bytes.Split(bytes.TrimSpace(t.b), []byte("\n"))
	for _, line := range slices.Backward(lines) {
		l := strings.TrimSpace(string(line))
		if l == "" || strings.Contains(l, "BSM audit") {
			continue
		}
		// To show: without what drives a terminal, and not a page of it.
		r := []rune(strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) {
				return -1
			}
			return r
		}, l))
		if len(r) > 300 {
			return string(r[:300]) + "…"
		}
		return string(r)
	}
	return ""
}

// backoff is the wait before reconnect attempt n (n ≥ 1): base × 2ⁿ⁻¹
// with equal jitter, capped. The first retry after a drop is immediate
// (n = 0).
func backoff(n int, base, cap time.Duration) time.Duration {
	if n <= 0 {
		return 0
	}
	d := base
	for i := 1; i < n && d < cap; i++ {
		d *= 2
	}
	d = min(d, cap)
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}
