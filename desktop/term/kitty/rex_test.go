package kitty

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	xterm "golang.org/x/term"

	"github.com/guptap504/agentyard/desktop/term"
	"github.com/guptap504/agentyard/internal/rexattach"
)

// TestMain also is the program in a Rex block: "relay:addr" copies between
// the block's terminal, in raw mode, and the test.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		if addr, ok := strings.CutPrefix(os.Args[1], "relay:"); ok {
			relay(addr)
			return
		}
	}
	os.Exit(m.Run())
}

func relay(addr string) {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	if _, err := xterm.MakeRaw(int(os.Stdin.Fd())); err != nil {
		fmt.Println(err)
	}
	if runtime.GOOS == "windows" {
		xterm.MakeRaw(int(os.Stdout.Fd()))
	}
	c.Write([]byte("R")) // raw mode is on
	go io.Copy(c, os.Stdin)
	io.Copy(os.Stdout, c)
}

// rexServer is a throwaway server with a home of its own.
type rexServer struct {
	bin, addr, dir string
	cmd            *exec.Cmd
}

func startRexServer(t testing.TB) *rexServer {
	bin := os.Getenv("KITTY_REX")
	if bin == "" {
		p, err := exec.LookPath("rex")
		if err != nil {
			t.Skip("no rex on PATH")
		}
		bin = p
	}
	if out, _ := exec.Command(bin, "-S", "unix:///nonexistent", "--autostart=false", "version").Output(); !strings.HasPrefix(string(out), "rex ") {
		t.Skip("rex isn't Superlogical's")
	}
	base := os.Getenv("KITTY_REX_DIR") // a Unix socket's path is short
	dir, err := os.MkdirTemp(base, "kgp-")
	if err != nil {
		t.Fatal(err)
	}
	s := &rexServer{bin: bin, dir: dir, addr: "unix://" + filepath.Join(dir, "r.sock")}
	if runtime.GOOS == "windows" {
		sum := sha256.Sum256([]byte(dir))
		s.addr = "npipe:////./pipe/kgp-" + hex.EncodeToString(sum[:])[:16]
	}
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test server\n"), 0o600)
	log, _ := os.Create(filepath.Join(dir, "server.log"))
	s.cmd = exec.Command(bin, "-S", s.addr, "server", "run", "--listen", s.addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	s.cmd.Env = append(os.Environ(), "AGENTYARD_HOME="+filepath.Join(dir, "home"), "SMOLVM_DATA_DIR="+filepath.Join(dir, "smolvm"))
	s.cmd.Stdout, s.cmd.Stderr = log, log
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.cmd.Process.Kill()
		s.cmd.Wait()
		log.Close()
		os.RemoveAll(dir)
	})
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := s.run("api", "call", "server.status"); err == nil {
			return s
		}
		if time.Now().After(end) {
			t.Fatal("rex server didn't start")
		}
	}
}

func (s *rexServer) run(args ...string) (string, error) {
	out, err := exec.Command(s.bin, append([]string{"-S", s.addr, "--autostart=false"}, args...)...).CombinedOutput()
	return string(out), err
}

// rexSession is a block that runs the relay, and the attach that shows it.
type rexSession struct {
	s     *rexServer
	label string
	id    string
	conn  net.Conn
	mu    sync.Mutex
	in    bytes.Buffer // what the program read
}

var sessions int

func (s *rexServer) session(t testing.TB) *rexSession {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	exe, _ := os.Executable()
	sessions++
	r := &rexSession{s: s, label: fmt.Sprintf("kgp%d", sessions)}
	out, err := s.run("new", r.label, "--shell=none", "--json", "--", exe, "relay:"+ln.Addr().String())
	if err != nil {
		t.Fatalf("rex new: %v\n%s", err, out)
	}
	var v struct {
		ID string `json:"session_id"`
	}
	json.Unmarshal([]byte(out), &v)
	r.id = v.ID
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
	if r.conn, err = ln.Accept(); err != nil {
		t.Fatalf("the relay didn't connect: %v", err)
	}
	b := make([]byte, 1)
	io.ReadFull(r.conn, b)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := r.conn.Read(buf)
			r.mu.Lock()
			r.in.Write(buf[:n])
			r.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return r
}

func (r *rexSession) program(b []byte) { r.conn.Write(b) }
func (r *rexSession) programIn() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]byte(nil), r.in.Bytes()...)
}
func (r *rexSession) take(n int) { r.mu.Lock(); r.in.Next(n); r.mu.Unlock() }

type tap struct {
	w  *wire
	to io.Writer
}

func (o tap) Write(b []byte) (int, error) {
	o.w.mu.Lock()
	o.w.tap.Write(b)
	o.w.mu.Unlock()
	return o.to.Write(b)
}

// openRex shows the block in a terminal of term, as the app does.
func (h *H) openRex() {
	r, w := h.rex, newWire()
	h.wire = w
	var opts atomic.Pointer[rexattach.Options]
	tm, err := term.New(term.Options{
		Dark: true,
		Target: func(context.Context) (term.Target, error) {
			return term.Target{Addr: r.s.addr, Session: r.label}, nil
		},
		Attach: func(ctx context.Context, o rexattach.Options) (rexattach.Result, error) {
			c, rows, _ := o.Size()
			cw, ch := o.CellSize()
			w.ResizePixels(c, rows, cw, ch)
			opts.Store(&o)
			o.Out = tap{w, o.Out}
			if snap := o.Snapshot; os.Getenv("KITTY_VT") != "" {
				o.Snapshot = nil // as a Rex whose snapshots Ghostty can't read
			} else {
				o.Snapshot = func(b []byte) (bool, error) {
					alt, err := snap(b)
					if err != nil {
						h.t.Errorf("Rex's snapshot was refused: %v", err)
					}
					return alt, err
				}
			}
			return rexattach.Attach(ctx, o)
		},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.term = tm
	h.closeTerm = func() { tm.Close(); <-tm.Done() }
	h.settled = func() {
		if o := opts.Load(); o != nil {
			c, rows, _ := (*o).Size()
			cw, ch := (*o).CellSize()
			w.ResizePixels(c, rows, cw, ch)
		}
	}
	h.view(func() { tm.View().Focus() })
	h.settle()
}

func (r *rexSession) close() {
	r.conn.Close()
	r.s.run("api", "call", "-s", r.id, "session.destroy")
}

// Reattach closes the terminal and shows the block in a new one, as the
// app does when its window reopens.
func (h *H) Reattach() {
	h.closeTerm()
	h.openRex()
}

// TestRex runs the cases through Rex.
func TestRex(t *testing.T) {
	s := startRexServer(t)
	defer func(c RGB) { bg = c }(bg)
	bg = RGB{0x0b, 0x0b, 0x0e} // term's
	runCases(t, "rex", knownRex, func(t testing.TB, h *H) {
		if h.limit != 0 {
			t.Skip("the limit is the plugin's option: TestDirect's")
		}
		h.rex = s.session(t)
		h.openRex()
	})
}

// settle waits until the attach streams, and the block has the view's size.
func (h *H) settle() {
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
		h.settled()
		want := fmt.Sprintf("\x1b[8;%d;%dt", h.wire.rows, h.wire.cols)
		h.mark++
		mark := fmt.Sprintf("mk%d", h.mark)
		h.program([]byte("\x1b[18t\x1b]2;" + mark + "\x07"))
		for range 30 {
			time.Sleep(3 * time.Millisecond)
			if h.term.Title() == mark && strings.Contains(string(h.programIn()), want) {
				h.programTake(len(h.programIn()))
				h.Send("")
				h.Raw()
				return
			}
		}
	}
	h.t.Fatalf("the block never took the view's size: it said %q, title %q", h.programIn(), h.term.Title())
}
