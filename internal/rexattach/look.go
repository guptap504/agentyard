package rexattach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Window is one window of a Rex session, in the session's order.
type Window struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Block  string `json:"block,omitempty"` // its focused block
	Active bool   `json:"active,omitempty"`
}

// LookOptions says which session to look at, and which window's screen.
type LookOptions struct {
	Addr      string
	SessionID string // or Session, its label
	Session   string
	Window    string // the window to read, by ID or label ("" = the active one)
	Lines     int    // how many of its last lines to read (0: none)
	Version   string
}

// Peek is a session's windows and, if asked, the last lines of one.
type Peek struct {
	SessionID string
	Windows   []Window
	Window    string   // the ID of the window read
	Lines     []string // its last lines, as plain text (trailing blanks dropped)
}

// peekTail is how much of the end of a window's text is read: enough for a
// preview, however long the scrollback is.
const peekTail = 48 << 10

// Look lists a session's windows and reads the end of one window's screen
// as text, for a preview. Its connection attaches to the session only for
// the reads: it owns no block, so it changes nothing anybody sees and no
// block's size.
func Look(ctx context.Context, o LookOptions) (Peek, error) {
	ep, err := parseAddr(o.Addr)
	if err != nil {
		return Peek{}, err
	}
	ct, err := dialControl(ctx, ep, LookName, o.Version)
	if err != nil {
		return Peek{}, err
	}
	defer ct.close()
	sid := o.SessionID
	if sid == "" {
		if sid, err = findSession(ctx, ct, o.Session); err != nil {
			return Peek{}, err
		}
	}
	// Rex answers session.view, and block methods, only on a connection
	// attached to the session; this one owns nothing and closes at once.
	var view json.RawMessage
	if err := ct.call(ctx, "session.attach", map[string]any{"session_id": sid}, &view); err != nil {
		return Peek{}, err
	}
	wins, err := parseWindows(view)
	if err != nil {
		return Peek{}, err
	}
	p := Peek{SessionID: sid, Windows: wins}
	if o.Lines <= 0 {
		return p, nil
	}
	var w *Window
	for i := range wins {
		if (o.Window == "" && wins[i].Active) || (o.Window != "" && (wins[i].ID == o.Window || wins[i].Label == o.Window)) {
			w = &wins[i]
			break
		}
	}
	if w == nil {
		if o.Window != "" {
			return p, fmt.Errorf("the session has no window %q", o.Window)
		}
		if len(wins) == 0 {
			return p, nil
		}
		w = &wins[0]
	}
	p.Window = w.ID
	if w.Block == "" {
		return p, nil
	}
	text, err := tailText(ctx, ct, sid, w.Block)
	if err != nil {
		return p, err
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	p.Lines = lines[max(0, len(lines)-o.Lines):]
	return p, nil
}

// tailText is the end of the block's screen and scrollback as plain text.
func tailText(ctx context.Context, ct *control, sid, block string) (string, error) {
	var f struct {
		Content string `json:"content"`
		ID      int    `json:"id"`
		Total   int    `json:"total"`
	}
	if err := ct.blockCall(ctx, "com.superlogical.terminal.format", sid, block,
		map[string]any{"format": "text", "trim": true, "max_bytes": peekTail}, &f); err != nil {
		return "", err
	}
	if f.ID == 0 {
		return f.Content, nil
	}
	var r struct {
		Data string `json:"data"`
	}
	off := max(len(f.Content), f.Total-peekTail)
	if err := ct.blockCall(ctx, "com.superlogical.terminal.blob_read", sid, block,
		map[string]any{"id": f.ID, "offset": off, "max_bytes": peekTail}, &r); err != nil {
		return "", err
	}
	s := r.Data
	if i := strings.IndexByte(s, '\n'); i >= 0 && off > len(f.Content) {
		s = s[i+1:] // the offset may land inside a line, or a character
	}
	return s, nil
}

func findSession(ctx context.Context, ct *control, label string) (string, error) {
	var list struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err := ct.call(ctx, "session.list", map[string]any{}, &list); err != nil {
		return "", err
	}
	for _, s := range list.Sessions {
		if s.Label == label || s.ID == label {
			return s.ID, nil
		}
	}
	return "", GoneError(fmt.Sprintf("Rex has no session %q", label))
}

// parseWindows reads session.view's windows, at the top level or under
// "view".
func parseWindows(view json.RawMessage) ([]Window, error) {
	type win struct {
		ID      string `json:"window_id"`
		Label   string `json:"label"`
		Focused string `json:"focused_block_id"`
	}
	type sv struct {
		Active  string `json:"active_window_id"`
		Windows []win  `json:"windows"`
	}
	var top struct {
		sv
		View *sv `json:"view"`
	}
	if err := json.Unmarshal(view, &top); err != nil {
		return nil, fmt.Errorf("reading the session view: %w", err)
	}
	v := top.sv
	if top.View != nil {
		v = *top.View
	}
	out := make([]Window, 0, len(v.Windows))
	for _, x := range v.Windows {
		out = append(out, Window{ID: x.ID, Label: x.Label, Block: x.Focused, Active: x.ID == v.Active})
	}
	return out, nil
}

// CloseWindow closes one of a session's windows (o.Window, its ID) and
// ends what runs in it, for good: a person closing a shell's tab. It
// refuses nothing; the caller keeps the agent's own window, whose closing
// stops the agent.
func CloseWindow(ctx context.Context, o LookOptions) error {
	if o.Window == "" {
		return errors.New("rexattach: no window to close")
	}
	ep, err := parseAddr(o.Addr)
	if err != nil {
		return err
	}
	ct, err := dialControl(ctx, ep, LookName, o.Version)
	if err != nil {
		return err
	}
	defer ct.close()
	sid := o.SessionID
	if sid == "" {
		if sid, err = findSession(ctx, ct, o.Session); err != nil {
			return err
		}
	}
	var view json.RawMessage
	if err := ct.call(ctx, "session.attach", map[string]any{"session_id": sid}, &view); err != nil {
		return err
	}
	err = ct.call(ctx, "session.close_window", map[string]any{"session_id": sid, "window_id": o.Window}, nil)
	if e, ok := errors.AsType[*APIError](err); ok && e.Code == "not_found" {
		return nil // closed already: its program ended, or they asked twice
	}
	return err
}
