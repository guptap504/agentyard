package mockmodel

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

func isUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

// serveWebSocket answers the Responses WebSocket transport (a harness may try
// it first). Without Script.WebSocket it refuses with 426, which that takes as
// "use HTTPS" at once. With it, each response.create message is answered with
// the same events the SSE stream carries, one JSON text frame each.
func (s *Server) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	rec := s.newRequest(r, APIResponses, nil)
	s.update(rec, func(q *Request) { q.WebSocket = true })
	if !s.script.WebSocket {
		apiError(w, APIResponses, http.StatusUpgradeRequired, "mockmodel: WebSocket transport is off; use HTTPS")
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		apiError(w, APIResponses, http.StatusBadRequest, "mockmodel: missing Sec-WebSocket-Key")
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		apiError(w, APIResponses, http.StatusInternalServerError, "mockmodel: cannot hijack")
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.conns[conn] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		conn.Close()
	}()
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(sum[:]))
	if rw.Flush() != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-s.done:
			conn.Close()
		case <-ctx.Done():
		}
	}()
	ws := &wsConn{c: conn, r: rw.Reader}
	history := map[string][]any{} // response id → its full input and output
	for {
		data, err := ws.read()
		if err != nil {
			return
		}
		var head struct {
			Type     string `json:"type"`
			Previous string `json:"previous_response_id"`
			Generate *bool  `json:"generate"`
		}
		if json.Unmarshal(data, &head) != nil || head.Type != "response.create" {
			continue
		}
		q := s.newRequest(r, APIResponses, data)
		var prior []any
		if head.Previous != "" {
			var known bool
			if prior, known = history[head.Previous]; !known {
				msg := "mockmodel: previous_response_id " + head.Previous + " is not on this connection"
				s.update(q, func(q *Request) { q.WebSocket, q.Err = true, msg })
				ws.writeJSON(map[string]any{"type": "error", "status": 400, "error": map[string]any{
					"type": "invalid_request_error", "code": "previous_response_not_found", "message": msg}})
				continue
			}
		}
		c, items, err := parseResponses(data, prior)
		if err != nil {
			s.update(q, func(q *Request) { q.WebSocket, q.Err = true, err.Error() })
			ws.writeJSON(map[string]any{"type": "error", "status": 400, "error": map[string]any{
				"type": "invalid_request_error", "message": "mockmodel: " + err.Error()}})
			continue
		}
		c.stream = true
		respID := s.id("resp")
		if head.Generate != nil && !*head.Generate {
			// A prewarm: connection setup, not an inference.
			s.update(q, func(q *Request) { q.WebSocket, q.Model, q.Tools = true, c.model, c.toolNames() })
			s.emitResponses(ctx, ws.writeJSON, c, plan{}, respID)
			history[respID] = items
			continue
		}
		p := s.pick(c, q)
		s.update(q, func(q *Request) { q.WebSocket = true })
		if p.status != 0 {
			if !s.sleep(ctx, p.delay) {
				return
			}
			msg := p.text
			if msg == "" {
				msg = http.StatusText(p.status)
			}
			ws.writeJSON(map[string]any{"type": "error", "status": p.status, "error": map[string]any{
				"type": "server_error", "message": msg}})
			continue
		}
		output, ok := s.emitResponses(ctx, ws.writeJSON, c, p, respID)
		if !ok {
			s.update(q, func(q *Request) { q.Canceled = true })
			return
		}
		history[respID] = append(items, output...)
	}
}

// wsConn is the server side of a WebSocket (RFC 6455), without extensions.
type wsConn struct {
	c net.Conn
	r *bufio.Reader
}

// read returns the next text or binary message, answering pings and closes.
func (ws *wsConn) read() ([]byte, error) {
	var msg []byte
	for {
		var h [2]byte
		if _, err := io.ReadFull(ws.r, h[:]); err != nil {
			return nil, err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(ws.r, b[:]); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(ws.r, b[:]); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		if n > 256<<20 {
			return nil, errors.New("websocket frame too large")
		}
		var mask [4]byte
		if h[1]&0x80 != 0 {
			if _, err := io.ReadFull(ws.r, mask[:]); err != nil {
				return nil, err
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(ws.r, payload); err != nil {
			return nil, err
		}
		if h[1]&0x80 != 0 {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case 0x8: // close
			ws.write(0x8, payload)
			return nil, io.EOF
		case 0x9: // ping
			if err := ws.write(0xA, payload); err != nil {
				return nil, err
			}
		case 0xA: // pong
		default: // 0 continuation, 1 text, 2 binary
			msg = append(msg, payload...)
			if fin {
				return msg, nil
			}
		}
	}
}

func (ws *wsConn) write(op byte, payload []byte) error {
	hdr := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	_, err := ws.c.Write(append(hdr, payload...))
	return err
}

func (ws *wsConn) writeJSON(v map[string]any) error {
	b, _ := json.Marshal(v)
	return ws.write(0x1, b)
}
