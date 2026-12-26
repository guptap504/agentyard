// Package relay connects a dev container (isolation: devcontainer) with
// the daemon, over one byte stream: the stdio of `<engine> exec -i
// <container> agentyard guest relay`. A container has no network
// (--network=none), and a host socket mounted into it doesn't work
// everywhere (OrbStack and Docker Desktop don't pass macOS sockets
// through), so everything the agent needs from the host rides here,
// multiplexed with yamux, one stream per connection:
//
//   - hook: the agent socket (/run/agentyard.sock in the container), which
//     its hooks and MCP server dial.
//   - egress: its HTTPS proxy (127.0.0.1:<port> in the container), served
//     by the daemon's swap proxy with the agent's allowlist.
//   - port <n>: a forwarded port, opened by the host's listener, dialled
//     to 127.0.0.1:<n> in the container.
//   - ssh: the agent's SSH agent socket (GuestSSH in the container), the
//     daemon's filter in front of the user's keys; refused when the
//     agent has no SSH keys.
//   - ports: the guest's news of what listens on TCP inside, one JSON
//     line (a []driver.ListenPort) at each change, on one stream the
//     guest keeps open. The host can then dial any of them (port <n>)
//     for a forward the user opens, without a published port.
//
// A smolvm VM has its socket, egress and published ports from smolvm
// itself, so its relay carries only ports, port <n> and answer (GuestPorts,
// over `smolvm machine exec -i`):
//
//   - answer: a request to harness.GuestAnswerURL, on the guest's loopback,
//     which the daemon answers for a harness whose service the VM can't
//     reach itself (harness.Auth.GuestAnswers). An agent with none gets a
//     closed connection.
//
// Each stream starts with one line naming what it is for.
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/ports"
	"github.com/hashicorp/yamux"
)

// Stream kinds.
const (
	KindHook   = "hook"
	KindEgress = "egress"
	KindPort   = "port"
	KindSSH    = "ssh"
	KindPorts  = "ports"
	KindAnswer = "answer"
)

// portsEvery is how often the guest looks at what listens (a scan of
// /proc/net is a few reads).
var portsEvery = time.Second

// watchPorts is ports.Watch (tests replace it: off Linux it can't run).
var watchPorts = ports.Watch

// GuestSSH is where the container reaches its SSH agent
// (sshagent.GuestSocket).
var GuestSSH = "/run/agentyard-ssh.sock"

func config(log *slog.Logger) *yamux.Config {
	c := yamux.DefaultConfig()
	c.LogOutput = nil
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c.Logger = slogAdapter{log}
	c.EnableKeepAlive = true
	c.KeepAliveInterval = 15 * time.Second
	return c
}

// Guest is the container's end: it listens on sock (the agent socket) and
// on proxy (the HTTPS proxy address), and sends each connection to the
// host; streams the host opens are dialled to the port they name, on
// loopback. It returns when the session ends (the host went away).
func Guest(ctx context.Context, rw io.ReadWriteCloser, sock, proxy string, log *slog.Logger) error {
	sess, err := yamux.Client(rw, config(log))
	if err != nil {
		return err
	}
	defer sess.Close()
	// The proxy port first: while another relay holds it, this one must
	// leave that relay's agent socket alone (closing a listener removes
	// its path, which would be the other relay's socket by then).
	egress, err := net.Listen("tcp", proxy)
	if err != nil {
		return fmt.Errorf("relay: %s: %w", proxy, err)
	}
	defer egress.Close()
	_ = os.Remove(sock)
	hook, err := net.Listen("unix", sock)
	if err != nil {
		return fmt.Errorf("relay: %s: %w", sock, err)
	}
	defer hook.Close()
	// Every process in the container is the agent, whatever its uid.
	_ = os.Chmod(sock, 0o666)
	go forward(hook, sess, KindHook)
	go forward(egress, sess, KindEgress)
	_ = os.Remove(GuestSSH)
	if sshLn, err := net.Listen("unix", GuestSSH); err == nil {
		_ = os.Chmod(GuestSSH, 0o666)
		defer sshLn.Close()
		go forward(sshLn, sess, KindSSH)
	} else if log != nil {
		log.Warn("relay: no SSH agent socket", "path", GuestSSH, "error", err)
	}
	return serveGuest(ctx, sess, log)
}

// answerEvery is how often GuestPorts tries again for its answer address,
// while another process (the relay it replaces, ending) holds it.
var answerEvery = 200 * time.Millisecond

// GuestPorts is a VM's end of its relay: what listens inside, the host's
// connections to it, and what the daemon answers itself, on answer (an
// address on loopback).
func GuestPorts(ctx context.Context, rw io.ReadWriteCloser, answer string, log *slog.Logger) error {
	sess, err := yamux.Client(rw, config(log))
	if err != nil {
		return err
	}
	defer sess.Close()
	ln, err := net.Listen("tcp", answer)
	if err == nil {
		defer ln.Close()
		go forward(ln, sess, KindAnswer)
	} else {
		// The ports news doesn't wait for it.
		go func() {
			for {
				select {
				case <-sess.CloseChan():
					return
				case <-time.After(answerEvery):
				}
				if ln, err := net.Listen("tcp", answer); err == nil {
					go func() { <-sess.CloseChan(); ln.Close() }()
					forward(ln, sess, KindAnswer)
					return
				}
			}
		}()
	}
	return serveGuest(ctx, sess, log)
}

// serveGuest sends the host what listens inside as it changes, and dials
// each port the host opens a stream to, on loopback, until the session
// ends.
func serveGuest(ctx context.Context, sess *yamux.Session, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		sess.Close()
	}()
	// It ends with the session: nothing of a guest outlives serveGuest.
	sent := make(chan struct{})
	go func() { defer close(sent); sendPorts(ctx, sess, log) }()
	defer func() { cancel(); <-sent }()
	for {
		st, err := sess.Accept()
		if err != nil {
			return nil // the host closed the session
		}
		go func() {
			kind, arg, err := readHeader(st)
			if err != nil || kind != KindPort {
				st.Close()
				return
			}
			port, err := strconv.Atoi(arg)
			if err != nil || port <= 0 || port > 65535 {
				st.Close()
				return
			}
			c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 5*time.Second)
			if err != nil {
				st.Close()
				return
			}
			splice(st, c)
		}()
	}
}

// sendPorts watches what listens inside and writes each change to one
// ports stream. Its own sockets (the egress proxy) aren't the sandbox's.
func sendPorts(ctx context.Context, sess *yamux.Session, log *slog.Logger) {
	st, err := sess.Open()
	if err != nil {
		return
	}
	defer st.Close()
	if _, err := io.WriteString(st, KindPorts+"\n"); err != nil {
		return
	}
	enc := json.NewEncoder(st)
	err = watchPorts(ctx, portsEvery, os.Getpid(), func(ps []driver.ListenPort) {
		if err := enc.Encode(ps); err != nil {
			st.Close()
		}
	})
	if err != nil && !errors.Is(err, context.Canceled) && log != nil {
		log.Warn("relay: can't watch the ports listening here", "error", err)
	}
}

// forward sends each connection ln accepts to the other end, as kind.
func forward(ln net.Listener, sess *yamux.Session, kind string) {
	for {
		c, err := listen.Next(ln)
		if err != nil {
			return
		}
		go func() {
			st, err := sess.Open()
			if err != nil {
				c.Close()
				return
			}
			if _, err := io.WriteString(st, kind+"\n"); err != nil {
				c.Close()
				st.Close()
				return
			}
			splice(st, c)
		}()
	}
}

// Host is the daemon's end of one container's relay.
type Host struct {
	// Hook dials the agent socket.
	Hook func() (net.Conn, error)
	// Egress serves one connection to the agent's HTTPS proxy.
	Egress func(net.Conn)
	// SSH dials the agent's SSH agent socket (nil: it has none).
	SSH func() (net.Conn, error)
	// Ports are host:guest pairs; the host side listens on loopback.
	Ports [][2]int
	// OnPorts takes the guest's news of what listens inside (nil: none
	// wanted).
	OnPorts func([]driver.ListenPort)
	// Answer serves one connection to the guest's answer address (nil:
	// this agent has none, and it's closed).
	Answer func(net.Conn)
	// Up is called when the guest's news stream opens: what the guest end
	// listens on is listening by then.
	Up func()
	// Session is told how to dial a port inside once the session is up,
	// and nil once it ends.
	Session func(dial func(port int) (net.Conn, error))
	Log     *slog.Logger
}

// Serve runs the host end over rw until the session ends or ctx does.
// Ports that can't be listened on are logged and skipped: the agent
// still starts.
func (h Host) Serve(ctx context.Context, rw io.ReadWriteCloser) error {
	log := h.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	sess, err := yamux.Server(rw, config(log))
	if err != nil {
		return err
	}
	defer sess.Close()
	if h.Session != nil {
		h.Session(func(port int) (net.Conn, error) { return dialGuest(sess, port) })
		defer h.Session(nil)
	}
	var lns []net.Listener
	var mu sync.Mutex
	defer func() {
		mu.Lock()
		for _, ln := range lns {
			ln.Close()
		}
		mu.Unlock()
	}()
	for _, p := range h.Ports {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p[0])))
		if err != nil {
			log.Warn("relay: can't forward a port", "port", p[0], "error", err)
			continue
		}
		mu.Lock()
		lns = append(lns, ln)
		mu.Unlock()
		guest := p[1]
		go func() {
			for {
				c, err := listen.Next(ln)
				if err != nil {
					return
				}
				go func() {
					st, err := sess.Open()
					if err != nil {
						c.Close()
						return
					}
					if _, err := fmt.Fprintf(st, "%s %d\n", KindPort, guest); err != nil {
						c.Close()
						st.Close()
						return
					}
					splice(st, c)
				}()
			}
		}()
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-sess.CloseChan():
		}
		sess.Close()
	}()
	for {
		st, err := sess.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		go func() {
			kind, _, err := readHeader(st)
			if err != nil {
				st.Close()
				return
			}
			switch kind {
			case KindHook:
				c, err := h.Hook()
				if err != nil {
					st.Close()
					return
				}
				splice(st, c)
			case KindEgress:
				h.Egress(st)
			case KindAnswer:
				if h.Answer == nil {
					st.Close()
					return
				}
				h.Answer(st)
			case KindPorts:
				defer st.Close()
				if h.Up != nil {
					h.Up()
				}
				dec := json.NewDecoder(st)
				for {
					var ps []driver.ListenPort
					if dec.Decode(&ps) != nil {
						return
					}
					if h.OnPorts != nil {
						h.OnPorts(ps)
					}
				}
			case KindSSH:
				if h.SSH == nil {
					st.Close()
					return
				}
				c, err := h.SSH()
				if err != nil {
					st.Close()
					return
				}
				splice(st, c)
			default:
				st.Close()
			}
		}()
	}
}

// dialGuest opens a stream to 127.0.0.1:port in the guest.
func dialGuest(sess *yamux.Session, port int) (net.Conn, error) {
	st, err := sess.Open()
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintf(st, "%s %d\n", KindPort, port); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// readHeader reads a stream's first line, byte by byte so nothing after
// it is consumed.
func readHeader(c net.Conn) (kind, arg string, err error) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	var b []byte
	one := make([]byte, 1)
	for len(b) < 64 {
		if _, err := io.ReadFull(c, one); err != nil {
			return "", "", err
		}
		if one[0] == '\n' {
			kind, arg, _ = strings.Cut(string(b), " ")
			return kind, arg, nil
		}
		b = append(b, one[0])
	}
	return "", "", errors.New("relay: header too long")
}

// splice copies both ways until both sides end, then closes both. When
// one side ends, the other is told with a half-close (its reader sees
// EOF and can still answer), or a full close where a half-close isn't
// there or fails: on Windows a Unix socket's shutdown can fail, and the
// reader would wait for an EOF that never comes.
func splice(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); !ok || cw.CloseWrite() != nil {
			dst.Close()
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
	a.Close()
	b.Close()
}

// Stdio joins a reader and a writer (a process's stdout and stdin) into
// the stream a session runs over.
type Stdio struct {
	io.Reader
	io.WriteCloser
	OnClose func() error
}

func (s Stdio) Close() error {
	err := s.WriteCloser.Close()
	if s.OnClose != nil {
		err = errors.Join(err, s.OnClose())
	}
	return err
}

type slogAdapter struct{ l *slog.Logger }

func (a slogAdapter) Print(v ...any)                 { a.l.Debug(fmt.Sprint(v...)) }
func (a slogAdapter) Printf(format string, v ...any) { a.l.Debug(fmt.Sprintf(format, v...)) }
func (a slogAdapter) Println(v ...any)               { a.l.Debug(fmt.Sprint(v...)) }
