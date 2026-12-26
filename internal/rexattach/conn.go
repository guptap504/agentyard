// Package rexattach attaches a plain terminal (kitty, Ghostty, iTerm…) to
// a terminal block of a Rex session, as `tmux attach` does, without
// Rex.app (spike P12).
//
// It speaks Rex's documented API (GET /llms.txt on any Rex server):
//   - a control connection (rex.control.v1, JSON over a WebSocket at
//     /api/control) to find the block, own it, resize it and type into it;
//   - a data connection (rex.data.terminal.v1, a binary WebSocket at
//     /api/data) that streams everything the block's program prints.
package rexattach

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/sys"
)

// apiRevision is the control API revision this client was written for
// (Rex 1.0.1 speaks 0 through 31).
const apiRevision = 31

// ClientName is how an attached terminal names itself to Rex. The broker
// counts a block owned by a client of this name as a person at the pane.
const ClientName = "agentyard attach"

// LookName is the name Rex shows for Look's short connections, which never
// own a block.
const LookName = "agentyard look"

// Subprotocols.
const (
	controlProtocol  = "rex.control.v1"
	terminalProtocol = "rex.data.terminal.v1"
)

// blockClosedStatus is the data connection's close status when its block
// closed (Rex's "block closed": don't reconnect).
const blockClosedStatus = 4000

// endpoint is a Rex server address made dialable: a unix socket path, or
// a host:port.
type endpoint struct {
	unix  string // socket path
	npipe string // a Windows named pipe (\\.\pipe\rex-<SID>)
	host  string // host:port
	pipe  string // a registered pipe:// address (RegisterDialer)
}

// parseAddr reads a Rex server address as rex -S takes it: unix:///path
// (percent-encoded, as `rex server status` prints it), a bare absolute
// path, or host:port.
func parseAddr(addr string) (endpoint, error) {
	switch {
	case strings.HasPrefix(addr, pipeScheme):
		if _, ok := dialerOf(addr); !ok {
			return endpoint{}, fmt.Errorf("Rex server %q: its connection has closed", addr)
		}
		return endpoint{pipe: addr}, nil
	case sys.IsPipe(addr):
		p, _ := sys.PipePath(addr)
		return endpoint{npipe: p}, nil
	case strings.HasPrefix(addr, "unix://"):
		u, err := url.Parse(addr)
		if err != nil || u.Path == "" {
			return endpoint{}, fmt.Errorf("bad Rex server address %q", addr)
		}
		return endpoint{unix: u.Path}, nil
	case strings.HasPrefix(addr, "/"):
		return endpoint{unix: addr}, nil
	case addr == "":
		return endpoint{}, errors.New("no Rex server address")
	default:
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return endpoint{}, fmt.Errorf("Rex server %q: attach needs a unix socket or host:port", addr)
		}
		return endpoint{host: addr}, nil
	}
}

func (e endpoint) url(path string) string {
	if e.unix != "" || e.pipe != "" || e.npipe != "" {
		return "ws://localhost" + path // any host name works over a socket or pipe
	}
	return "ws://" + e.host + path
}

func (e endpoint) client() *http.Client {
	if e.pipe != "" {
		return &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				d, ok := dialerOf(e.pipe)
				if !ok {
					return nil, fmt.Errorf("Rex server %q: its connection has closed", e.pipe)
				}
				return d(ctx)
			},
			DisableKeepAlives: true, // each connection is a process of its own
		}}
	}
	if e.npipe != "" {
		return &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return sys.DialPipe(ctx, e.npipe) },
		}}
	}
	if e.unix == "" {
		return nil
	}
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", e.unix)
		},
	}}
}

// envelope is one control message, in either direction.
type envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *APIError       `json:"error,omitempty"`
	Event   string          `json:"event,omitempty"`
}

// APIError is a failed control request.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

// Event is one control event: its name and the whole message.
type Event struct {
	Name string
	Raw  json.RawMessage
}

// control is one rex.control.v1 connection.
type control struct {
	c      *websocket.Conn
	nextID atomic.Int64
	mu     sync.Mutex
	wait   map[string]chan envelope
	events chan Event
	done   chan struct{}
	err    error
}

func dialControl(ctx context.Context, ep endpoint, name, version string) (*control, error) {
	c, _, err := websocket.Dial(ctx, ep.url("/api/control"), &websocket.DialOptions{
		HTTPClient: ep.client(), Subprotocols: []string{controlProtocol},
	})
	if err != nil {
		return nil, fmt.Errorf("connecting to Rex: %w", err)
	}
	c.SetReadLimit(1 << 20)
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "api_revision": apiRevision,
		"client": map[string]string{"kind": "cli", "name": name, "version": version},
	})
	if err := c.Write(ctx, websocket.MessageText, hello); err != nil {
		c.CloseNow()
		return nil, err
	}
	_, b, err := c.Read(ctx)
	if err != nil {
		c.CloseNow()
		return nil, fmt.Errorf("Rex welcome: %w", err)
	}
	var w struct{ Type, Protocol string }
	if json.Unmarshal(b, &w) != nil || w.Type != "welcome" || w.Protocol != controlProtocol {
		c.CloseNow()
		return nil, fmt.Errorf("unexpected Rex welcome: %.200s", b)
	}
	ct := &control{c: c, wait: map[string]chan envelope{}, events: make(chan Event, 64), done: make(chan struct{})}
	crash.Go(ct.readLoop)
	return ct, nil
}

func (ct *control) readLoop() {
	defer close(ct.done)
	for {
		_, b, err := ct.c.Read(context.Background())
		if err != nil {
			ct.err = err
			return
		}
		var e envelope
		if json.Unmarshal(b, &e) != nil {
			continue
		}
		switch e.Type {
		case "response":
			ct.mu.Lock()
			ch := ct.wait[e.ID]
			delete(ct.wait, e.ID)
			ct.mu.Unlock()
			if ch != nil {
				ch <- e
			}
		case "event":
			select {
			case ct.events <- Event{Name: e.Event, Raw: b}:
			default: // nobody is keeping up: events are hints here, never state
			}
		}
	}
}

// call sends a request and decodes its payload into out (if non-nil).
func (ct *control) call(ctx context.Context, method string, payload any, out any) error {
	id := strconv.FormatInt(ct.nextID.Add(1), 10)
	ch := make(chan envelope, 1)
	ct.mu.Lock()
	ct.wait[id] = ch
	ct.mu.Unlock()
	defer func() {
		ct.mu.Lock()
		delete(ct.wait, id)
		ct.mu.Unlock()
	}()
	var p json.RawMessage
	if payload != nil {
		var err error
		if p, err = json.Marshal(payload); err != nil {
			return err
		}
	}
	req, _ := json.Marshal(envelope{Type: "request", ID: id, Method: method, Payload: p})
	if err := ct.c.Write(ctx, websocket.MessageText, req); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	var e envelope
	select {
	case e = <-ch:
	case <-ct.done:
		select {
		case e = <-ch: // it answered before it closed
		default:
			return fmt.Errorf("%s: the Rex connection closed", method)
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	if e.Error != nil {
		return fmt.Errorf("%s: %w", method, e.Error)
	}
	if out != nil && len(e.Payload) > 0 {
		return json.Unmarshal(e.Payload, out)
	}
	return nil
}

// blockCall calls a block method: {session_id, block_id, args}.
func (ct *control) blockCall(ctx context.Context, method, session, block string, args any, out any) error {
	return ct.call(ctx, method, map[string]any{"session_id": session, "block_id": block, "args": args}, out)
}

func (ct *control) close() { ct.c.Close(websocket.StatusNormalClosure, "") }

// stream is one rex.data.terminal.v1 connection, or a run of them joined
// by RESUMEs.
type stream struct {
	ep    endpoint
	c     *websocket.Conn
	nonce uint64
	token [16]byte
	keep  time.Duration // how long the server keeps the stream for a resume
	recv  uint64        // stream bytes used, across every connection
}

var rejectReasons = map[byte]string{
	1: "unknown, expired or used ticket", 2: "this client already streams that block",
	3: "the stream isn't available", 4: "a server limit", 5: "malformed handshake",
	6: "the server failed", 7: "wrong subprotocol",
}

// RejectError is a REJECT from the data handshake.
type RejectError struct{ Reason byte }

func (e RejectError) Error() string {
	if s, ok := rejectReasons[e.Reason]; ok {
		return "Rex refused the terminal stream: " + s
	}
	return fmt.Sprintf("Rex refused the terminal stream (reason 0x%02x)", e.Reason)
}

// openStream asks for a ticket and opens the block's terminal stream.
func openStream(ctx context.Context, ep endpoint, ct *control, session, block string) (*stream, error) {
	var tk struct {
		Ticket string `json:"ticket"`
	}
	if err := ct.call(ctx, "data.connect", map[string]any{
		"session_id": session, "block_id": block, "data_ref_id": "terminal", "subprotocol": terminalProtocol,
	}, &tk); err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(tk.Ticket)
	if err != nil || len(raw) != 16 {
		return nil, fmt.Errorf("Rex sent a malformed data ticket")
	}
	s := &stream{ep: ep}
	return s, s.handshake(ctx, append([]byte{0x01}, raw...))
}

// resume reopens a dropped stream from the first byte not yet used.
func (s *stream) resume(ctx context.Context) error {
	msg := make([]byte, 25)
	msg[0] = 0x02
	copy(msg[1:17], s.token[:])
	binary.LittleEndian.PutUint64(msg[17:], s.recv)
	nonce := s.nonce
	if err := s.handshake(ctx, msg); err != nil {
		return err
	}
	if s.nonce != nonce {
		return errors.New("Rex resumed a different stream")
	}
	return nil
}

func (s *stream) handshake(ctx context.Context, hello []byte) error {
	c, _, err := websocket.Dial(ctx, s.ep.url("/api/data"), &websocket.DialOptions{
		HTTPClient: s.ep.client(), Subprotocols: []string{terminalProtocol},
	})
	if err != nil {
		return fmt.Errorf("opening the terminal stream: %w", err)
	}
	c.SetReadLimit(4 << 20)
	if err := c.Write(ctx, websocket.MessageBinary, hello); err != nil {
		c.CloseNow()
		return err
	}
	_, b, err := c.Read(ctx)
	if err != nil {
		c.CloseNow()
		return fmt.Errorf("terminal stream handshake: %w", err)
	}
	switch {
	case len(b) == 2 && b[0] == 0x82:
		c.CloseNow()
		return RejectError{Reason: b[1]}
	case len(b) != 32 || b[0] != 0x81:
		c.CloseNow()
		return fmt.Errorf("unexpected terminal stream welcome (%d bytes)", len(b))
	}
	if s.c != nil {
		s.c.CloseNow()
	}
	s.c = c
	copy(s.token[:], b[1:17])
	s.keep = time.Duration(binary.LittleEndian.Uint32(b[20:24])) * time.Millisecond
	s.nonce = binary.LittleEndian.Uint64(b[24:32])
	return nil
}

// read returns the next chunk of stream bytes, counted as used.
func (s *stream) read(ctx context.Context) ([]byte, error) {
	for {
		t, b, err := s.c.Read(ctx)
		if err != nil {
			return nil, err
		}
		if t != websocket.MessageBinary {
			continue
		}
		s.recv += uint64(len(b))
		return b, nil
	}
}

// close ends the stream for good (status 1000).
func (s *stream) close() {
	if s.c != nil {
		s.c.Close(websocket.StatusNormalClosure, "")
	}
}

// closeStatus is err's WebSocket close status, or -1 when the connection
// dropped without one.
func closeStatus(err error) (int, string) {
	if ce, ok := errors.AsType[websocket.CloseError](err); ok {
		return int(ce.Code), ce.Reason
	}
	return -1, ""
}
