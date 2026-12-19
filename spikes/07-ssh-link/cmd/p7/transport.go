package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.b.Len() < 64<<10 {
		l.b.Write(p)
	}
	return len(p), nil
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// Conn is one dialed link: the ssh (or local link) process and its pipes.
type Conn struct {
	R         io.Reader
	W         io.WriteCloser
	Proc      *os.Process
	Stderr    *lockedBuf
	Exited    chan struct{}
	ExitErr   error
	closeOnce sync.Once
}

// Close ends the link: close its stdin, SIGTERM, then SIGKILL after 300 ms.
func (c *Conn) Close() {
	c.closeOnce.Do(func() {
		c.W.Close()
		c.Proc.Signal(syscall.SIGTERM)
		select {
		case <-c.Exited:
		case <-time.After(300 * time.Millisecond):
			c.Proc.Kill()
		}
	})
}

// dialExec starts cmd with its own pipes (not StdoutPipe, whose Wait races
// with reads): stdout reaches EOF when the process exits.
func dialExec(cmd *exec.Cmd) (*Conn, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	// stderr through our own pipe too: with an *io.Writer exec.Cmd.Wait waits
	// for EOF on stderr, and a ControlMaster mux client hands its fds to the
	// master, which keeps them open after the client dies, so Wait would hang.
	errR, errW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	eb := &lockedBuf{}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	inR.Close()
	outW.Close()
	errW.Close()
	go func() { io.Copy(eb, errR); errR.Close() }()
	c := &Conn{R: outR, W: inW, Proc: cmd.Process, Stderr: eb, Exited: make(chan struct{})}
	go func() {
		c.ExitErr = cmd.Wait()
		close(c.Exited)
		outR.Close()
	}()
	return c, nil
}

// ---- ssh command lines ----

type SSHOpts struct {
	Port          int
	ServerAlive   int // seconds, 0 = off
	AliveCount    int
	ControlMaster bool
	NoMux         bool // -o ControlPath=none: never ride a user's mux
	TTY           bool // -tt instead of -T (to show why not)
	Identity      string
	RemoteCmd     string
}

func sshArgs(o SSHOpts) []string {
	id := o.Identity
	if id == "" {
		id = filepath.Join(scratch, "id")
	}
	a := []string{"-F", "/dev/null", "-i", id, "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
		"-o", "UserKnownHostsFile=" + filepath.Join(scratch, "known_hosts"), "-o", "StrictHostKeyChecking=accept-new",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "LogLevel=ERROR", "-e", "none",
		"-p", strconv.Itoa(o.Port)}
	if o.TTY {
		a = append(a, "-tt")
	} else {
		a = append(a, "-T")
	}
	if o.ServerAlive > 0 {
		a = append(a, "-o", fmt.Sprintf("ServerAliveInterval=%d", o.ServerAlive), "-o", fmt.Sprintf("ServerAliveCountMax=%d", max(o.AliveCount, 1)))
	} else {
		a = append(a, "-o", "ServerAliveInterval=0")
	}
	if o.ControlMaster {
		a = append(a, "-o", "ControlMaster=auto", "-o", "ControlPath="+filepath.Join(scratch, "cm-%C"), "-o", "ControlPersist=60")
	} else if o.NoMux {
		a = append(a, "-o", "ControlMaster=no", "-o", "ControlPath=none")
	}
	return append(a, "127.0.0.1", o.RemoteCmd)
}

func sshCmd(o SSHOpts) *exec.Cmd {
	c := exec.Command("/usr/bin/ssh", sshArgs(o)...)
	c.Env = append(filteredEnv("SSH_AUTH_SOCK"), "SSH_AUTH_SOCK=")
	return c
}

func filteredEnv(drop string) []string {
	var out []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, drop+"=") {
			out = append(out, e)
		}
	}
	return out
}

// ---- the local daemon's dial loop ----

type Backoff struct {
	Base, Cap time.Duration
}

// Delay for attempt n (n=0 is the first retry after a drop: immediate).
// Exponential with "equal jitter": half fixed, half random.
func (b Backoff) Delay(n int) time.Duration {
	if n == 0 {
		return 0
	}
	d := b.Base << (n - 1)
	if d > b.Cap || d <= 0 {
		d = b.Cap
	}
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

type DropEvent struct {
	At        time.Time
	Cause     string
	Lived     time.Duration
	Reconnect time.Duration // drop → next hello
}

type Local struct {
	D            *Daemon
	PeerID       string
	Mk           func() *exec.Cmd
	Backoff      Backoff
	HelloTimeout time.Duration
	logf         func(string, ...any)

	mu          sync.Mutex
	cur         *Session
	conn        *Conn
	Drops       []DropEvent
	Attempts    []time.Time
	AttemptErrs []string
	Connects    []time.Duration
	Hold        atomic.Bool
	up          chan struct{}
}

func NewLocal(d *Daemon, peerID string, mk func() *exec.Cmd, logf func(string, ...any)) *Local {
	return &Local{D: d, PeerID: peerID, Mk: mk, Backoff: Backoff{100 * time.Millisecond, 5 * time.Second},
		HelloTimeout: 10 * time.Second, logf: logf, up: make(chan struct{})}
}

func (l *Local) Current() (*Session, *Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cur, l.conn
}

// WaitUp blocks until a session is up (hello done).
func (l *Local) WaitUp(timeout time.Duration) (*Session, error) {
	dl := time.Now().Add(timeout)
	for time.Now().Before(dl) {
		if s, _ := l.Current(); s != nil && !s.IsClosed() && s.helloDone.Load() {
			return s, nil
		}
		time.Sleep(2 * time.Millisecond)
	}
	return nil, errors.New("link not up")
}

func (l *Local) Loop(ctx context.Context) {
	attempt := 0
	var lastDrop time.Time
	for ctx.Err() == nil {
		for l.Hold.Load() && ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
		}
		if d := l.Backoff.Delay(attempt); d > 0 {
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return
			}
		}
		attempt++
		t0 := time.Now()
		l.mu.Lock()
		l.Attempts = append(l.Attempts, t0)
		l.mu.Unlock()
		c, err := dialExec(l.Mk())
		if err != nil {
			l.attemptErr(err.Error())
			continue
		}
		s := NewSession("link", c.R, c.W, c.Close, l.logf)
		go func() {
			<-c.Exited
			s.Close(fmt.Errorf("ssh exited: %v %s", c.ExitErr, strings.TrimSpace(c.Stderr.String())))
		}()
		l.mu.Lock()
		l.cur, l.conn = s, c
		l.mu.Unlock()
		helloed := make(chan struct{})
		var helloAt time.Time
		go func() {
			for !s.helloDone.Load() && !s.IsClosed() {
				time.Sleep(200 * time.Microsecond)
			}
			helloAt = time.Now()
			close(helloed)
		}()
		cause := l.D.RunDialed(ctx, l.PeerID, s, l.HelloTimeout)
		<-helloed
		if s.helloDone.Load() {
			l.mu.Lock()
			l.Connects = append(l.Connects, helloAt.Sub(t0))
			if !lastDrop.IsZero() && len(l.Drops) > 0 {
				l.Drops[len(l.Drops)-1].Reconnect = helloAt.Sub(lastDrop)
			}
			lastDrop = time.Now()
			l.Drops = append(l.Drops, DropEvent{At: lastDrop, Cause: fmt.Sprint(cause), Lived: lastDrop.Sub(helloAt)})
			l.mu.Unlock()
			attempt = 0
		} else {
			l.attemptErr(fmt.Sprint(cause))
		}
		c.Close()
		<-c.Exited
	}
}

func (l *Local) attemptErr(e string) {
	l.mu.Lock()
	l.AttemptErrs = append(l.AttemptErrs, e)
	l.mu.Unlock()
}

// ---- chaos proxy between ssh and sshd ----

type Proxy struct {
	ln           net.Listener
	target       string
	mu           sync.Mutex
	conns        map[*pconn]bool
	hole         chan struct{} // non-nil while black-holed; closed on heal
	oneWay       bool          // hold one direction only
	holdToClient bool          // which one: server→client (true) or client→server
	reject       bool
	bw           int // bytes/s per direction, 0 = unlimited
	Accepted     atomic.Int64
}

type pconn struct{ c, s net.Conn }

func NewProxy(listen, target string) (*Proxy, error) {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	p := &Proxy{ln: ln, target: target, conns: map[*pconn]bool{}}
	go p.accept()
	return p, nil
}

func (p *Proxy) Port() int { return p.ln.Addr().(*net.TCPAddr).Port }

func (p *Proxy) accept() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		rej := p.reject
		p.mu.Unlock()
		if rej {
			c.Close()
			continue
		}
		s, err := net.Dial("tcp", p.target)
		if err != nil {
			c.Close()
			continue
		}
		p.Accepted.Add(1)
		pc := &pconn{c, s}
		p.mu.Lock()
		p.conns[pc] = true
		p.mu.Unlock()
		go p.pipe(pc, c, s, false)
		go p.pipe(pc, s, c, true)
	}
}

func (p *Proxy) pipe(pc *pconn, src, dst net.Conn, toClient bool) {
	buf := make([]byte, 16<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			p.mu.Lock()
			hole, bw := p.hole, p.bw
			if p.oneWay && toClient != p.holdToClient {
				hole = nil
			}
			p.mu.Unlock()
			if hole != nil {
				<-hole // hold the bytes, like a partitioned network
			}
			if bw > 0 {
				time.Sleep(time.Duration(n) * time.Second / time.Duration(bw))
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	p.mu.Lock()
	inHole := p.hole != nil
	p.mu.Unlock()
	if inHole {
		return // a partition: the other side never hears about it; closed on heal
	}
	p.closeConn(pc)
}

func (p *Proxy) closeConn(pc *pconn) {
	pc.c.Close()
	pc.s.Close()
	p.mu.Lock()
	delete(p.conns, pc)
	p.mu.Unlock()
}

// Cut closes every connection at once (both sides see it): like a reset.
func (p *Proxy) Cut() int {
	p.mu.Lock()
	var cs []*pconn
	for pc := range p.conns {
		cs = append(cs, pc)
	}
	p.mu.Unlock()
	for _, pc := range cs {
		p.closeConn(pc)
	}
	return len(cs)
}

// Blackhole stops forwarding without closing anything.
func (p *Proxy) Blackhole() { p.blackhole(false) }

// BlackholeReturn holds only the server→client direction: requests arrive,
// their acks don't. This is what makes a resend a duplicate.
func (p *Proxy) BlackholeReturn() {
	p.blackhole(true)
	p.mu.Lock()
	p.holdToClient = true
	p.mu.Unlock()
}

// BlackholeForward holds only client→server: the remote's replies arrive,
// our acks for them don't, so the remote resends replies.
func (p *Proxy) BlackholeForward() {
	p.blackhole(true)
	p.mu.Lock()
	p.holdToClient = false
	p.mu.Unlock()
}

func (p *Proxy) blackhole(oneWay bool) {
	p.mu.Lock()
	if p.hole == nil {
		p.hole = make(chan struct{})
	}
	p.oneWay = oneWay
	p.mu.Unlock()
}

// Heal ends a black hole. Connections that existed during it are closed,
// the way their stale TCP state dies once packets flow again.
func (p *Proxy) Heal() {
	p.mu.Lock()
	h := p.hole
	p.hole = nil
	p.oneWay = false
	var cs []*pconn
	for pc := range p.conns {
		cs = append(cs, pc)
	}
	p.mu.Unlock()
	for _, pc := range cs {
		p.closeConn(pc)
	}
	if h != nil {
		close(h)
	}
}

func (p *Proxy) SetReject(on bool)    { p.mu.Lock(); p.reject = on; p.mu.Unlock() }
func (p *Proxy) SetBandwidth(bps int) { p.mu.Lock(); p.bw = bps; p.mu.Unlock() }
func (p *Proxy) Close()               { p.ln.Close(); p.Heal(); p.Cut() }
