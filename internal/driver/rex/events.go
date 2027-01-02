package rex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/sys"
)

type ioReadCloser = io.ReadCloser

// rawEvent is one line of `rex events --json`. A session event is wrapped in
// session_event, and a terminal event once more in block_event.
type rawEvent struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type sessionEventPayload struct {
	SessionID string   `json:"session_id"`
	Event     rawEvent `json:"event"`
}

type blockEventPayload struct {
	BlockID string          `json:"block_id"`
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
}

type statusRecord struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Kind  string `json:"kind"`
	App   string `json:"app"`
	Msg   string `json:"msg"` // Rex decodes the base64 itself
}

// procDesc is a process as the terminal's process, ports and
// process_changed describe it.
type procDesc struct {
	PID    int    `json:"pid"`
	Name   string `json:"name"`
	Argv0  string `json:"argv0"`
	Script string `json:"script"`
	Cwd    string `json:"cwd"`
}

func (p procDesc) label() string { return driver.ProcessLabel(p.Script, p.Argv0, p.Name) }

// own says the foreground process p is the block's own program, nothing
// started from it: the block's child (child, when known), a login shell
// (argv0 "-zsh"), or a process with nothing above it in the terminal but
// login(1) (a plain macOS tab).
func (p procDesc) own(ancestors []procDesc, child int) bool {
	if (child != 0 && p.PID == child) || strings.HasPrefix(p.Argv0, "-") {
		return true
	}
	for _, a := range ancestors {
		if a.Name != "login" {
			return false
		}
	}
	return child == 0 || len(ancestors) > 0
}

// portsReply is the terminal's ports method and its ports_changed event.
type portsReply struct {
	Status string `json:"status"`
	Ports  []struct {
		Port     int    `json:"port"`
		Address  string `json:"address"`
		Protocol string `json:"protocol"`
		PID      int    `json:"pid"`
	} `json:"ports"`
	Processes []procDesc `json:"processes"`
	Truncated bool       `json:"truncated"`
	ID        *int64     `json:"id"`
}

// ports are the reply's TCP ports, with their processes' labels.
func (r portsReply) ports() []driver.ListenPort {
	names := map[int]string{}
	for _, p := range r.Processes {
		names[p.PID] = p.label()
	}
	out := []driver.ListenPort{}
	for _, p := range r.Ports {
		if p.Protocol != "tcp" || p.Port <= 0 {
			continue // a protocol we don't know
		}
		out = append(out, driver.ListenPort{Port: p.Port, Address: p.Address, PID: p.PID, Process: names[p.PID]})
	}
	return out
}

// session tracks what one session stream has seen, to tell a person's
// close from a crash.
type sessionTrack struct {
	exited map[string]bool // child_exited seen, by block
}

// translate turns one session-stream line into driver events. done says
// the session is gone (session_destroyed), which ends the stream.
func (d *Driver) translate(line []byte, tr *sessionTrack) (evs []driver.Event, done bool) {
	var ev rawEvent
	if json.Unmarshal(line, &ev) != nil {
		return nil, false
	}
	switch ev.Type {
	case "session_destroyed":
		return nil, true
	case "session_event":
	default:
		return nil, false
	}
	var se sessionEventPayload
	if json.Unmarshal(ev.Payload, &se) != nil {
		return nil, false
	}
	switch se.Event.Type {
	case "block_event":
		var be blockEventPayload
		if json.Unmarshal(se.Event.Payload, &be) != nil {
			return nil, false
		}
		base := driver.Event{SessionID: se.SessionID, Block: be.BlockID}
		switch be.Name {
		case "child_exited":
			var p struct {
				Code int `json:"exit_code"`
			}
			_ = json.Unmarshal(be.Payload, &p)
			tr.exited[be.BlockID] = true
			d.mu.Lock()
			d.exited[be.BlockID] = true
			d.mu.Unlock()
			base.Kind, base.ExitCode = driver.EventChildExited, p.Code
			return []driver.Event{base}, false
		case "program_status_changed":
			var p struct {
				ID     string       `json:"id"`
				Record statusRecord `json:"record"`
			}
			if json.Unmarshal(be.Payload, &p) != nil {
				return nil, false
			}
			base.Kind = driver.EventProgramStatus
			base.Status = driver.ProgramStatus{ID: p.ID, App: p.Record.App, State: p.Record.State, Kind: p.Record.Kind, Msg: p.Record.Msg}
			return []driver.Event{base}, false
		case "title_changed":
			var p struct {
				Title string `json:"title"`
			}
			if json.Unmarshal(be.Payload, &p) != nil {
				return nil, false
			}
			base.Kind, base.Title = driver.EventTitle, p.Title
			return []driver.Event{base}, false
		case "ports_changed":
			var p portsReply
			if json.Unmarshal(be.Payload, &p) != nil {
				return nil, false
			}
			base.Kind = driver.EventPorts
			base.Ports = &driver.TabPorts{Status: p.Status, Ports: p.ports()}
			return []driver.Event{base}, false
		case "process_changed":
			var p struct {
				Foreground *procDesc  `json:"foreground"`
				Ancestors  []procDesc `json:"ancestors"`
			}
			if json.Unmarshal(be.Payload, &p) != nil {
				return nil, false
			}
			base.Kind = driver.EventProcess
			if f := p.Foreground; f != nil {
				base.Foreground = f.label()
				base.ForegroundSelf = f.own(p.Ancestors, 0)
			}
			return []driver.Event{base}, false
		case "progress_report":
			var p struct {
				State    string `json:"state"`
				Progress *int   `json:"progress"`
			}
			if json.Unmarshal(be.Payload, &p) != nil || p.State == "" {
				return nil, false
			}
			base.Kind = driver.EventProgress
			base.Progress = driver.Progress{State: p.State, Percent: -1}
			if p.Progress != nil {
				base.Progress.Percent = min(*p.Progress, 100)
			}
			return []driver.Event{base}, false
		case "bell":
			base.Kind = driver.EventBell
			return []driver.Event{base}, false
		case "pwd_changed":
			base.Kind = driver.EventPwd
			return []driver.Event{base}, false
		case "program_status_removed":
			// state=clear removes a record; it never arrives as a change.
			var p struct {
				IDs []string `json:"ids"`
			}
			if json.Unmarshal(be.Payload, &p) != nil {
				return nil, false
			}
			for _, id := range p.IDs {
				e := base
				e.Kind = driver.EventProgramStatus
				e.Status = driver.ProgramStatus{ID: id, State: "clear"}
				evs = append(evs, e)
			}
			return evs, false
		}
	case "block_created":
		var p struct {
			BlockID string `json:"block_id"`
		}
		if json.Unmarshal(se.Event.Payload, &p) != nil || p.BlockID == "" {
			return nil, false
		}
		return []driver.Event{{Kind: driver.EventBlockCreated, SessionID: se.SessionID, Block: p.BlockID}}, false
	case "window_created":
		var p struct {
			WindowID string `json:"window_id"`
			Label    string `json:"label"`
		}
		if json.Unmarshal(se.Event.Payload, &p) != nil || p.WindowID == "" {
			return nil, false
		}
		return []driver.Event{{Kind: driver.EventWindowCreated, SessionID: se.SessionID, Window: p.WindowID, Label: p.Label}}, false
	case "window_closed":
		var p struct {
			WindowID string `json:"window_id"`
		}
		if json.Unmarshal(se.Event.Payload, &p) != nil || p.WindowID == "" {
			return nil, false
		}
		return []driver.Event{{Kind: driver.EventWindowClosed, SessionID: se.SessionID, Window: p.WindowID}}, false
	case "block_closed":
		var p struct {
			BlockID string `json:"block_id"`
			Reason  string `json:"reason"` // newer servers: request | exit | session
		}
		if json.Unmarshal(se.Event.Payload, &p) != nil {
			return nil, false
		}
		d.mu.Lock()
		exited := tr.exited[p.BlockID] || d.exited[p.BlockID]
		delete(d.blocks, p.BlockID)
		delete(d.exited, p.BlockID)
		d.mu.Unlock()
		delete(tr.exited, p.BlockID)
		byUser := !exited
		if p.Reason == "exit" {
			byUser = false
		}
		return []driver.Event{{Kind: driver.EventBlockClosed, SessionID: se.SessionID, Block: p.BlockID, ByUser: byUser}}, false
	}
	return nil, false
}

// subscription runs one event stream, reconnecting after the server goes
// away. fn is never called after stop returns, except for a call already
// running.
type subscription struct {
	mu      sync.Mutex
	stopped bool
	cancel  context.CancelFunc
}

func (s *subscription) emit(fn func(driver.Event), evs ...driver.Event) bool {
	for _, e := range evs {
		s.mu.Lock()
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return false
		}
		fn(e)
	}
	return true
}

func (s *subscription) stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.cancel()
}

// reconnectBackoff is how long a subscription waits before reopening a
// stream that failed while the server answers (the server's absence is
// waited for in awaitServer, shared by all).
var reconnectBackoff = probeBackoff[1:]

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Watch follows one session's events by ID. After the server restarts, the
// stream is reopened on the same session ID (IDs survive a restart). It ends
// when the session is destroyed: Rex's own stream would stay open forever.
//
// It returns once the server sends events: what happens from then on is told,
// what happened before isn't. The first line says so, the stream's own
// client_connected.
func (d *Driver) Watch(ctx context.Context, sessionID string, fn func(driver.Event)) (func(), error) {
	// Fail now for a session that doesn't exist.
	if _, err := d.view(ctx, sessionID); err != nil {
		return nil, err
	}
	sctx, cancel := context.WithCancel(ctx)
	sub := &subscription{cancel: cancel}
	tr := &sessionTrack{exited: map[string]bool{}}
	started, subscribed := make(chan error, 1), make(chan struct{})
	go func() {
		first := sync.OnceFunc(func() { close(subscribed) })
		defer first()
		for attempt := 0; ; attempt++ {
			out, wait, err := d.run.Stream(sctx, append(d.global(), "events", "-s", sessionID, "--json"))
			if attempt == 0 {
				started <- err
				if err != nil {
					return
				}
			}
			if err == nil {
				attempt = 0
				done := false
				sc := bufio.NewScanner(out)
				sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
				for sc.Scan() {
					first()
					evs, gone := d.translate(sc.Bytes(), tr)
					if !sub.emit(fn, evs...) {
						break
					}
					if gone {
						done = true
						break
					}
				}
				out.Close()
				_ = wait()
				if done {
					sub.stop()
					return
				}
			}
			if sctx.Err() != nil {
				return
			}
			// The stream ended or failed: the server went away, most
			// likely. Reopen it on the same session ID once the server
			// answers (one wait for every subscription), unless it's back
			// without the session.
			if attempt > 0 && !sleepCtx(sctx, reconnectBackoff[min(attempt-1, len(reconnectBackoff)-1)]) {
				return // failing while the server answers: back off
			}
			if !d.awaitServer(sctx, nil) {
				return
			}
			if err != nil {
				if _, verr := d.view(sctx, sessionID); errors.Is(verr, ErrNoBlock) {
					return
				}
			}
		}
	}()
	if err := <-started; err != nil {
		cancel()
		return nil, err
	}
	select {
	case <-subscribed:
	case <-time.After(subscribeWithin):
	}
	return sub.stop, nil
}

// subscribeWithin is how long Watch waits for a stream's first line.
var subscribeWithin = 5 * time.Second

// WatchServer follows server-level events: session_created,
// session_destroyed (as EventSessionRemoved), and server restarts, which
// Rex doesn't announce: the stream ends, and the server that answers
// afterwards has a new instance_id.
func (d *Driver) WatchServer(ctx context.Context, fn func(driver.Event)) (func(), error) {
	if _, err := d.sessions(ctx); err != nil { // labels, for session_removed
		return nil, err
	}
	inst, err := d.serverInstance(ctx)
	if err != nil {
		return nil, err
	}
	sctx, cancel := context.WithCancel(ctx)
	sub := &subscription{cancel: cancel}
	started := make(chan error, 1)
	go func() {
		gone := false // EventServerGone sent for this outage
		for attempt := 0; ; attempt++ {
			out, wait, err := d.run.Stream(sctx, append(d.global(), "events", "--json"))
			if attempt == 0 {
				started <- err
				if err != nil {
					return
				}
			}
			if err == nil {
				gone = false
				if attempt > 0 {
					// Reconnected. Check the instance with the stream
					// already open, so no event falls between the two.
					var st serverStatus
					if d.call(sctx, "server.status", map[string]any{}, &st) == nil && st.InstanceID != inst {
						inst = st.InstanceID
						d.mu.Lock()
						d.instance = inst
						d.instances[inst] = true
						d.mu.Unlock()
						_, _ = d.sessions(sctx)
						if !sub.emit(fn, driver.Event{Kind: driver.EventServerRestarted}) {
							out.Close()
							_ = wait()
							return
						}
					}
				}
				attempt = 0
				sc := bufio.NewScanner(out)
				sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
				for sc.Scan() {
					if !sub.emit(fn, d.translateServer(sc.Bytes())...) {
						break
					}
				}
				out.Close()
				_ = wait()
			}
			if sctx.Err() != nil {
				return
			}
			if attempt > 0 && !sleepCtx(sctx, reconnectBackoff[min(attempt-1, len(reconnectBackoff)-1)]) {
				return
			}
			serverGone := func() { // once per outage
				if gone || sctx.Err() != nil {
					return
				}
				gone = true
				if sup := d.supervisor(); sup != nil {
					sup.Poke() // look now: it may need starting again
				}
				sub.emit(fn, driver.Event{Kind: driver.EventServerGone})
			}
			if !d.awaitServer(sctx, serverGone) {
				return
			}
		}
	}()
	if err := <-started; err != nil {
		cancel()
		return nil, err
	}
	return sub.stop, nil
}

func (d *Driver) translateServer(line []byte) []driver.Event {
	var ev rawEvent
	if json.Unmarshal(line, &ev) != nil {
		return nil
	}
	switch ev.Type {
	case "session_created":
		var p struct {
			Session struct {
				ID    string `json:"session_id"`
				Label string `json:"label"`
			} `json:"session"`
		}
		if json.Unmarshal(ev.Payload, &p) != nil {
			return nil
		}
		d.mu.Lock()
		d.labels[p.Session.ID] = p.Session.Label
		d.mu.Unlock()
		return []driver.Event{{Kind: driver.EventSessionCreated, SessionID: p.Session.ID, Label: p.Session.Label}}
	case "session_destroyed":
		var p struct {
			ID string `json:"session_id"`
		}
		if json.Unmarshal(ev.Payload, &p) != nil {
			return nil
		}
		d.mu.Lock()
		label := d.labels[p.ID]
		delete(d.labels, p.ID)
		for id, b := range d.blocks {
			if b.session == p.ID {
				delete(d.blocks, id)
				delete(d.exited, id)
			}
		}
		d.mu.Unlock()
		return []driver.Event{{Kind: driver.EventSessionRemoved, SessionID: p.ID, Label: label}}
	case "session_event":
		// Rex 1.0.1 also sends layout events here; the session stream has
		// them with the terminal events, in order.
		var se sessionEventPayload
		if json.Unmarshal(ev.Payload, &se) == nil && se.Event.Type == "session_label_changed" {
			var p struct {
				Label string `json:"label"`
			}
			if json.Unmarshal(se.Event.Payload, &p) == nil {
				d.mu.Lock()
				d.labels[se.SessionID] = p.Label
				d.mu.Unlock()
			}
		}
	}
	return nil
}

func (r execRunner) Stream(ctx context.Context, args []string) (io.ReadCloser, func() error, error) {
	cmd := sys.CommandContext(ctx, r.bin, args...)
	cmd.Env = cleanEnv()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	// An os.Pipe, not StdoutPipe: Wait would close StdoutPipe's read end
	// and lose the last lines.
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdout = pw
	if err := sys.StartTied(cmd); err != nil {
		pr.Close()
		pw.Close()
		return nil, nil, err
	}
	pw.Close()
	// rex events prints nothing until an event arrives, so a refused
	// connection shows only as an early exit. Give it a moment to fail.
	exited := make(chan error, 1)
	go func() { exited <- sys.WaitTied(cmd) }()
	select {
	case err := <-exited:
		pr.Close()
		e := &Error{Args: args, Stderr: stderr.String(), Err: err}
		if err == nil {
			e.Err = errors.New("exited at once")
		}
		return nil, nil, e
	case <-time.After(150 * time.Millisecond):
	}
	rc := &procReader{ReadCloser: pr, kill: func() { _ = cmd.Process.Kill() }}
	return rc, func() error { return <-exited }, nil
}

type procReader struct {
	io.ReadCloser
	kill func()
	once sync.Once
}

func (p *procReader) Close() error {
	p.once.Do(p.kill)
	return p.ReadCloser.Close()
}

// cleanEnv drops the variables a block sets for programs inside it, so a
// daemon started from a Rex pane doesn't act on that pane's session or
// block by default.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "REX_SESSION=") || strings.HasPrefix(kv, "REX_BLOCK=") || strings.HasPrefix(kv, "REX_CLIENT=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}
