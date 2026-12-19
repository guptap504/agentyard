// Package main is P12: attach to a Rex terminal block from a plain terminal
// (kitty), using Rex's control API (rex.control.v1) and a data connection
// (rex.data.terminal.v1). Protocol: GET /llms.txt on any Rex server.
package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

const apiRevision = 31

// Control is one rex.control.v1 connection: requests by id, events to a channel.
type Control struct {
	c      *websocket.Conn
	nextID atomic.Int64
	mu     sync.Mutex
	wait   map[string]chan envelope
	Events chan envelope
	done   chan struct{}
	err    error
}

type envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *apiError       `json:"error,omitempty"`
	Event   string          `json:"event,omitempty"`
	Seq     int64           `json:"seq,omitempty"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *apiError) Error() string { return e.Code + ": " + e.Message }

// httpClient dials the server's Unix socket for any URL.
func httpClient(sock string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
}

// DialControl opens the control connection and does the hello/welcome.
func DialControl(ctx context.Context, sock string) (*Control, error) {
	c, _, err := websocket.Dial(ctx, "ws://localhost/api/control", &websocket.DialOptions{
		HTTPClient:   httpClient(sock),
		Subprotocols: []string{"rex.control.v1"},
	})
	if err != nil {
		return nil, fmt.Errorf("control dial: %w", err)
	}
	c.SetReadLimit(1 << 20)
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "api_revision": apiRevision,
		"client": map[string]string{"kind": "cli", "name": "agentyard-attach-spike", "version": "0.0.1", "platform": "macos"},
	})
	if err := c.Write(ctx, websocket.MessageText, hello); err != nil {
		return nil, err
	}
	_, b, err := c.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("welcome: %w", err)
	}
	var w struct {
		Type, Protocol string
	}
	if json.Unmarshal(b, &w) != nil || w.Type != "welcome" || w.Protocol != "rex.control.v1" {
		return nil, fmt.Errorf("unexpected welcome: %s", b)
	}
	ct := &Control{c: c, wait: map[string]chan envelope{}, Events: make(chan envelope, 256), done: make(chan struct{})}
	go ct.readLoop()
	return ct, nil
}

func (ct *Control) readLoop() {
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
			e.Payload = b // keep the whole event
			select {
			case ct.Events <- e:
			default: // drop if nobody reads
			}
		}
	}
}

// Call sends a request and decodes its payload into out (if non-nil).
func (ct *Control) Call(ctx context.Context, method string, payload any, out any) error {
	id := strconv.FormatInt(ct.nextID.Add(1), 10)
	ch := make(chan envelope, 1)
	ct.mu.Lock()
	ct.wait[id] = ch
	ct.mu.Unlock()
	req, _ := json.Marshal(envelope{Type: "request", ID: id, Method: method, Payload: mustJSON(payload)})
	if err := ct.c.Write(ctx, websocket.MessageText, req); err != nil {
		return err
	}
	select {
	case e := <-ch:
		if e.Error != nil {
			return fmt.Errorf("%s: %w", method, e.Error)
		}
		if out != nil {
			return json.Unmarshal(e.Payload, out)
		}
		return nil
	case <-ct.done:
		return fmt.Errorf("%s: connection closed: %v", method, ct.err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// BlockCall calls a block method: {session_id, block_id, args}.
func (ct *Control) BlockCall(ctx context.Context, method, session, block string, args any, out any) error {
	return ct.Call(ctx, method, map[string]any{"session_id": session, "block_id": block, "args": args}, out)
}

func (ct *Control) Close() error { return ct.c.Close(websocket.StatusNormalClosure, "") }

func mustJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// Stream is one rex.data.terminal.v1 data connection.
type Stream struct {
	c     *websocket.Conn
	Nonce uint64
	Token [16]byte
	Keep  uint32 // ms the server keeps the stream for a resume
	Recv  uint64 // stream bytes consumed so far
}

var rejectReasons = map[byte]string{
	1: "unknown or used ticket", 2: "already connected", 3: "stream unavailable",
	4: "limit", 5: "malformed handshake", 6: "server failed", 7: "wrong subprotocol",
}

// OpenStream asks for a ticket and opens the terminal's data connection.
func OpenStream(ctx context.Context, sock string, ct *Control, session, block string) (*Stream, error) {
	var tk struct {
		Ticket string `json:"ticket"`
	}
	if err := ct.Call(ctx, "data.connect", map[string]any{
		"session_id": session, "block_id": block, "data_ref_id": "terminal", "subprotocol": "rex.data.terminal.v1",
	}, &tk); err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(tk.Ticket)
	if err != nil || len(raw) != 16 {
		return nil, fmt.Errorf("bad ticket %q", tk.Ticket)
	}
	c, _, err := websocket.Dial(ctx, "ws://localhost/api/data", &websocket.DialOptions{
		HTTPClient:   httpClient(sock),
		Subprotocols: []string{"rex.data.terminal.v1"},
	})
	if err != nil {
		return nil, fmt.Errorf("data dial: %w", err)
	}
	c.SetReadLimit(4 << 20)
	if err := c.Write(ctx, websocket.MessageBinary, append([]byte{0x01}, raw...)); err != nil {
		return nil, err
	}
	_, b, err := c.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("data welcome: %w", err)
	}
	switch {
	case len(b) == 2 && b[0] == 0x82:
		return nil, fmt.Errorf("data REJECT 0x%02x (%s)", b[1], rejectReasons[b[1]])
	case len(b) != 32 || b[0] != 0x81:
		return nil, fmt.Errorf("unexpected data welcome % x", b)
	}
	s := &Stream{c: c}
	copy(s.Token[:], b[1:17])
	s.Keep = binary.LittleEndian.Uint32(b[20:24])
	s.Nonce = binary.LittleEndian.Uint64(b[24:32])
	return s, nil
}

// Read returns the next chunk of stream bytes.
func (s *Stream) Read(ctx context.Context) ([]byte, error) {
	for {
		t, b, err := s.c.Read(ctx)
		if err != nil {
			return nil, err
		}
		if t != websocket.MessageBinary {
			continue
		}
		s.Recv += uint64(len(b))
		return b, nil
	}
}

// Close ends the stream (status 1000 ends it for good, as documented).
func (s *Stream) Close() error { return s.c.Close(websocket.StatusNormalClosure, "") }

// CloseStatus reports the WebSocket close status and reason of err, if any.
func CloseStatus(err error) (int, string, bool) {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return int(ce.Code), ce.Reason, true
	}
	return 0, "", false
}
