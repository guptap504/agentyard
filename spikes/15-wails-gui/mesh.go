package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Mesh is the service the frontend calls: agents (Rex sessions) and their
// windows, and attached terminals.
type Mesh struct {
	app  *application.App
	cfg  Config
	next atomic.Int64

	mu       sync.Mutex
	terms    map[string]*term
	activity map[string]*activity  // by session ID
	daemon   map[string]daemonCard // by Rex session label, from agentyard list --watch
	watching map[string]bool       // sessions with an activity watcher
}

// Config is what the app was started with (env), for the frontend.
type Config struct {
	Rex       string `json:"rex"`
	Widget    string `json:"widget"`    // ghostty | xterm
	Transport string `json:"transport"` // stream | events
	Switch    string `json:"switch"`    // keep | repaint
	Theme     string `json:"theme"`     // dark | light
	Bench     string `json:"bench"`     // "" or a bench script name
	Demo      bool   `json:"demo"`      // show the mock remote host group
}

// activity is what a session's windows printed lately: the heuristic state
// for agents the daemon doesn't know (plain shells).
type activity struct {
	last    time.Time
	working bool
	unseen  bool // went working → idle while the user wasn't looking
}

type daemonCard struct {
	Name        string  `json:"name"`
	State       string  `json:"state"`
	RexSession  string  `json:"rex_session"`
	Host        *string `json:"host"`
	StateReason *string `json:"state_reason"`
	Inbox       *struct {
		Queued           int `json:"queued"`
		AwaitingAccept   int `json:"awaiting_accept"`
		AwaitingApproval int `json:"awaiting_approval"`
	} `json:"inbox"`
}

// Window is one of an agent's windows (a tab).
type Window struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Active bool   `json:"active"`
}

// Agent is one row of the sidebar.
type Agent struct {
	ID         string   `json:"id"` // Rex session ID (or mock-…)
	Label      string   `json:"label"`
	Host       string   `json:"host"`  // "" = this machine
	State      string   `json:"state"` // working idle blocked starting error stopped unknown
	Unseen     bool     `json:"unseen"`
	Attention  string   `json:"attention"` // why it needs you ("" = it doesn't)
	Attachable bool     `json:"attachable"`
	Source     string   `json:"source"` // daemon | activity | mock
	Windows    []Window `json:"windows"`
}

func newMesh(cfg Config) *Mesh {
	return &Mesh{cfg: cfg, terms: map[string]*term{}, activity: map[string]*activity{}, daemon: map[string]daemonCard{}, watching: map[string]bool{}}
}

func (m *Mesh) Settings() Config { return m.cfg }

func (m *Mesh) rex(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "rex", append([]string{"-S", m.cfg.Rex, "--autostart=false"}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("rex %v: %s", args, ee.Stderr)
		}
	}
	return out, err
}

// Agents lists the Rex server's sessions, each with its windows and a state.
func (m *Mesh) Agents() ([]Agent, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := m.rex(ctx, "ls", "--json")
	if err != nil {
		return nil, err
	}
	var ls struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &ls); err != nil {
		return nil, err
	}
	agents := make([]Agent, len(ls.Sessions))
	var wg sync.WaitGroup
	for i, s := range ls.Sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := Agent{ID: s.ID, Label: s.Label, Attachable: true, State: "idle", Source: "activity"}
			p, err := rexattach.Look(ctx, rexattach.LookOptions{Addr: m.cfg.Rex, SessionID: s.ID, Version: "p15"})
			if err != nil {
				a.State, a.Attention = "error", err.Error()
			}
			for _, w := range p.Windows {
				a.Windows = append(a.Windows, Window{ID: w.ID, Label: w.Label, Active: w.Active})
			}
			m.watch(s.ID)
			m.mu.Lock()
			if ac := m.activity[s.ID]; ac != nil {
				if ac.working {
					a.State = "working"
				}
				a.Unseen = ac.unseen
			}
			if c, ok := m.daemon[s.Label]; ok {
				a.Source = "daemon"
				a.State = c.State
				if c.State == "blocked" {
					a.Attention = "blocked"
					if c.StateReason != nil {
						a.Attention += ": " + *c.StateReason
					}
				}
				if c.Inbox != nil && c.Inbox.AwaitingAccept+c.Inbox.AwaitingApproval > 0 {
					a.Attention = strconv.Itoa(c.Inbox.AwaitingAccept+c.Inbox.AwaitingApproval) + " task(s) wait for you"
				}
			}
			m.mu.Unlock()
			agents[i] = a
		}()
	}
	wg.Wait()
	sort.SliceStable(agents, func(i, j int) bool { return agents[i].Label < agents[j].Label })
	if m.cfg.Demo {
		agents = append(agents, mockRemote()...)
	}
	return agents, nil
}

// mockRemote is a pretend second host, to show how remote agents group.
func mockRemote() []Agent {
	w := []Window{{ID: "w1", Label: "claude", Active: true}}
	return []Agent{
		{ID: "mock-api", Label: "api", Host: "build-box", State: "blocked", Attention: "blocked: permission prompt", Source: "mock", Windows: w},
		{ID: "mock-docs", Label: "docs", Host: "build-box", State: "working", Source: "mock", Windows: w},
		{ID: "mock-infra", Label: "infra", Host: "build-box", State: "starting", Source: "mock", Windows: w},
		{ID: "mock-ml", Label: "ml", Host: "build-box", State: "error", Attention: "the last turn failed", Source: "mock", Windows: w},
		{ID: "mock-old", Label: "legacy", Host: "build-box", State: "stopped", Source: "mock"},
	}
}

// watch keeps a read-only attach on the session's active window, counting
// output, so every agent's dot moves even when nobody has it open. (The
// production app takes the state from the daemon instead.)
func (m *Mesh) watch(sid string) {
	m.mu.Lock()
	if m.watching[sid] {
		m.mu.Unlock()
		return
	}
	m.watching[sid] = true
	m.activity[sid] = &activity{}
	m.mu.Unlock()
	go func() {
		defer func() { m.mu.Lock(); delete(m.watching, sid); m.mu.Unlock() }()
		w := writerFunc(func(b []byte) (int, error) { m.saw(sid); return len(b), nil })
		rexattach.Attach(context.Background(), rexattach.Options{
			Addr: m.cfg.Rex, SessionID: sid, ReadOnly: true, NoDetach: true, Version: "p15",
			In: blockingReader{}, Out: w,
		})
	}()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

type blockingReader struct{}

func (blockingReader) Read([]byte) (int, error) { select {} }

// saw records output in a session.
func (m *Mesh) saw(sid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.activity[sid]
	if a == nil {
		a = &activity{}
		m.activity[sid] = a
	}
	a.last = time.Now()
	if !a.working {
		a.working = true
		a.unseen = false
	}
}

// settle turns sessions quiet for 2 s from working to idle, marked unseen
// (the frontend clears it if the agent is on screen). It emits
// "agent-done" for toasts.
func (m *Mesh) settle() {
	for range time.Tick(250 * time.Millisecond) {
		var done []string
		m.mu.Lock()
		for sid, a := range m.activity {
			if a.working && time.Since(a.last) > 2*time.Second {
				a.working, a.unseen = false, true
				done = append(done, sid)
			}
		}
		m.mu.Unlock()
		for _, sid := range done {
			m.app.Event.Emit("agent-done", sid)
		}
	}
}

// Seen clears an agent's unseen marker (the user is looking at it).
func (m *Mesh) Seen(sid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.activity[sid]; a != nil {
		a.unseen = false
	}
}

// followDaemon runs `agentyard list --json --watch` and keeps each agent's
// card, so real agents get the daemon's state (blocked, working…).
func (m *Mesh) followDaemon(bin string) {
	for {
		cmd := exec.Command(bin, "list", "--json", "--watch")
		cmd.Env = os.Environ()
		out, err := cmd.StdoutPipe()
		if err == nil && cmd.Start() == nil {
			sc := bufio.NewScanner(out)
			for sc.Scan() {
				var c daemonCard
				if json.Unmarshal(sc.Bytes(), &c) != nil || c.RexSession == "" {
					continue
				}
				m.mu.Lock()
				old := m.daemon[c.RexSession]
				m.daemon[c.RexSession] = c
				m.mu.Unlock()
				if old.State != c.State {
					m.app.Event.Emit("agent-state", map[string]string{"label": c.RexSession, "from": old.State, "to": c.State})
				}
			}
			cmd.Wait()
		}
		time.Sleep(2 * time.Second)
	}
}

// NewShell opens a shell window in the session and returns it. (In the
// production app: the daemon's `agentyard shell`, a shell in the agent's VM.)
func (m *Mesh) NewShell(sid string) (Window, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := m.rex(ctx, "window", "new", "-s", sid, "shell", "--json")
	if err != nil {
		return Window{}, err
	}
	var w struct {
		ID string `json:"window_id"`
	}
	if err := json.Unmarshal(out, &w); err != nil {
		return Window{}, err
	}
	return Window{ID: w.ID, Label: "shell", Active: true}, nil
}

// Open attaches to a window and returns the terminal's ID. Its output
// arrives as "term:<id>" events (transport "events", base64), or on the
// "term" stream after the frontend sends {"id": …} (transport "stream").
// clear paints over the widget (a repaint on switch) instead of scrolling.
func (m *Mesh) Open(sid, window string, cols, rows int, transport string, clear bool) (string, error) {
	if transport != "events" && transport != "stream" {
		return "", fmt.Errorf("transport %q: want events or stream", transport)
	}
	id := "t" + strconv.FormatInt(m.next.Add(1), 10)
	t := &term{
		id: id, session: sid, window: window, transport: transport, app: m.app,
		out: make(chan []byte, 4096), conn: make(chan *application.StreamConn, 1), ready: make(chan struct{}),
		resized: make(chan struct{}, 1), cols: cols, rows: rows,
		opened: time.Now(), done: make(chan struct{}),
		onOut: func() { m.saw(sid) },
	}
	m.mu.Lock()
	m.terms[id] = t
	m.mu.Unlock()
	t.start(m.cfg.Rex, sid, window, clear)
	return id, nil
}

func (m *Mesh) get(id string) *term {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.terms[id]
}

// Ready says the frontend listens for the terminal's events (transport
// "events"): its output starts flowing.
func (m *Mesh) Ready(id string) {
	if t := m.get(id); t != nil {
		t.readyOnce.Do(func() { close(t.ready) })
	}
}

// Input types into a terminal (the events transport's input path).
func (m *Mesh) Input(id, data string) {
	if t := m.get(id); t != nil {
		t.input([]byte(data))
	}
}

func (m *Mesh) Resize(id string, cols, rows int) {
	if t := m.get(id); t != nil && cols > 0 && rows > 0 {
		t.resize(cols, rows)
	}
}

// Close detaches a terminal: the window keeps running in Rex.
func (m *Mesh) Close(id string) {
	m.mu.Lock()
	t := m.terms[id]
	delete(m.terms, id)
	m.mu.Unlock()
	if t != nil {
		t.stop()
	}
}

// TermStats is what Go saw of a terminal, for the bench.
type TermStats struct {
	FirstOutMs float64 `json:"first_out_ms"`
	Bytes      int64   `json:"bytes"`
}

func (m *Mesh) Stats(id string) TermStats {
	t := m.get(id)
	if t == nil {
		return TermStats{}
	}
	return TermStats{FirstOutMs: float64(t.painted.Load()) / 1e6, Bytes: t.bytes.Load()}
}

// Report writes a bench result (JSON from the frontend) to $WAILSGUI_REPORT.
func (m *Mesh) Report(result string) error {
	path := os.Getenv("WAILSGUI_REPORT")
	if path == "" {
		return errors.New("WAILSGUI_REPORT isn't set")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.WriteString(f, result+"\n")
	return err
}

// Quit ends the app (the bench's last step).
func (m *Mesh) Quit() { go func() { time.Sleep(100 * time.Millisecond); m.app.Quit() }() }

// streamHandler serves the "term" stream: the first frame names the
// terminal; then output flows to the frontend and input back.
func (m *Mesh) streamHandler(c *application.StreamConn) {
	defer c.Close()
	var hello struct {
		ID string `json:"id"`
	}
	if err := c.ReceiveJSON(&hello); err != nil {
		return
	}
	t := m.get(hello.ID)
	if t == nil {
		return
	}
	t.conn <- c
	for {
		b, err := c.Receive()
		if err != nil {
			return
		}
		t.input(b)
	}
}
