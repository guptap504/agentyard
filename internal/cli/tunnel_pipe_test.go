package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/testkit"
)

// standInSSH is what this test program does as ssh: it runs the command it's
// given here, over a network that files in dir say things of. "dead": nothing
// gets through, and nobody is told; what was open then stays dead (with a
// machine's name in it: to and from that one only). "old": the
// agentyard there knows no --shared. "slow": how long connecting takes.
func standInSSH(dir string) {
	is := func(what string) bool { _, err := os.Stat(filepath.Join(dir, what)); return err == nil }
	f, err := os.OpenFile(filepath.Join(dir, "runs"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
		f.Close()
	}
	dead := func() bool {
		b, err := os.ReadFile(filepath.Join(dir, "dead"))
		return err == nil && (len(b) == 0 || slices.Contains(os.Args, string(b)))
	}
	if dead() {
		time.Sleep(time.Hour)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "slow")); err == nil {
		d, _ := time.ParseDuration(string(b))
		time.Sleep(d)
	}
	_, cmd, _ := strings.Cut(os.Args[len(os.Args)-1], " pipe ")
	sock, shared := strings.CutPrefix(cmd, "--shared ")
	sock = strings.Trim(sock, `'"`)
	net := &network{dead: dead}
	if shared && !is("old") {
		fmt.Print("Welcome to devbox!\n") // what a login shell may do
		sharePipe(context.Background(), sock, net)
		return
	}
	if shared {
		fmt.Fprintln(os.Stderr, "agentyard: usage: agentyard pipe <socket>\n\nAnother machine's app runs it over ssh; you don't run it yourself.")
		os.Exit(2)
	}
	c, err := dialSocket(context.Background(), sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go io.Copy(c, net)
	io.Copy(net, c)
}

// network is ssh's stdin and stdout, until it's dead.
type network struct{ dead func() bool }

func (n *network) Read(p []byte) (int, error) {
	k, err := os.Stdin.Read(p)
	n.pass()
	return k, err
}

func (n *network) Write(p []byte) (int, error) { n.pass(); return os.Stdout.Write(p) }
func (n *network) Close() error                { return os.Stdout.Close() }

func (n *network) pass() {
	if n.dead() {
		time.Sleep(time.Hour)
	}
}

// devbox is another machine: a Rex server of one session, "s1", with one
// window, "w1", whose terminal sends back what's typed, reached with ssh as
// standInSSH does it.
type devbox struct {
	t    *testing.T
	dir  string // standInSSH's
	sock string

	mu    sync.Mutex
	typed bytes.Buffer
	more  map[chan []byte]bool // the terminals' outputs
}

func newDevbox(t *testing.T) *devbox {
	t.Helper()
	dir := testkit.ShortDir(t)
	d := &devbox{t: t, dir: dir, sock: filepath.Join(dir, "rex.sock"), more: map[chan []byte]bool{}}
	ln, err := net.Listen("unix", d.sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", d.control)
	mux.HandleFunc("/api/data", d.data)
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o700)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ssh := filepath.Join(bin, "ssh")
	if runtime.GOOS == "windows" {
		ssh += ".exe"
	}
	if os.Symlink(self, ssh) != nil {
		b, err := os.ReadFile(self)
		if err == nil {
			err = os.WriteFile(ssh, b, 0o700)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AGENTYARD_TEST_SSH", dir)
	was := forwards
	t.Cleanup(func() { forwards = was })
	forwards = false
	return d
}

// set is there at once and whole: an empty "dead" would be another word.
func (d *devbox) set(what, to string) {
	at := filepath.Join(d.dir, what)
	os.WriteFile(at+".new", []byte(to), 0o600)
	os.Rename(at+".new", at)
}

func (d *devbox) unset(what string) { os.Remove(filepath.Join(d.dir, what)) }

func (d *devbox) runs() int {
	b, _ := os.ReadFile(filepath.Join(d.dir, "runs"))
	return bytes.Count(b, []byte("\n"))
}

func (d *devbox) got() string { d.mu.Lock(); defer d.mu.Unlock(); return d.typed.String() }

// gui is the app's, with devbox in its mesh.
func (d *devbox) gui() (*GUI, Target) {
	home := testkit.ShortDir(d.t)
	os.WriteFile(config.MeshFile(home), []byte("version: 1\nhosts:\n  devbox: { url: ssh://devbox }\n"), 0o600)
	g := &GUI{b: newUIBackend(testEnv(d.t, home, d.t.TempDir(), nil))}
	d.t.Cleanup(g.tunnels.close)
	return g, Target{SessionID: "s1", host: "devbox", remote: d.sock}
}

func (d *devbox) control(w http.ResponseWriter, r *http.Request) {
	proto := r.Header.Get("Sec-WebSocket-Protocol")
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{proto}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	c.Read(ctx) // hello
	c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"`+proto+`"}`))
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		var e struct {
			ID, Method string
			Payload    json.RawMessage
		}
		json.Unmarshal(b, &e)
		p := `{}`
		switch e.Method {
		case "session.attach":
			p = `{"active_window_id":"w1","windows":[{"window_id":"w1","label":"api","focused_block_id":"b1"}]}`
		case "data.connect":
			p = `{"ticket":"` + base64.RawURLEncoding.EncodeToString(make([]byte, 16)) + `"}`
		default:
			if _, data, ok := bytes.Cut(e.Payload, []byte(`"data":"`)); ok {
				data, _, _ = bytes.Cut(data, []byte(`"`))
				d.mu.Lock()
				d.typed.Write(data)
				for m := range d.more {
					m <- data
				}
				d.mu.Unlock()
			}
		}
		out, _ := json.Marshal(map[string]any{"type": "response", "id": e.ID, "payload": json.RawMessage(p)})
		c.Write(ctx, websocket.MessageText, out)
	}
}

func (d *devbox) data(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{r.Header.Get("Sec-WebSocket-Protocol")}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.Read(r.Context()) // the ticket
	ctx := c.CloseRead(context.Background())
	welcome := make([]byte, 32)
	welcome[0] = 0x81
	binary.LittleEndian.PutUint64(welcome[24:], 7)
	c.Write(ctx, websocket.MessageBinary, welcome)
	m := make(chan []byte, 100)
	m <- []byte("GHOSTSNP\x01\x00\x1b_rex1;7;{\"type\":\"resize\",\"cols\":80,\"rows\":24}\x1b\\prompt> ") // a snapshot first, as Rex sends it
	d.mu.Lock()
	d.more[m] = true
	d.mu.Unlock()
	defer func() { d.mu.Lock(); delete(d.more, m); d.mu.Unlock() }()
	for {
		select {
		case b := <-m:
			c.Write(ctx, websocket.MessageBinary, b)
		case <-ctx.Done():
			return
		}
	}
}

// screen is a terminal attached to devbox's window.
type screen struct {
	keys *io.PipeWriter
	done chan error

	mu     sync.Mutex
	out    bytes.Buffer
	unsent []byte
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.out.Write(p)
}

func (s *screen) shows(t *testing.T, what string) {
	t.Helper()
	eventually(t, "the terminal shows "+what, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return strings.Contains(s.out.String(), what)
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not within 20 s: " + what)
		}
	}
}

func attachTo(t *testing.T, to Target) *screen {
	t.Helper()
	in, keys := io.Pipe()
	s := &screen{keys: keys, done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); keys.Close() })
	go func() {
		_, err := rexattach.Attach(ctx, rexattach.Options{Addr: to.Addr, SessionID: to.SessionID, Block: "b1", NoDetach: true, Replace: true, In: in, Out: s,
			Unsent: func(b []byte) { s.mu.Lock(); s.unsent = append(s.unsent, b...); s.mu.Unlock() }})
		s.done <- err
	}()
	return s
}

func ctxFor(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

// Any number of terminals of a machine go over one ssh, and connecting it is
// waited for once.
func TestPipeIsShared(t *testing.T) {
	d := newDevbox(t)
	d.set("slow", "300ms")
	g, at := d.gui()
	start := time.Now()
	var wg sync.WaitGroup
	screens := make([]*screen, 12)
	for i := range screens {
		wg.Go(func() {
			to, err := g.Reach(ctxFor(t, 20*time.Second), at)
			if err != nil {
				t.Error(err)
				return
			}
			screens[i] = attachTo(t, to)
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	for _, s := range screens {
		s.shows(t, "prompt> ")
	}
	t.Logf("%d terminals in %v", len(screens), time.Since(start))
	if n := d.runs(); n != 1 {
		t.Errorf("%d ssh runs for %d terminals", n, len(screens))
	}
	g.tunnels.close()
	for i, s := range screens {
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			t.Fatalf("terminal %d goes on after the app quit", i)
		}
	}
	if _, err := g.Reach(ctxFor(t, 5*time.Second), at); err == nil {
		t.Error("reached after closing")
	}
}

// The network goes away without a word: the check that the daemon's link
// brings about ends the terminals that hang on it, with what was typed
// meanwhile, and as it's back they're on the same session again.
func TestPipeChecked(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(map[bool]string{false: "shared", true: "an older agentyard there"}[old], func(t *testing.T) {
			was := recheckWait
			t.Cleanup(func() { recheckWait = was })
			recheckWait = 300 * time.Millisecond
			d := newDevbox(t)
			if old {
				d.set("old", "")
			}
			g, at := d.gui()
			to, err := g.Reach(ctxFor(t, 20*time.Second), at)
			if err != nil {
				t.Fatal(err)
			}
			s := attachTo(t, to)
			s.shows(t, "prompt> ")
			s.keys.Write([]byte("hey"))
			s.shows(t, "hey")

			d.set("dead", "")
			s.keys.Write([]byte("lost"))
			if err := g.CheckWay(ctxFor(t, time.Second), at); err == nil {
				t.Error("a dead way is fine")
			}
			select {
			case err := <-s.done:
				if err == nil {
					t.Error("the terminal ended without an error")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the terminal hangs on")
			}
			eventually(t, "what was typed is handed back", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return string(s.unsent) == "lost" })

			d.unset("dead")
			if to, err = g.Reach(ctxFor(t, 20*time.Second), at); err != nil {
				t.Fatal(err)
			}
			again := attachTo(t, to)
			again.shows(t, "prompt> ")
			again.keys.Write([]byte("back"))
			again.shows(t, "back")
			if got := d.got(); got != "heyback" {
				t.Errorf("the program got %q", got)
			}
			// One that works isn't touched.
			recheckWait = was // a busy machine may take longer than the 300 ms
			if err := g.CheckWay(ctxFor(t, 20*time.Second), at); err != nil {
				t.Error(err)
			}
			again.keys.Write([]byte("!"))
			again.shows(t, "!")
		})
	}
}

// With no word from the daemon's link the terminals notice by themselves,
// well before ssh does. And so does the agentyard there, which nobody ends.
func TestPipeNotices(t *testing.T) {
	if testing.Short() {
		t.Skip("takes 15 seconds")
	}
	d := newDevbox(t)
	g, at := d.gui()
	to, err := g.Reach(ctxFor(t, 20*time.Second), at)
	if err != nil {
		t.Fatal(err)
	}
	s := attachTo(t, to)
	s.shows(t, "prompt> ")
	there := exec.Command("ssh", "devbox", "agentyard pipe --shared "+d.sock)
	held, err := there.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	said, says, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer said.Close()
	there.Stdout = says
	err = there.Start()
	says.Close()
	if err != nil {
		t.Fatal(err)
	}
	left := make(chan struct{})
	go func() { there.Wait(); close(left) }()
	// It serves once it says so, not when it starts: the stand-in for ssh
	// looks at "dead" as it starts, and one that finds it never connects, so
	// it never leaves either.
	if err := pipeAnswer(said); err != nil {
		t.Fatal("the agentyard there never served: ", err)
	}
	go io.Copy(io.Discard, said)
	if n := d.runs(); n != 2 {
		t.Fatalf("%d ssh runs, not the terminal's and the one here", n)
	}
	// It looks for the other end as the terminals do, but from its own
	// start: it has left that long from now, which can be the time between
	// two looks after the terminals noticed. The rest is for a slow machine.
	cfg := pipeConfig()
	gone := time.Now().Add(cfg.KeepAliveInterval + cfg.ConnectionWriteTimeout + 10*time.Second)
	defer func() {
		select {
		case <-left:
		case <-time.After(time.Until(gone)):
			there.Process.Kill()
			t.Error("the agentyard there stays, with nobody at the other end")
		}
	}()
	d.set("dead", "")
	start := time.Now()
	select {
	case <-s.done:
		t.Logf("noticed after %v", time.Since(start))
	case <-time.After(30 * time.Second): // ssh takes 45
		t.Fatal("the terminal hangs on")
	}
}

// A machine that doesn't answer keeps nobody from the others'.
func TestDeadMachineHoldsNoOther(t *testing.T) {
	d := newDevbox(t)
	g, at := d.gui()
	if _, err := g.Reach(ctxFor(t, 20*time.Second), at); err != nil {
		t.Fatal(err)
	}
	d.set("dead", "other")
	dead := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, err := g.tunnels.rexTunnel(ctx, g.b.env, config.Host{Name: "other", URL: "ssh://other"}, d.sock)
		dead <- err
	}()
	eventually(t, "it's tried", func() bool { return d.runs() == 2 })
	start := time.Now()
	if _, err := g.Reach(ctxFor(t, 5*time.Second), at); err != nil || time.Since(start) > 2*time.Second {
		t.Errorf("devbox: %v after %v", err, time.Since(start))
	}
	cancel()
	if err := <-dead; err == nil {
		t.Error("reached a dead machine")
	}
}

// One whose time is up as it asks a dead machine hasn't reached it.
func TestNotReachedInTime(t *testing.T) {
	d := newDevbox(t)
	g, at := d.gui()
	if _, err := g.Reach(ctxFor(t, 20*time.Second), at); err != nil {
		t.Fatal(err)
	}
	d.set("dead", "devbox")
	if _, err := g.Reach(ctxFor(t, 300*time.Millisecond), at); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Reach: %v", err)
	}
	if err := g.CheckWay(ctxFor(t, 300*time.Millisecond), at); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("CheckWay: %v", err)
	}
}

// Why no terminal shows is said: ssh's own words, or the server's.
func TestPipeSaysWhy(t *testing.T) {
	d := newDevbox(t)
	g, at := d.gui()
	at.remote = filepath.Join(d.dir, "none.sock")
	to, err := g.Reach(ctxFor(t, 20*time.Second), at)
	if err != nil {
		t.Fatal(err)
	}
	s := attachTo(t, to)
	select {
	case err := <-s.done:
		if err == nil || !strings.Contains(err.Error(), "on devbox: ") {
			t.Errorf("no server there: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it hangs")
	}
}
