package fake

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/smolmesh/smolmesh/internal/driver"
)

// Rex is a fake Rex server. Each block shows a Claude-like screen: an input
// box holding some text, or a dialog with no box. Watchers are called in
// the goroutine that caused the event, with no lock held.
type Rex struct {
	mu       sync.Mutex
	n        int
	sessions map[string]*session // by ID
	blocks   map[string]*fakeBlock
	server   map[int]func(driver.Event)
	launches []Launch
	instance int // the server's instance: bumped by RestartServer
	closes   []string
	destroys []string

	// OnWrite is called after every Write, e.g. to play the harness's
	// reaction to a paste.
	OnWrite func(block, data string)
	// OnLaunch is called after a new agent block starts.
	OnLaunch func(l Launch)
}

// Launch is one NewSession or NewWindow.
type Launch struct {
	Block driver.Block
	Argv  []string
}

type session struct {
	id, label string
	removed   bool
	attached  bool
	focused   string
	watchers  map[int]func(driver.Event)
}

type fakeBlock struct {
	id, session string
	exited      bool
	closed      bool
	box         string
	dialog      []string
	writes      []string
}

// NewRex returns an empty Rex server.
func NewRex() *Rex {
	return &Rex{sessions: map[string]*session{}, blocks: map[string]*fakeBlock{}, server: map[int]func(driver.Event){}}
}

func (r *Rex) id(prefix string) string {
	r.n++
	return fmt.Sprintf("%s%d", prefix, r.n)
}

func (r *Rex) byLabel(label string) *session {
	for _, s := range r.sessions {
		if s.label == label && !s.removed {
			return s
		}
	}
	return nil
}

func (r *Rex) FindSession(_ context.Context, label string) (string, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.byLabel(label); s != nil {
		return s.id, true, nil
	}
	return "", false, nil
}

// NewSession runs `rex new <label> --window <w> --json -- …`.
func (r *Rex) NewSession(_ context.Context, argv []string) (driver.Block, error) {
	if len(argv) < 3 || argv[0] != "rex" || argv[1] != "new" {
		return driver.Block{}, fmt.Errorf("fake rex: not a rex new argv: %q", argv)
	}
	r.mu.Lock()
	if r.byLabel(argv[2]) != nil {
		r.mu.Unlock()
		return driver.Block{}, fmt.Errorf("fake rex: session %s exists", argv[2])
	}
	s := &session{id: r.id("s"), label: argv[2], watchers: map[int]func(driver.Event){}}
	r.sessions[s.id] = s
	b := r.addBlock(s, argv)
	ev := driver.Event{Kind: driver.EventSessionCreated, SessionID: s.id, Label: s.label}
	watchers := r.serverWatchers()
	r.mu.Unlock()
	for _, fn := range watchers {
		fn(ev)
	}
	r.launched(b, argv)
	return b, nil
}

// NewWindow runs `rex window new -s <label> <window> --json -- …`.
func (r *Rex) NewWindow(_ context.Context, argv []string) (driver.Block, error) {
	label := flagValue(argv, "-s")
	r.mu.Lock()
	s := r.byLabel(label)
	if s == nil {
		r.mu.Unlock()
		return driver.Block{}, fmt.Errorf("fake rex: no session %q", label)
	}
	b := r.addBlock(s, argv)
	r.mu.Unlock()
	r.launched(b, argv)
	return b, nil
}

// AddShell opens a window that isn't an agent's (a person's shell tab) in
// the labelled session: no Launch is recorded and OnLaunch isn't called.
func (r *Rex) AddShell(label string) (driver.Block, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.byLabel(label)
	if s == nil {
		return driver.Block{}, fmt.Errorf("fake rex: no session %q", label)
	}
	fb := &fakeBlock{id: r.id("b"), session: s.id}
	r.blocks[fb.id] = fb
	return driver.Block{SessionID: s.id, ID: fb.id, Instance: r.instanceID()}, nil
}

func (r *Rex) addBlock(s *session, argv []string) driver.Block {
	fb := &fakeBlock{id: r.id("b"), session: s.id}
	r.blocks[fb.id] = fb
	b := driver.Block{SessionID: s.id, ID: fb.id, Instance: r.instanceID()}
	r.launches = append(r.launches, Launch{Block: b, Argv: append([]string(nil), argv...)})
	return b
}

func (r *Rex) launched(b driver.Block, argv []string) {
	if r.OnLaunch != nil {
		r.OnLaunch(Launch{Block: b, Argv: argv})
	}
}

func flagValue(argv []string, flag string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag {
			return argv[i+1]
		}
	}
	return ""
}

// Write records the bytes. Like Rex 1.0.1, a write to an exited block
// still succeeds.
func (r *Rex) Write(_ context.Context, block, data string) error {
	r.mu.Lock()
	b := r.blocks[block]
	if b == nil {
		r.mu.Unlock()
		return fmt.Errorf("fake rex: no block %s", block)
	}
	b.writes = append(b.writes, data)
	r.mu.Unlock()
	if r.OnWrite != nil {
		r.OnWrite(block, data)
	}
	return nil
}

const rule = "────────────────────────────────────────────────────────────"

// Capture renders the block's screen like Claude Code's: output, then the
// box between two rules with the cursor after its text, then the footer. A
// dialog replaces the box.
func (r *Rex) Capture(_ context.Context, block string) (driver.Capture, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.blocks[block]
	if b == nil || b.closed {
		return driver.Capture{}, fmt.Errorf("fake rex: block %s: %w", block, driver.ErrNoBlock)
	}
	var lines []string
	row, col := 0, 0
	if b.dialog != nil {
		lines = append([]string{"⏺ Working on it", rule}, b.dialog...)
		row, col = 3, 2
	} else {
		lines = []string{"⏺ Done.", "", rule, "❯ " + b.box, rule, "  ⏵⏵ bypass permissions on (shift+tab to cycle)"}
		row, col = 4, 3+utf8.RuneCountInString(b.box)
	}
	return driver.Capture{VT: "scrollback\n" + strings.Join(lines, "\n"), Rows: len(lines), CursorRow: row, CursorCol: col, Exited: b.exited}, nil
}

func (r *Rex) View(_ context.Context, sessionID string) (driver.View, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sessionID]
	if s == nil || s.removed {
		return driver.View{}, fmt.Errorf("fake rex: no session %s", sessionID)
	}
	return driver.View{AppAttached: s.attached, FocusedBlock: s.focused}, nil
}

func (r *Rex) Watch(_ context.Context, sessionID string, fn func(driver.Event)) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sessionID]
	if s == nil {
		return nil, fmt.Errorf("fake rex: no session %s", sessionID)
	}
	r.n++
	k := r.n
	s.watchers[k] = fn
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(s.watchers, k)
	}, nil
}

func (r *Rex) WatchServer(_ context.Context, fn func(driver.Event)) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	k := r.n
	r.server[k] = fn
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.server, k)
	}, nil
}

func (r *Rex) serverWatchers() []func(driver.Event) {
	var out []func(driver.Event)
	for _, fn := range r.server {
		out = append(out, fn)
	}
	return out
}

// emit sends ev to the watchers of the block's session.
func (r *Rex) emit(block string, ev driver.Event) {
	r.mu.Lock()
	b := r.blocks[block]
	var watchers []func(driver.Event)
	if b != nil {
		s := r.sessions[b.session]
		ev.SessionID, ev.Block = s.id, block
		if !s.removed {
			for _, fn := range s.watchers {
				watchers = append(watchers, fn)
			}
		}
	}
	r.mu.Unlock()
	for _, fn := range watchers {
		fn(ev)
	}
}

// --- test controls ---

// Status writes Claude's root OSC 7501 record for the block.
func (r *Rex) Status(block, state, msg string) {
	r.emit(block, driver.Event{Kind: driver.EventProgramStatus, Status: driver.ProgramStatus{App: "claude-code", State: state, Msg: msg}})
}

// SetBox puts text in the block's input box ("" is empty) and removes any
// dialog.
func (r *Rex) SetBox(block, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		b.box, b.dialog = text, nil
	}
}

// SetDialog replaces the block's input box with a dialog.
func (r *Rex) SetDialog(block string, lines ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		b.dialog = append([]string{}, lines...)
	}
}

// Exit ends the block's process (the exec, the VM or Rex died) with exit
// code 1.
func (r *Rex) Exit(block string) { r.ExitWith(block, 1) }

// ExitWith ends the block's process with code: child_exited, then (the
// pane isn't kept) block_closed, not by a person.
func (r *Rex) ExitWith(block string, code int) {
	r.mu.Lock()
	if b := r.blocks[block]; b != nil {
		b.exited = true
	}
	r.mu.Unlock()
	r.emit(block, driver.Event{Kind: driver.EventChildExited, ExitCode: code})
	r.emit(block, driver.Event{Kind: driver.EventBlockClosed})
}

// CloseByUser is a person closing the block's window: block_closed with no
// child_exited before it.
func (r *Rex) CloseByUser(block string) {
	r.mu.Lock()
	b := r.blocks[block]
	if b == nil || b.closed {
		r.mu.Unlock()
		return
	}
	b.exited, b.closed = true, true
	r.mu.Unlock()
	r.emit(block, driver.Event{Kind: driver.EventBlockClosed, ByUser: true})
}

// CloseBlock is block.close from the control API: like a person's close,
// block_closed with no child_exited (ByUser).
func (r *Rex) CloseBlock(_ context.Context, _, block string) error {
	r.mu.Lock()
	r.closes = append(r.closes, block)
	r.mu.Unlock()
	r.CloseByUser(block)
	return nil
}

// Closes lists the blocks CloseBlock closed, in order.
func (r *Rex) Closes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.closes...)
}

// Windows counts the session's open blocks (one window each).
func (r *Rex) Windows(_ context.Context, sessionID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sessionID]
	if s == nil || s.removed {
		return 0, fmt.Errorf("fake rex: session %s: %w", sessionID, driver.ErrNoBlock)
	}
	n := 0
	for _, b := range r.blocks {
		if b.session == s.id && !b.closed {
			n++
		}
	}
	return n, nil
}

// DestroySession is session.destroy: like KillSession, by ID, and
// recorded. A session that's gone is not an error.
func (r *Rex) DestroySession(_ context.Context, sessionID string) error {
	r.mu.Lock()
	s := r.sessions[sessionID]
	if s == nil || s.removed {
		r.mu.Unlock()
		return nil
	}
	r.destroys = append(r.destroys, sessionID)
	label := s.label
	r.mu.Unlock()
	r.KillSession(label)
	return nil
}

// Destroys lists the sessions DestroySession ended, in order.
func (r *Rex) Destroys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.destroys...)
}

// Sessions lists the labels of the sessions that exist.
func (r *Rex) Sessions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.sessions {
		if !s.removed {
			out = append(out, s.label)
		}
	}
	return out
}

func (r *Rex) instanceID() string { return fmt.Sprintf("inst-%d", r.instance) }

// Instance is the server's instance id; RestartServer changes it.
func (r *Rex) Instance(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.instanceID(), nil
}

// Adopt is a no-op: the fake knows every block it made.
func (r *Rex) Adopt(driver.Block) {}

// Attach says whether a Rex app client is attached to the session, and
// which block is focused.
func (r *Rex) Attach(sessionID string, attached bool, focused string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.sessions[sessionID]; s != nil {
		s.attached, s.focused = attached, focused
	}
}

// KillSession removes a session (rex kill). Its watchers never hear from it
// again, like a real subscription by label.
func (r *Rex) KillSession(label string) {
	r.mu.Lock()
	s := r.byLabel(label)
	if s == nil {
		r.mu.Unlock()
		return
	}
	s.removed = true
	for _, b := range r.blocks {
		if b.session == s.id {
			b.exited, b.closed = true, true
		}
	}
	ev := driver.Event{Kind: driver.EventSessionRemoved, SessionID: s.id, Label: s.label}
	watchers := r.serverWatchers()
	r.mu.Unlock()
	for _, fn := range watchers {
		fn(ev)
	}
}

// RestartServer kills every block's process (Rex restores the layout with
// plain shells) and reports a server restart. No child_exited fires.
func (r *Rex) RestartServer() {
	r.mu.Lock()
	for _, b := range r.blocks {
		b.exited = true
	}
	r.instance++
	watchers := r.serverWatchers()
	r.mu.Unlock()
	for _, fn := range watchers {
		fn(driver.Event{Kind: driver.EventServerRestarted})
	}
}

// Writes returns everything written to the block.
func (r *Rex) Writes(block string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		return append([]string(nil), b.writes...)
	}
	return nil
}

// Launches returns every agent block started, in order.
func (r *Rex) Launches() []Launch {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Launch(nil), r.launches...)
}
