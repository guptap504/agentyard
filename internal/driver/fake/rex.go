package fake

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all" // the harnesses it draws
	"github.com/guptap504/agentyard/internal/screen"
)

// Rex is a fake Rex server. Each block shows a screen as a harness draws it: an input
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
	replaced []Replacement
	gone     bool // the server doesn't answer (Gone)
	hung     bool // ... but its process runs (Hang)

	// procDelay (DelayProcess) is how many Process calls on a new block answer "not
	// started yet" before its program is known.
	procDelay int

	// OnWrite is called after every Write, e.g. to play the harness's
	// reaction to a paste.
	OnWrite func(block, data string)
	// OnLaunch is called after a new agent block starts.
	OnLaunch func(l Launch)
	// OnAnswer, unless nil, is called as NewSession or NewWindow is about to
	// answer, its window made and its program running: an error is the
	// answer, as when the command that asked is killed.
	OnAnswer func(ctx context.Context) error
	// OnClose is called as CloseBlock closes a block, before it's gone:
	// what its program does as its terminal goes (a hook, say).
	OnClose func(block string)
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
	active    string         // the active window (FocusWindow), "" the focused block's
	moved     map[string]int // windows MoveWindow put at the end: their order key
	terminals []string       // blocks an agentyard attach terminal owns
	watchers  map[int]func(driver.Event)
}

// Replacement is one ReplaceBlock.
type Replacement struct {
	Old, New string
	Argv     []string
	Label    string
	Focus    bool
}

type fakeBlock struct {
	id, session string
	window      string // window ID
	label       string // window label
	argv        []string
	shell       bool // a plain login shell (a person's new tab)
	polls       int  // Process calls so far
	exited      bool
	code        int // its exit code
	closed      bool
	box         string
	dialog      []string
	writes      []string
	output      []string                        // what Text reads (SetOutput); nil: the screen Capture draws
	status      map[string]driver.ProgramStatus // OSC 7501 records by app
	dirs        int                             // Dir calls so far
	title       string
	ports       []driver.ListenPort // what its programs listen on (Listen)
	foreground  string              // the program in front (Foreground); "" its own
	dir, local  string              // Dir's answers (SetDir)
}

// NewRex returns an empty Rex server.
func NewRex() *Rex {
	return &Rex{sessions: map[string]*session{}, blocks: map[string]*fakeBlock{}, server: map[int]func(driver.Event){}}
}

// StartIDsAt makes the fake's IDs count from n, so that two fake servers
// (the host's and a VM's) never hand out the same IDs, as real ones don't.
func (r *Rex) StartIDsAt(n int) *Rex {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n = n
	return r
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
func (r *Rex) NewSession(ctx context.Context, argv []string) (driver.Block, error) {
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
	return r.answer(ctx, b)
}

// NewWindow runs `rex window new -s <label> <window> --json -- …`.
func (r *Rex) NewWindow(ctx context.Context, argv []string) (driver.Block, error) {
	label := flagValue(argv, "-s")
	r.mu.Lock()
	s := r.byLabel(label)
	if s == nil {
		r.mu.Unlock()
		return driver.Block{}, fmt.Errorf("fake rex: no session %q", label)
	}
	b := r.addBlock(s, argv)
	r.mu.Unlock()
	r.emitWindow(b.ID, driver.EventWindowCreated)
	r.emit(b.ID, driver.Event{Kind: driver.EventBlockCreated})
	r.launched(b, argv)
	return r.answer(ctx, b)
}

func (r *Rex) answer(ctx context.Context, b driver.Block) (driver.Block, error) {
	if r.OnAnswer != nil {
		if err := r.OnAnswer(ctx); err != nil {
			return driver.Block{}, err
		}
	}
	return b, nil
}

// cmdOf is the command after "--" in a rex argv (nil: none, a shell).
func cmdOf(argv []string) []string {
	for i, a := range argv {
		if a == "--" {
			if i+1 < len(argv) {
				return argv[i+1:]
			}
			return nil
		}
	}
	return nil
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
	fb := &fakeBlock{id: r.id("b"), session: s.id, window: r.id("w"), argv: append([]string(nil), argv...)}
	switch {
	case len(argv) > 1 && argv[1] == "new":
		fb.label = flagValue(argv, "--window")
	case len(argv) > 5 && argv[1] == "window":
		fb.label = argv[5]
	}
	if cmdOf(argv) == nil {
		fb.shell = true // no command: the account's shell
	}
	r.blocks[fb.id] = fb
	b := driver.Block{SessionID: s.id, ID: fb.id, Instance: r.instanceID(), Window: fb.window}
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
		if argv[i] == "--" {
			break
		}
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

// Capture renders the block's screen as one harness draws it: output, then the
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
	if s := strings.Join(b.output, "\n"); strings.Contains(s, "\x1b") { // it's set with its colors
		return driver.Capture{VT: s, Rows: len(b.output), Exited: b.exited, Code: b.code}, nil
	}
	if b.dialog != nil {
		lines = append([]string{"⏺ Working on it", rule}, b.dialog...)
		row, col = 3, 2
	} else {
		lines = []string{"⏺ Done.", "", rule, "❯ " + b.box, rule, "  ⏵⏵ bypass permissions on (shift+tab to cycle)"}
		row, col = 4, 3+utf8.RuneCountInString(b.box)
	}
	return driver.Capture{VT: "scrollback\n" + strings.Join(lines, "\n"), Rows: len(lines), CursorRow: row, CursorCol: col, Exited: b.exited, Code: b.code}, nil
}

// Text is the block's output (SetOutput), or the screen Capture draws.
func (r *Rex) Text(ctx context.Context, _, block string, n int) ([]string, bool, error) {
	r.mu.Lock()
	b := r.blocks[block]
	var out []string
	if b != nil {
		out = slices.Clone(b.output)
		for i, l := range out {
			if strings.Contains(l, "\x1b") {
				out[i] = strings.Join(screen.Text(l, 0), "")
			}
		}
	}
	r.mu.Unlock()
	if out == nil {
		c, err := r.Capture(ctx, block)
		if err != nil {
			return nil, false, err
		}
		out = strings.Split(c.VT, "\n")
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if len(out) > n {
		return out[len(out)-n:], true, nil
	}
	return out, false, nil
}

// SetOutput sets what Text reads of a block: its lines of output.
func (r *Rex) SetOutput(block string, lines []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		b.output = slices.Clone(lines)
	}
}

func (r *Rex) View(_ context.Context, sessionID string) (driver.View, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sessionID]
	if s == nil || s.removed {
		return driver.View{}, fmt.Errorf("fake rex: no session %s", sessionID)
	}
	active := s.active
	if b := r.blocks[s.focused]; active == "" && b != nil {
		active = b.window
	}
	return driver.View{AppAttached: s.attached, FocusedBlock: s.focused, ActiveWindow: active, Attached: slices.Clone(s.terminals)}, nil
}

// MoveWindow puts the window at the end of the session's order.
func (r *Rex) MoveWindow(_ context.Context, sessionID, window string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sessionID]
	if s == nil || s.removed {
		return fmt.Errorf("fake rex: session %s: %w", sessionID, driver.ErrNoBlock)
	}
	if s.moved == nil {
		s.moved = map[string]int{}
	}
	r.n++
	s.moved[window] = 1<<30 + r.n
	return nil
}

// FocusWindow makes the window the session's active one.
func (r *Rex) FocusWindow(_ context.Context, sessionID, window string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sessionID]
	if s == nil || s.removed {
		return fmt.Errorf("fake rex: session %s: %w", sessionID, driver.ErrNoBlock)
	}
	s.active = window
	for _, b := range r.blocks {
		if b.window == window && !b.closed {
			s.focused = b.id
		}
	}
	return nil
}

// Dir is what SetDir set for the block.
func (r *Rex) Dir(_ context.Context, _, block string) (string, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.blocks[block]
	if b == nil || b.closed {
		return "", "", fmt.Errorf("fake rex: block %s: %w", block, driver.ErrNoBlock)
	}
	b.dirs++
	return b.dir, b.local, nil
}

// DirReads is how often Dir was asked of the block.
func (r *Rex) DirReads(block string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blocks[block].dirs
}

// SetDir sets where a block's program is: the directory it reported
// (OSC 7) and its process's on this machine.
func (r *Rex) SetDir(block, reported, local string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		b.dir, b.local = reported, local
	}
}

// Active is the session's active window (FocusWindow, else the focused
// block's).
func (r *Rex) Active(label string) string {
	r.mu.Lock()
	s := r.byLabel(label)
	r.mu.Unlock()
	if s == nil {
		return ""
	}
	v, _ := r.View(context.Background(), s.id)
	return v.ActiveWindow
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

// emitWindow sends window_created or window_closed for the block's
// window, as Rex does: with the window's ID and no block.
func (r *Rex) emitWindow(block string, kind driver.EventKind) {
	r.mu.Lock()
	b := r.blocks[block]
	var watchers []func(driver.Event)
	var ev driver.Event
	if b != nil {
		s := r.sessions[b.session]
		ev = driver.Event{Kind: kind, SessionID: s.id, Window: b.window}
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

// lastInWindow says whether block is its window's only open block (its
// close closes the window). Callers hold mu.
func (r *Rex) lastInWindow(block string) bool {
	b := r.blocks[block]
	if b == nil || b.window == "" {
		return false
	}
	for _, o := range r.blocks {
		if o.id != block && o.window == b.window && !o.closed {
			return false
		}
	}
	return true
}

// --- test controls ---

// Status writes the default harness's root OSC 7501 record
// for the block.
func (r *Rex) Status(block, state, msg string) {
	r.StatusOf(block, harness.Default().Status().OSCApp, state, "", msg)
}

// StatusOf writes another harness's root OSC 7501 record (app is its
// Status.OSCApp; kind is permission, question or auth for blocked).
func (r *Rex) StatusOf(block, app, state, kind, msg string) {
	st := driver.ProgramStatus{App: app, State: state, Kind: kind, Msg: msg}
	r.keepStatus(block, st)
	r.emit(block, driver.Event{Kind: driver.EventProgramStatus, Status: st})
}

// SetTitle changes the block's window title (OSC 0/2), as a harness that
// shows its status there does.
func (r *Rex) SetTitle(block, title string) {
	r.mu.Lock()
	if b := r.blocks[block]; b != nil {
		b.title = title
	}
	r.mu.Unlock()
	r.emit(block, driver.Event{Kind: driver.EventTitle, Title: title})
}

// SetStatus sets the block's root record without an event, as a status
// written while nobody watched (before a broker restart).
func (r *Rex) SetStatus(block, state string) {
	r.keepStatus(block, driver.ProgramStatus{App: harness.Default().Status().OSCApp, State: state})
}

// ClearStatus forgets the block's records, as for a harness that never
// wrote one.
func (r *Rex) ClearStatus(block string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		b.status = nil
	}
}

func (r *Rex) keepStatus(block string, st driver.ProgramStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		if b.status == nil {
			b.status = map[string]driver.ProgramStatus{}
		}
		b.status[st.App] = st
	}
}

// Title is the block's window title as last set.
func (r *Rex) Title(_ context.Context, _, block string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b := r.blocks[block]; b != nil {
		return b.title, nil
	}
	return "", driver.ErrNoBlock
}

// ProgramStatus is the block's records as last written.
func (r *Rex) ProgramStatus(_ context.Context, _, block string) ([]driver.ProgramStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.blocks[block]
	if b == nil || b.closed {
		return nil, fmt.Errorf("fake rex: block %s: %w", block, driver.ErrNoBlock)
	}
	var out []driver.ProgramStatus
	for _, st := range b.status {
		out = append(out, st)
	}
	return out, nil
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
// pane isn't kept: --keep-open) block_closed, not by a person.
func (r *Rex) ExitWith(block string, code int) {
	r.mu.Lock()
	kept := false
	if b := r.blocks[block]; b != nil {
		b.exited, b.code = true, code
		kept = slices.Contains(b.argv, "--keep-open")
	}
	r.mu.Unlock()
	r.emit(block, driver.Event{Kind: driver.EventChildExited, ExitCode: code})
	if !kept {
		r.emit(block, driver.Event{Kind: driver.EventBlockClosed})
	}
}

// CloseByUser is a person closing the block's window: block_closed with no
// child_exited before it, after window_closed if it was the window's last
// block.
func (r *Rex) CloseByUser(block string) {
	r.mu.Lock()
	b := r.blocks[block]
	if b == nil || b.closed {
		r.mu.Unlock()
		return
	}
	last := r.lastInWindow(block)
	b.exited, b.closed = true, true
	r.mu.Unlock()
	if last {
		r.emitWindow(block, driver.EventWindowClosed)
	}
	r.emit(block, driver.Event{Kind: driver.EventBlockClosed, ByUser: true})
}

// CloseBlock is block.close from the control API: like a person's close,
// block_closed with no child_exited (ByUser).
func (r *Rex) CloseBlock(_ context.Context, _, block string) error {
	r.mu.Lock()
	r.closes = append(r.closes, block)
	onClose := r.OnClose
	r.mu.Unlock()
	if onClose != nil {
		onClose(block)
	}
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

// Labelled are the IDs of the sessions whose label begins with prefix.
func (r *Rex) Labelled(_ context.Context, prefix string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.sessions {
		if !s.removed && strings.HasPrefix(s.label, prefix) {
			out = append(out, s.id)
		}
	}
	return out, nil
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

// Instance is the server's instance id; RestartServer changes it. A
// server that's gone (Gone) doesn't answer.
func (r *Rex) Instance(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gone {
		return "", fmt.Errorf("fake rex: server not answering")
	}
	return r.instanceID(), nil
}

// Gone is the server going away (its VM stopped, or it died): every
// block's process ends with no child_exited, and server watchers hear
// EventServerGone. Back brings it back (as a new instance when restarted).
func (r *Rex) Gone() {
	r.mu.Lock()
	r.gone = true
	for _, b := range r.blocks {
		b.exited = true
	}
	watchers := r.serverWatchers()
	r.mu.Unlock()
	for _, fn := range watchers {
		fn(driver.Event{Kind: driver.EventServerGone})
	}
}

// Hang is the server not answering while its process still runs: its
// blocks' programs too (ServerDead says no). Back ends it.
func (r *Rex) Hang() {
	r.mu.Lock()
	r.gone, r.hung = true, true
	watchers := r.serverWatchers()
	r.mu.Unlock()
	for _, fn := range watchers {
		fn(driver.Event{Kind: driver.EventServerGone})
	}
}

// ServerDead says the server's process is gone (Gone, not Hang:
// driver.ServerProcess).
func (r *Rex) ServerDead() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gone && !r.hung
}

// Back is the server answering again after Gone; restarted says it's a
// new instance (its blocks came back as plain shells).
func (r *Rex) Back(restarted bool) {
	r.mu.Lock()
	r.gone, r.hung = false, false
	if restarted {
		r.instance++
		for _, b := range r.blocks {
			if !b.closed {
				b.shell, b.exited = true, false
			}
		}
	}
	r.mu.Unlock()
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

// AttachTerminal says which of the session's blocks a `agentyard attach`
// terminal owns (none: nobody is attached that way).
func (r *Rex) AttachTerminal(sessionID string, blocks ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.sessions[sessionID]; s != nil {
		s.terminals = blocks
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

// UserTab is a person opening a tab in the labelled session (Rex.app's
// "new tab", or a split): plain runs the login shell, otherwise a command.
// It sends block_created like Rex. No Launch is recorded.
func (r *Rex) UserTab(label string, plain bool) (driver.Block, error) {
	r.mu.Lock()
	s := r.byLabel(label)
	if s == nil {
		r.mu.Unlock()
		return driver.Block{}, fmt.Errorf("fake rex: no session %q", label)
	}
	fb := &fakeBlock{id: r.id("b"), session: s.id, window: r.id("w"), label: "Window", shell: plain}
	if !plain {
		fb.argv = []string{"htop"}
	}
	r.blocks[fb.id] = fb
	b := driver.Block{SessionID: s.id, ID: fb.id, Instance: r.instanceID(), Window: fb.window}
	r.mu.Unlock()
	r.emitWindow(b.ID, driver.EventWindowCreated)
	r.emit(b.ID, driver.Event{Kind: driver.EventBlockCreated})
	return b, nil
}

// UndoClose is Rex.app's undo of a window close: the block comes back
// with the same IDs, and only window_created is sent.
func (r *Rex) UndoClose(block string) {
	r.mu.Lock()
	b := r.blocks[block]
	if b == nil {
		r.mu.Unlock()
		return
	}
	b.closed, b.exited = false, false
	r.mu.Unlock()
	r.emitWindow(block, driver.EventWindowCreated)
}

// HideForUndo is Rex.app's undoable close: the window goes (window_closed)
// while the block is held, out of every window, so a split anchored on it
// fails. UndoClose brings it back.
func (r *Rex) HideForUndo(block string) {
	r.mu.Lock()
	b := r.blocks[block]
	if b == nil || b.closed {
		r.mu.Unlock()
		return
	}
	b.closed = true
	r.mu.Unlock()
	r.emitWindow(block, driver.EventWindowClosed)
}

// DelayProcess sets how many Process calls on a new block answer that it isn't
// started yet.
func (r *Rex) DelayProcess(n int) { r.mu.Lock(); defer r.mu.Unlock(); r.procDelay = n }

// Process says what runs in the block: a plain shell, or its command.
func (r *Rex) Process(_ context.Context, _, block string) (driver.Proc, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.blocks[block]
	if b == nil || b.closed {
		return driver.Proc{}, fmt.Errorf("fake rex: block %s: %w", block, driver.ErrNoBlock)
	}
	b.polls++
	if b.polls <= r.procDelay {
		return driver.Proc{}, nil
	}
	p := driver.Proc{Started: true, Shell: b.shell, Exited: b.exited, Code: b.code, Program: "login"}
	if c := cmdOf(b.argv); c != nil {
		p.Program = c[0]
	} else if len(b.argv) > 0 && !b.shell {
		p.Program = b.argv[0]
	}
	p.Dir = b.local
	p.Foreground, p.ForegroundSelf = b.foreground, b.foreground == ""
	if p.ForegroundSelf {
		p.Foreground = p.Program
	}
	return p, nil
}

// Ports is what Listen last set for the block.
func (r *Rex) Ports(_ context.Context, _, block string) (driver.TabPorts, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.blocks[block]
	if b == nil || b.closed {
		return driver.TabPorts{}, fmt.Errorf("fake rex: block %s: %w", block, driver.ErrNoBlock)
	}
	return driver.TabPorts{Status: "ok", Ports: slices.Clone(b.ports)}, nil
}

// Listen is the block's programs now listening on ports (none: nothing):
// ports_changed, as Rex sends it.
func (r *Rex) Listen(block string, ports ...driver.ListenPort) {
	r.mu.Lock()
	if b := r.blocks[block]; b != nil {
		b.ports = slices.Clone(ports)
	}
	r.mu.Unlock()
	r.emit(block, driver.Event{Kind: driver.EventPorts, Ports: &driver.TabPorts{Status: "ok", Ports: slices.Clone(ports)}})
}

// Foreground is program coming to the front of the block ("": its own
// program, the shell, is back): process_changed.
func (r *Rex) Foreground(block, program string) {
	r.mu.Lock()
	own := ""
	if b := r.blocks[block]; b != nil {
		b.foreground = program
		own = "login"
		if c := cmdOf(b.argv); c != nil {
			own = c[0]
		}
	}
	r.mu.Unlock()
	ev := driver.Event{Kind: driver.EventProcess, Foreground: program}
	if program == "" {
		ev.Foreground, ev.ForegroundSelf = own, true
	}
	r.emit(block, ev)
}

// ProgressReport is a program's OSC 9;4 in the block (percent -1: none
// given): progress_report.
func (r *Rex) ProgressReport(block, state string, percent int) {
	r.emit(block, driver.Event{Kind: driver.EventProgress, Progress: driver.Progress{State: state, Percent: percent}})
}

// Bell is a program ringing the bell in the block.
func (r *Rex) Bell(block string) { r.emit(block, driver.Event{Kind: driver.EventBell}) }

// Layout lists the session's open blocks, one window each.
func (r *Rex) Layout(_ context.Context, sessionID string) ([]driver.Window, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[sessionID]
	if s == nil || s.removed {
		return nil, fmt.Errorf("fake rex: session %s: %w", sessionID, driver.ErrNoBlock)
	}
	byWin := map[string]*driver.Window{}
	var order []string
	for i := 1; i <= r.n; i++ { // creation order
		for _, prefix := range []string{"b"} {
			b := r.blocks[fmt.Sprintf("%s%d", prefix, i)]
			if b == nil || b.session != s.id || b.closed {
				continue
			}
			w := byWin[b.window]
			if w == nil {
				w = &driver.Window{ID: b.window, Label: b.label}
				byWin[b.window] = w
				order = append(order, b.window)
			}
			w.Blocks = append(w.Blocks, b.id)
		}
	}
	if len(s.moved) > 0 {
		key := map[string]int{}
		for i, id := range order {
			key[id] = i
			if k, ok := s.moved[id]; ok {
				key[id] = k
			}
		}
		slices.SortStableFunc(order, func(a, b string) int { return key[a] - key[b] })
	}
	out := []driver.Window{}
	for _, id := range order {
		out = append(out, *byWin[id])
	}
	return out, nil
}

// ReplaceBlock starts argv beside block in its window and closes block
// (block_closed with no child_exited, like block.close).
func (r *Rex) ReplaceBlock(_ context.Context, sessionID, block string, argv []string, label string, focus bool) (driver.Block, error) {
	r.mu.Lock()
	old := r.blocks[block]
	if old == nil || old.closed || old.session != sessionID {
		r.mu.Unlock()
		return driver.Block{}, fmt.Errorf("fake rex: block %s: %w", block, driver.ErrNoBlock)
	}
	nb := &fakeBlock{id: r.id("b"), session: sessionID, window: old.window, label: old.label, argv: append([]string{"--"}, argv...)}
	r.blocks[nb.id] = nb
	r.replaced = append(r.replaced, Replacement{Old: block, New: nb.id, Argv: append([]string(nil), argv...), Label: label, Focus: focus})
	if s := r.sessions[sessionID]; s != nil && focus {
		s.focused = nb.id
	}
	b := driver.Block{SessionID: sessionID, ID: nb.id, Instance: r.instanceID(), Window: nb.window}
	r.mu.Unlock()
	r.emit(nb.id, driver.Event{Kind: driver.EventBlockCreated})
	r.CloseByUser(block)
	return b, nil
}

// Replacements lists every ReplaceBlock, in order.
func (r *Rex) Replacements() []Replacement {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Replacement(nil), r.replaced...)
}

// Has says whether the fake made the block.
func (r *Rex) Has(block string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blocks[block] != nil
}

// BlockArgv returns what the fake knows about a block: its argv and
// whether it's open.
func (r *Rex) BlockArgv(block string) (argv []string, open bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.blocks[block]
	if b == nil {
		return nil, false
	}
	return append([]string(nil), b.argv...), !b.closed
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
