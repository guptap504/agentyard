// Package rex is the real driver.Rex: it drives a Rex 1.0.1 server through
// the rex CLI.
//
// Requests go through `rex api call <method> -`, the server's control API
// with the JSON schemas that `rex api describe` documents, never through
// human output. Events come from `rex events --json` (one JSON object per
// line). Spawns run the exact `rex new` / `rex window new --json` argv
// from spec.Plan, with only the connection flags added after argv[0].
//
// What Rex 1.0.1 does that shapes this driver (checked against a real
// server; see the package tests):
//   - A window closed by a person (or `rex window close`, or `rex kill`)
//     fires window_closed and block_closed and no child_exited. A program
//     that exits fires child_exited first, then window_closed and
//     block_closed, unless the pane is kept (--keep-open, or a quick
//     failure), which keeps it with no block_closed until someone closes
//     it. So block_closed with no child_exited before it is a person's
//     close (Event.ByUser).
//   - An attached app client's undoable close holds the block running for
//     about a minute: window_closed comes at once, block_closed only when
//     the block is freed, and client.undo_close brings back the same window
//     and block IDs with the program still running. Only block_closed is
//     final.
//   - `rex events -s <id>` sends session_destroyed and then stays open
//     forever, so the driver ends the stream itself.
//   - A server restart ends every event stream ("server went away") and
//     sends no child_exited or block_closed. Session, window and block IDs
//     and labels survive the restart, but each block comes back as a plain
//     login shell (its command isn't replayed), with last_exit null. The
//     server's instance_id changes, which is how the driver tells a
//     restart from a dropped connection.
package rex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/sys"
)

// ErrNoBlock is driver.ErrNoBlock: a block or session that no longer
// exists.
var ErrNoBlock = driver.ErrNoBlock

// Runner runs rex. The default runs the real binary; tests swap it.
type Runner interface {
	// Run runs rex with args and stdin and returns its stdout. A non-zero
	// exit is an *Error.
	Run(ctx context.Context, args []string, stdin []byte) ([]byte, error)
	// Stream starts a long-running rex (rex events) and returns its stdout.
	// Closing it, or cancelling ctx, ends the process; wait returns its
	// error once stdout is drained.
	Stream(ctx context.Context, args []string) (stdout ioReadCloser, wait func() error, err error)
}

// Error is a failed rex command.
type Error struct {
	Args   []string
	Code   string // the API error code, e.g. not_found, session_not_found
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("rex %s: %s", strings.Join(redact(e.Args), " "), msg)
}

func (e *Error) Unwrap() error {
	if e.Code == "not_found" || e.Code == "session_not_found" || e.Code == "block_not_found" {
		return ErrNoBlock
	}
	return e.Err
}

// redact keeps error messages short: API arguments can hold a whole paste.
func redact(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if len(a) > 120 {
			a = a[:wholeChars(a, 120)] + "…"
		}
		out[i] = a
	}
	return out
}

var codeRe = regexp.MustCompile(`code=([a-z_]+)`)

// Driver is a driver.Rex for one Rex server.
type Driver struct {
	bin, server string
	autostart   bool
	run         Runner

	mu        sync.Mutex
	blocks    map[string]blockInfo // by block ID: where it is, and under which server instance it started
	labels    map[string]string    // session ID → label, for session_removed
	instance  string               // the server's instance_id, once seen
	pid       int                  // the server's pid, as last seen
	sup       *Own                 // keeps the server running (the home's own server), or nil
	exited    map[string]bool      // blocks whose child_exited was seen
	instances map[string]bool      // every instance seen, so a restart is reported once
	outage    *outage              // the server not answering, while subscriptions wait (outage.go)
	wake      chan struct{}        // wakes outage's probe
}

type blockInfo struct {
	session  string
	instance string
}

// Option configures a Driver.
type Option func(*Driver)

// WithServer connects to a server address (rex -S), e.g.
// unix:///path/rx.sock. Without it the driver talks to your default
// server: agentyard does that only to follow agents an older agentyard
// started there (rexhome names agentyard's own).
func WithServer(addr string) Option { return func(d *Driver) { d.server = addr } }

// WithBinary runs another rex binary.
func WithBinary(path string) Option { return func(d *Driver) { d.bin = path } }

// WithAutostart lets rex start a missing local server (rex's own default).
// The driver turns it off by default: an autostarted server runs with
// exit-empty and quits once it has no sessions (P1).
func WithAutostart(on bool) Option { return func(d *Driver) { d.autostart = on } }

// WithRunner swaps the process runner (tests).
func WithRunner(r Runner) Option { return func(d *Driver) { d.run = r } }

// New returns a driver for the default server, or the one WithServer names.
func New(opts ...Option) *Driver {
	d := &Driver{
		bin:       "rex",
		blocks:    map[string]blockInfo{},
		labels:    map[string]string{},
		exited:    map[string]bool{},
		instances: map[string]bool{},
		wake:      make(chan struct{}, 1),
	}
	for _, o := range opts {
		o(d)
	}
	if d.run == nil {
		d.run = execRunner{bin: d.bin}
	}
	return d
}

var _ driver.Rex = (*Driver)(nil)

// Endpoint is the server's address, as rex -S takes it: the one it was
// given, else where the default server listens (rex server status).
func (d *Driver) Endpoint(ctx context.Context) (string, error) {
	if d.server != "" {
		return d.server, nil
	}
	out, err := d.run.Run(ctx, append(d.global(), "server", "status", "--json"), nil)
	if err != nil {
		return "", fmt.Errorf("finding the Rex server (rex server status): %w", err)
	}
	var st struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.Unmarshal(out, &st); err != nil || st.Endpoint == "" {
		return "", fmt.Errorf("rex server status --json printed no endpoint")
	}
	return st.Endpoint, nil
}

// global is the connection flags that go before every subcommand.
func (d *Driver) global() []string {
	var g []string
	if d.server != "" {
		g = append(g, "-S", d.server)
	}
	if !d.autostart {
		g = append(g, "--autostart=false")
	}
	return g
}

// call runs one control API method with args as JSON on stdin and decodes
// its result into out (if non-nil).
func (d *Driver) call(ctx context.Context, method string, args any, out any) error {
	in, err := json.Marshal(args)
	if err != nil {
		return err
	}
	argv := append(d.global(), "api", "call", method, "-")
	stdout, err := d.run.Run(ctx, argv, in)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(stdout, out); err != nil {
		return fmt.Errorf("rex api call %s: decoding %q: %w", method, clip(stdout), err)
	}
	return nil
}

// blockCall runs a terminal block method.
func (d *Driver) blockCall(ctx context.Context, session, block, method string, args any, out any) error {
	req := map[string]any{"session_id": session, "block_id": block, "method": method}
	if args != nil {
		req["args"] = args
	}
	return d.call(ctx, "block.method", req, out)
}

func clip(b []byte) string {
	if len(b) > 200 {
		return string(b[:wholeChars(string(b), 200)]) + "…"
	}
	return string(b)
}

// wholeChars is n, or the nearest place before it that isn't inside one
// of s's characters: where s, longer than n bytes, can be cut.
func wholeChars(s string, n int) int {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

// --- sessions ---

type sessionList struct {
	Sessions []struct {
		ID    string `json:"session_id"`
		Label string `json:"label"`
	} `json:"sessions"`
}

func (d *Driver) sessions(ctx context.Context) (sessionList, error) {
	var l sessionList
	err := d.call(ctx, "session.list", map[string]any{}, &l)
	if err == nil {
		d.mu.Lock()
		for _, s := range l.Sessions {
			d.labels[s.ID] = s.Label
		}
		d.mu.Unlock()
	}
	return l, err
}

// Labels are the labels of the server's sessions.
func (d *Driver) Labels(ctx context.Context) ([]string, error) {
	l, err := d.sessions(ctx)
	var out []string
	for _, s := range l.Sessions {
		out = append(out, s.Label)
	}
	return out, err
}

// FindSession looks a session up by label. Labels aren't unique in Rex: two
// sessions with the label are an error, since `rex window new -s <label>`
// couldn't pick one either.
func (d *Driver) FindSession(ctx context.Context, label string) (string, bool, error) {
	l, err := d.sessions(ctx)
	if err != nil {
		return "", false, err
	}
	var ids []string
	for _, s := range l.Sessions {
		if s.Label == label {
			ids = append(ids, s.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", false, nil
	case 1:
		return ids[0], true, nil
	default:
		return "", false, fmt.Errorf("rex: %d sessions are labelled %q (%s)", len(ids), label, strings.Join(ids, ", "))
	}
}

// --- spawning ---

// spawnArgv checks a plan argv and adds the connection flags after rex.
func (d *Driver) spawnArgv(argv []string, sub ...string) ([]string, error) {
	if len(argv) < 1+len(sub) || argv[0] != "rex" {
		return nil, fmt.Errorf("rex: not a rex %s argv: %q", strings.Join(sub, " "), argv)
	}
	for i, s := range sub {
		if argv[1+i] != s {
			return nil, fmt.Errorf("rex: not a rex %s argv: %q", strings.Join(sub, " "), argv)
		}
	}
	end := len(argv)
	for i, a := range argv {
		if a == "--" {
			end = i
			break
		}
	}
	hasJSON := false
	for _, a := range argv[1:end] {
		if a == "--json" {
			hasJSON = true
		}
	}
	if !hasJSON {
		return nil, fmt.Errorf("rex: %s argv needs --json, to learn the block ID: %q", strings.Join(sub, " "), argv)
	}
	return append(d.global(), argv[1:]...), nil
}

// NewSession runs `rex new <label> --window <w> --json -- …` and returns its
// window's block.
func (d *Driver) NewSession(ctx context.Context, argv []string) (driver.Block, error) {
	args, err := d.spawnArgv(argv, "new")
	if err != nil {
		return driver.Block{}, err
	}
	stdout, err := d.run.Run(ctx, args, nil)
	if err != nil {
		return driver.Block{}, err
	}
	var out struct {
		SessionID string `json:"session_id"`
		Windows   []struct {
			WindowID string   `json:"window_id"`
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := json.Unmarshal(stdout, &out); err != nil {
		return driver.Block{}, fmt.Errorf("rex new: decoding %q: %w", clip(stdout), err)
	}
	if out.SessionID == "" || len(out.Windows) == 0 || len(out.Windows[0].BlockIDs) == 0 {
		return driver.Block{}, fmt.Errorf("rex new: no session or block in %q", clip(stdout))
	}
	b := driver.Block{SessionID: out.SessionID, ID: out.Windows[0].BlockIDs[0], Window: out.Windows[0].WindowID}
	d.mu.Lock()
	if len(argv) > 2 {
		d.labels[b.SessionID] = argv[2]
	}
	d.mu.Unlock()
	b.Instance = d.launched(ctx, b)
	return b, nil
}

// NewWindow runs `rex window new -s <session> <w> --json -- …`. Rex prints
// the window and its blocks but not the session, so the session is found by
// looking for the new window in the sessions -s could name.
func (d *Driver) NewWindow(ctx context.Context, argv []string) (driver.Block, error) {
	args, err := d.spawnArgv(argv, "window", "new")
	if err != nil {
		return driver.Block{}, err
	}
	stdout, err := d.run.Run(ctx, args, nil)
	if err != nil {
		return driver.Block{}, err
	}
	var out struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	if err := json.Unmarshal(stdout, &out); err != nil {
		return driver.Block{}, fmt.Errorf("rex window new: decoding %q: %w", clip(stdout), err)
	}
	if out.WindowID == "" || len(out.BlockIDs) == 0 {
		return driver.Block{}, fmt.Errorf("rex window new: no window or block in %q", clip(stdout))
	}
	session, err := d.sessionOfWindow(ctx, flagValue(argv, "-s", "--session"), out.WindowID)
	if err != nil {
		return driver.Block{}, err
	}
	b := driver.Block{SessionID: session, ID: out.BlockIDs[0], Window: out.WindowID}
	b.Instance = d.launched(ctx, b)
	return b, nil
}

// sessionOfWindow finds the session holding window: the -s value if it's
// already an ID, else every session with that label (or every session, with
// no -s) is checked for the window.
func (d *Driver) sessionOfWindow(ctx context.Context, target, window string) (string, error) {
	var candidates []string
	if strings.HasPrefix(target, "session:") {
		candidates = []string{target}
	} else {
		l, err := d.sessions(ctx)
		if err != nil {
			return "", err
		}
		for _, s := range l.Sessions {
			if target == "" || s.Label == target || strings.HasSuffix(s.ID, target) {
				candidates = append(candidates, s.ID)
			}
		}
	}
	for _, id := range candidates {
		v, err := d.view(ctx, id)
		if err != nil {
			continue
		}
		for _, w := range v.Windows {
			if w.ID == window {
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("rex: window %s not found in session %q: %w", window, target, driver.ErrWindowGone)
}

func flagValue(argv []string, names ...string) string {
	for i, a := range argv {
		if a == "--" {
			break
		}
		for _, n := range names {
			if a == n && i+1 < len(argv) {
				return argv[i+1]
			}
			if after, ok := strings.CutPrefix(a, n+"="); ok {
				return after
			}
		}
	}
	return ""
}

// launched records a new agent block and the server instance it runs
// under: after a restart the block comes back as a plain shell, so it no
// longer runs what was launched. It returns that instance.
func (d *Driver) launched(ctx context.Context, b driver.Block) string {
	inst, _ := d.serverInstance(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.blocks[b.ID] = blockInfo{session: b.SessionID, instance: inst}
	delete(d.exited, b.ID)
	return inst
}

// Adopt records a block an earlier daemon launched, with the instance it
// was launched under, so Capture reports it exited after a restart.
func (d *Driver) Adopt(b driver.Block) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.blocks[b.ID] = blockInfo{session: b.SessionID, instance: b.Instance}
}

// Instance is the server's current instance_id.
func (d *Driver) Instance(ctx context.Context) (string, error) {
	return d.serverInstance(ctx)
}

// CloseBlock closes a block and ends its program, for good (not
// undoable). A block or session that's already gone is not an error.
func (d *Driver) CloseBlock(ctx context.Context, sessionID, blockID string) error {
	err := d.call(ctx, "block.close", map[string]any{"session_id": sessionID, "block_id": blockID}, nil)
	if errors.Is(err, ErrNoBlock) {
		return nil
	}
	return err
}

// Windows is how many windows the session has (session.view).
func (d *Driver) Windows(ctx context.Context, sessionID string) (int, error) {
	v, err := d.view(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	return len(v.Windows), nil
}

// DestroySession ends a session and its blocks (session.destroy, not
// undoable). A session that's already gone is not an error.
func (d *Driver) DestroySession(ctx context.Context, sessionID string) error {
	err := d.call(ctx, "session.destroy", map[string]any{"session_id": sessionID}, nil)
	if errors.Is(err, ErrNoBlock) {
		return nil
	}
	return err
}

type serverStatus struct {
	InstanceID string `json:"instance_id"`
	PID        int    `json:"pid"`
}

// serverInstance asks the server for its instance_id, which changes on
// every restart.
func (d *Driver) serverInstance(ctx context.Context) (string, error) {
	var st serverStatus
	if err := d.call(ctx, "server.status", map[string]any{}, &st); err != nil {
		return "", err
	}
	d.mu.Lock()
	if d.instance == "" {
		d.instance = st.InstanceID
		d.instances[st.InstanceID] = true
	}
	if st.PID > 0 {
		d.pid = st.PID
	}
	d.mu.Unlock()
	return st.InstanceID, nil
}

// ServerDead says the server's process, as last seen, no longer runs
// (driver.ServerProcess). Unknown is not dead.
func (d *Driver) ServerDead() bool {
	d.mu.Lock()
	pid := d.pid
	d.mu.Unlock()
	return pid > 0 && !processAlive(pid)
}

// sessionOf finds a block's session: from the launch, else by looking.
func (d *Driver) sessionOf(ctx context.Context, block string) (string, error) {
	d.mu.Lock()
	bi, ok := d.blocks[block]
	d.mu.Unlock()
	if ok {
		return bi.session, nil
	}
	l, err := d.sessions(ctx)
	if err != nil {
		return "", err
	}
	for _, s := range l.Sessions {
		var bl struct {
			Blocks []struct {
				ID string `json:"block_id"`
			} `json:"blocks"`
		}
		if err := d.call(ctx, "session.list_blocks", map[string]any{"session_id": s.ID}, &bl); err != nil {
			continue
		}
		for _, b := range bl.Blocks {
			if b.ID == block {
				d.mu.Lock()
				if _, ok := d.blocks[block]; !ok {
					d.blocks[block] = blockInfo{session: s.ID} // instance unknown
				}
				d.mu.Unlock()
				return s.ID, nil
			}
		}
	}
	return "", fmt.Errorf("rex: block %s: %w", block, ErrNoBlock)
}

// --- input and screen ---

// Write types data into the block's pty as one terminal write (one queued
// input, so a bracketed paste and its Enter can't be split by other input).
// Like Rex itself, it succeeds on a block whose program has exited.
func (d *Driver) Write(ctx context.Context, block, data string) error {
	session, err := d.sessionOf(ctx, block)
	if err != nil {
		return err
	}
	var out struct {
		BytesWritten int `json:"bytes_written"`
	}
	if err := d.blockCall(ctx, session, block, "write", map[string]any{"data": data}, &out); err != nil {
		return err
	}
	if out.BytesWritten != len(data) {
		return fmt.Errorf("rex: wrote %d of %d bytes to %s", out.BytesWritten, len(data), block)
	}
	return nil
}

// captureTail is how much of the end of the capture is read when the
// scrollback is large. The screen is the last Rows lines.
const captureTail = 512 << 10

// formatChunk is the most one format or blob_read reply may hold (Rex
// lowers anything larger to it).
const formatChunk = 983040

// Title reads the block's window title.
func (d *Driver) Title(ctx context.Context, sessionID, block string) (string, error) {
	var out struct {
		Title string `json:"title"`
	}
	err := d.blockCall(ctx, sessionID, block, "title", nil, &out)
	return out.Title, err
}

// ProgramStatus reads the block's OSC 7501 records (program_status).
func (d *Driver) ProgramStatus(ctx context.Context, sessionID, block string) ([]driver.ProgramStatus, error) {
	var out struct {
		Records []struct {
			ID           string `json:"id"`
			App          string `json:"app"`
			EffectiveApp string `json:"effective_app"`
			State        string `json:"state"`
			Kind         string `json:"kind"`
			Msg          string `json:"msg"`
		} `json:"records"`
	}
	if err := d.blockCall(ctx, sessionID, block, "program_status", nil, &out); err != nil {
		return nil, err
	}
	recs := make([]driver.ProgramStatus, 0, len(out.Records))
	for _, r := range out.Records {
		app := r.App
		if app == "" {
			app = r.EffectiveApp
		}
		recs = append(recs, driver.ProgramStatus{ID: r.ID, App: app, State: r.State, Kind: r.Kind, Msg: r.Msg})
	}
	return recs, nil
}

// Capture reads the block's screen (VT, with the cursor) and whether its
// program has exited.
func (d *Driver) Capture(ctx context.Context, block string) (driver.Capture, error) {
	session, err := d.sessionOf(ctx, block)
	if err != nil {
		return driver.Capture{}, err
	}
	var size struct {
		Columns int `json:"columns"`
		Rows    int `json:"rows"`
	}
	if err := d.blockCall(ctx, session, block, "size", nil, &size); err != nil {
		return driver.Capture{}, err
	}
	vt, err := d.formatTail(ctx, session, block, max(captureTail, size.Rows*size.Columns*24))
	if err != nil {
		return driver.Capture{}, err
	}
	var proc struct {
		LastExit *struct {
			Code int `json:"exit_code"`
		} `json:"last_exit"`
	}
	if err := d.blockCall(ctx, session, block, "process", nil, &proc); err != nil {
		return driver.Capture{}, err
	}
	rest, row, col := screen.SplitCursor(vt)
	c := driver.Capture{VT: rest, Rows: size.Rows, CursorRow: row, CursorCol: col, Exited: proc.LastExit != nil}
	if c.Exited {
		c.Code = proc.LastExit.Code
	} else {
		// After a server restart the block is a plain shell, not what was
		// launched in it.
		cur, err := d.serverInstance(ctx)
		d.mu.Lock()
		bi := d.blocks[block]
		d.mu.Unlock()
		if err == nil && bi.instance != "" && bi.instance != cur {
			c.Exited = true
		}
	}
	return c, nil
}

// formatTail returns the VT capture with the cursor, or its last tail bytes
// (from a line start) when the scrollback is larger.
func (d *Driver) formatTail(ctx context.Context, session, block string, tail int) (string, error) {
	var f struct {
		Content string `json:"content"`
		ID      int    `json:"id"`
		Total   int    `json:"total"`
	}
	args := map[string]any{"format": "vt", "extra_cursor": true, "max_bytes": formatChunk}
	if err := d.blockCall(ctx, session, block, "format", args, &f); err != nil {
		return "", err
	}
	if f.ID == 0 {
		return f.Content, nil
	}
	// More remains: read the end of the same result. An offset can land
	// inside a character, so drop the first (partial) line.
	off := max(len(f.Content), f.Total-tail)
	var b strings.Builder
	if off == len(f.Content) {
		b.WriteString(f.Content)
	}
	for {
		var r struct {
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		if err := d.blockCall(ctx, session, block, "blob_read", map[string]any{"id": f.ID, "offset": off, "max_bytes": formatChunk}, &r); err != nil {
			return "", err
		}
		b.WriteString(r.Data)
		off += len(r.Data)
		if r.EOF || r.Data == "" {
			break
		}
	}
	s := b.String()
	if !strings.HasPrefix(s, f.Content) {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	return s, nil
}

// Text reads the end of the block's output as text: the format's first
// part, then, when there's more, back from its end in growing reads until
// they hold n lines. A read from inside a line drops that line.
func (d *Driver) Text(ctx context.Context, session, block string, n int) ([]string, bool, error) {
	var f struct {
		Content string `json:"content"`
		ID      int    `json:"id"`
		Total   int    `json:"total"`
	}
	if err := d.blockCall(ctx, session, block, "format", map[string]any{"format": "text", "trim": true, "max_bytes": formatChunk}, &f); err != nil {
		return nil, false, err
	}
	text := f.Content
	if f.ID != 0 {
		var tail []byte
		from, step := f.Total, 256<<10
		for from > len(f.Content) && bytes.Count(tail, []byte("\n")) <= n+1 {
			off := max(len(f.Content), from-step)
			part := make([]byte, 0, from-off)
			for at := off; at < from; {
				var r struct {
					Data string `json:"data"`
				}
				if err := d.blockCall(ctx, session, block, "blob_read", map[string]any{"id": f.ID, "offset": at, "max_bytes": min(formatChunk, from-at)}, &r); err != nil {
					return nil, false, err
				}
				if r.Data == "" {
					break
				}
				got := []byte(r.Data)[:min(len(r.Data), from-at)]
				part = append(part, got...)
				at += len(got)
			}
			tail = append(part, tail...)
			from, step = off, step*2
		}
		if from <= len(f.Content) {
			text = f.Content + string(tail)
		} else if i := bytes.IndexByte(tail, '\n'); i >= 0 {
			text = string(tail[i+1:]) // the read began inside a line, maybe inside a character
		}
		earlier := from > len(f.Content)
		lines, more := lastLines(text, n)
		return lines, earlier || more, nil
	}
	lines, more := lastLines(text, n)
	return lines, more, nil
}

// lastLines is text's last n lines, trailing blank lines dropped, and
// whether there were more before them.
func lastLines(text string, n int) ([]string, bool) {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		return lines[len(lines)-n:], true
	}
	return lines, false
}

type viewResult struct {
	ActiveWindow string `json:"active_window_id"`
	Windows      []struct {
		ID           string `json:"window_id"`
		Label        string `json:"label"`
		FocusedBlock string `json:"focused_block_id"`
		Layers       []struct {
			Blocks []struct {
				ID    string `json:"block_id"`
				Owner string `json:"owner"` // the client that owns it (sets its size)
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

func (d *Driver) view(ctx context.Context, session string) (viewResult, error) {
	var v viewResult
	err := d.call(ctx, "session.view", map[string]any{"session_id": session}, &v)
	return v, err
}

// View reports whether a Rex app client is attached to the session, which
// block of its active window is focused, and which blocks a terminal
// attached with `agentyard attach` owns. Rex 1.0.1 has no per-client
// focus, and focus changes arrive only as session_view_changed and
// active_window_changed, so this is a sample, taken when asked.
func (d *Driver) View(ctx context.Context, sessionID string) (driver.View, error) {
	var cl struct {
		Clients []struct {
			ID   string `json:"client_id"`
			Info struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"info"`
			State string `json:"connection_state"`
		} `json:"clients"`
	}
	if err := d.call(ctx, "session.list_clients", map[string]any{"session_id": sessionID}, &cl); err != nil {
		return driver.View{}, err
	}
	var v driver.View
	attach := map[string]bool{} // connected `agentyard attach` clients
	for _, c := range cl.Clients {
		// A lost connection may come back within 60 s, but nobody is
		// looking through it now.
		if c.State == "lost" {
			continue
		}
		if c.Info.Kind == "app" {
			v.AppAttached = true
		}
		if c.Info.Name == rexattach.ClientName {
			attach[c.ID] = true
		}
	}
	sv, err := d.view(ctx, sessionID)
	if err != nil {
		return driver.View{}, err
	}
	v.ActiveWindow = sv.ActiveWindow
	for _, w := range sv.Windows {
		if w.ID == sv.ActiveWindow {
			v.FocusedBlock = w.FocusedBlock
		}
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if attach[b.Owner] {
					v.Attached = append(v.Attached, b.ID)
				}
			}
		}
	}
	return v, nil
}

// --- the process runner ---

type execRunner struct{ bin string }

func (r execRunner) Run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	cmd := sys.CommandContext(ctx, r.bin, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Env = cleanEnv()
	// Ended with ctx also when something rex started holds its output open.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		e := &Error{Args: args, Stderr: stderr.String(), Err: err}
		if m := codeRe.FindStringSubmatch(e.Stderr); m != nil {
			e.Code = m[1]
		}
		return nil, e
	}
	return stdout.Bytes(), nil
}

// --- tabs ---

// terminalFlavor is the flavor Rex's own "new tab" and split create.
const terminalFlavor = "com.superlogical.terminal.shell"

type procInfo struct {
	LastExit *struct {
		Code int `json:"exit_code"`
	} `json:"last_exit"`
	Child *struct {
		PID   int    `json:"pid"`
		Name  string `json:"name"`
		Path  string `json:"path"`
		Argv0 string `json:"argv0"`
		Cwd   string `json:"cwd"`
	} `json:"child"`
	Foreground *procDesc  `json:"foreground"`
	Ancestors  []procDesc `json:"ancestors"`
}

// Process reads the terminal's process method. A plain tab is the login
// shell Rex starts with no command: on macOS through login(1) (the child
// is login), elsewhere the shell itself as a login shell (argv0 "-bash").
// A tab started with a command runs that command as its child.
func (d *Driver) Process(ctx context.Context, sessionID, block string) (driver.Proc, error) {
	var p procInfo
	if err := d.blockCall(ctx, sessionID, block, "process", nil, &p); err != nil {
		return driver.Proc{}, err
	}
	out := driver.Proc{Exited: p.LastExit != nil}
	if p.LastExit != nil {
		out.Code = p.LastExit.Code
	}
	if c := p.Child; c != nil && c.Name != "" {
		out.Started, out.Program, out.PID, out.Dir = true, c.Name, c.PID, c.Cwd
		out.Shell = c.Name == "login" || strings.HasPrefix(c.Argv0, "-")
	}
	if f := p.Foreground; f != nil {
		out.Foreground, out.Dir = f.label(), cmp.Or(f.Cwd, out.Dir)
		child := -1 // unknown: only a login shell or login(1) above it is its own
		if p.Child != nil {
			child = p.Child.PID
		}
		out.ForegroundSelf = f.own(p.Ancestors, child)
	}
	return out, nil
}

// Ports reads what the block's programs listen on (the terminal's ports
// method), reading the whole list when the reply was cut short.
func (d *Driver) Ports(ctx context.Context, sessionID, block string) (driver.TabPorts, error) {
	var r portsReply
	if err := d.blockCall(ctx, sessionID, block, "ports", nil, &r); err != nil {
		return driver.TabPorts{}, err
	}
	if r.Truncated && r.ID != nil {
		if whole, err := d.blobRead(ctx, sessionID, block, *r.ID); err == nil {
			var full portsReply
			if json.Unmarshal(whole, &full) == nil {
				r = full
			}
		}
	}
	return driver.TabPorts{Status: r.Status, Ports: r.ports()}, nil
}

// blobRead reads a whole stored result (blob_read from offset 0 to eof).
func (d *Driver) blobRead(ctx context.Context, session, block string, id int64) ([]byte, error) {
	var out []byte
	for off := 0; ; {
		var r struct {
			Data string `json:"data"`
			EOF  bool   `json:"eof"`
		}
		if err := d.blockCall(ctx, session, block, "blob_read", map[string]any{"id": id, "offset": off, "max_bytes": formatChunk}, &r); err != nil {
			return nil, err
		}
		out = append(out, r.Data...)
		off += len(r.Data)
		if r.EOF || r.Data == "" || len(out) > 16<<20 {
			return out, nil
		}
	}
}

// Layout lists the session's windows and the blocks in each (every layer).
func (d *Driver) Layout(ctx context.Context, sessionID string) ([]driver.Window, error) {
	var v struct {
		Windows []struct {
			ID     string `json:"window_id"`
			Label  string `json:"label"`
			Layers []struct {
				Blocks []struct {
					ID string `json:"block_id"`
				} `json:"blocks"`
			} `json:"layers"`
		} `json:"windows"`
	}
	if err := d.call(ctx, "session.view", map[string]any{"session_id": sessionID}, &v); err != nil {
		return nil, err
	}
	out := make([]driver.Window, 0, len(v.Windows))
	for _, w := range v.Windows {
		win := driver.Window{ID: w.ID, Label: w.Label}
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				win.Blocks = append(win.Blocks, b.ID)
			}
		}
		out = append(out, win)
	}
	return out, nil
}

// MoveWindow moves the window to the end of the session's window order
// (session.move_window with no before_window_id).
func (d *Driver) MoveWindow(ctx context.Context, sessionID, window string) error {
	return d.call(ctx, "session.move_window", map[string]any{"session_id": sessionID, "window_id": window}, nil)
}

// FocusWindow makes the window the session's active one.
func (d *Driver) FocusWindow(ctx context.Context, sessionID, window string) error {
	return d.call(ctx, "session.focus_window", map[string]any{"session_id": sessionID, "window_id": window}, nil)
}

// Dir reads the terminal's pwd (what its program reported with OSC 7, 9
// or 1337) and its foreground process's cwd (process).
func (d *Driver) Dir(ctx context.Context, sessionID, block string) (reported, local string, err error) {
	var pw struct {
		Pwd string `json:"pwd"`
	}
	if err := d.blockCall(ctx, sessionID, block, "pwd", nil, &pw); err == nil {
		reported = pwdPath(pw.Pwd)
	} else if errors.Is(err, driver.ErrNoBlock) {
		return "", "", err
	}
	var p struct {
		Foreground *struct {
			Cwd string `json:"cwd"`
		} `json:"foreground"`
		Child *struct {
			Cwd string `json:"cwd"`
		} `json:"child"`
	}
	if err := d.blockCall(ctx, sessionID, block, "process", nil, &p); err != nil {
		return reported, "", err
	}
	switch {
	case p.Foreground != nil && p.Foreground.Cwd != "":
		local = p.Foreground.Cwd
	case p.Child != nil:
		local = p.Child.Cwd
	}
	return reported, local, nil
}

// pwdPath is the path of a reported directory: a file:// URL (OSC 7, its
// host dropped) or a plain path. "" if it's neither.
func pwdPath(s string) string {
	if rest, ok := strings.CutPrefix(s, "file://"); ok {
		i := strings.IndexByte(rest, '/')
		if i < 0 {
			return ""
		}
		p := rest[i:]
		if u, err := url.PathUnescape(p); err == nil {
			p = u
		}
		if len(p) > 3 && p[2] == ':' && p[3] == '/' { // file:///C:/… on Windows
			p = p[1:]
		}
		return p
	}
	if strings.HasPrefix(s, "/") {
		return s
	}
	return ""
}

// ReplaceBlock starts argv in a new split beside block (session.new_split
// anchored on it), then closes block with block.close, so the new block
// takes its whole spot in the same window. Rex 1.0.1 has no way to change
// a running block's command. The close is the daemon's, not a client's, so
// Rex.app's undo never brings the old block back.
func (d *Driver) ReplaceBlock(ctx context.Context, sessionID, block string, argv []string, label string, focus bool) (driver.Block, error) {
	if len(argv) == 0 {
		return driver.Block{}, errors.New("rex: replace a block with what? (no command)")
	}
	node := map[string]any{"flavor": terminalFlavor, "options": map[string]any{"command": argv}}
	if label != "" {
		node["label"] = label
	}
	var out struct {
		BlockIDs []string `json:"block_ids"`
	}
	err := d.call(ctx, "session.new_split", map[string]any{
		"session_id": sessionID, "anchor_id": block, "direction": "horizontal", "side": "after",
		"focus": focus, "layout": map[string]any{"block": node},
	}, &out)
	if err != nil {
		return driver.Block{}, err
	}
	if len(out.BlockIDs) == 0 {
		return driver.Block{}, fmt.Errorf("rex session.new_split: no block in the reply")
	}
	nb := driver.Block{SessionID: sessionID, ID: out.BlockIDs[0]}
	nb.Instance = d.launched(ctx, nb)
	if err := d.CloseBlock(ctx, sessionID, block); err != nil {
		return nb, fmt.Errorf("rex: started %s but couldn't close %s: %w", nb.ID, block, err)
	}
	return nb, nil
}

// StartServer starts this driver's Rex server if none answers, and says
// whether it did: `rex -S <addr> server start`, a persistent server, not
// the one rex's autostart makes, which quits once it has no sessions (see
// WithAutostart). Only a local address is started (a socket, or a named
// pipe on Windows): a host label or a TCP address is another machine's.
// Your default server (no address) is never started: agentyard runs its
// own (Own).
func (d *Driver) StartServer(ctx context.Context) (bool, error) {
	if d.server == "" {
		if _, err := d.serverInstance(ctx); err == nil {
			return false, nil
		}
		return false, errors.New("your default Rex server isn't running, and agentyard never starts it")
	}
	if sup := d.supervisor(); sup != nil {
		return sup.Ensure(ctx)
	}
	return d.Own("").Ensure(ctx)
}

func (d *Driver) supervisor() *Own {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sup
}

// localServer reports whether the server is on this machine: a unix://
// address, a socket path or a named pipe.
func (d *Driver) localServer() bool {
	s := d.server
	return strings.HasPrefix(s, "unix://") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "npipe://")
}
