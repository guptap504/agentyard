package mockmodel

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// wsClient is a minimal masked-frame client, enough to act like Codex.
type wsClient struct {
	c net.Conn
	r *bufio.Reader
}

func dialWS(t *testing.T, s *Server) *wsClient {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(s.URL(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	key := "dGhlIHNhbXBsZSBub25jZQ=="
	fmt.Fprintf(c, "GET /v1/responses HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\nAuthorization: Bearer SMOL_PLACEHOLDER_ws\r\n"+
		"openai-beta: responses_websockets=2026-02-06\r\n\r\n", key)
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Fatalf("handshake %d %v", resp.StatusCode, resp.Header)
	}
	return &wsClient{c: c, r: r}
}

func (w *wsClient) send(t *testing.T, op byte, payload []byte) {
	t.Helper()
	hdr := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	mask := []byte{1, 2, 3, 4}
	hdr = append(hdr, mask...)
	b := make([]byte, n)
	for i := range payload {
		b[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.c.Write(append(hdr, b...)); err != nil {
		t.Fatal(err)
	}
}

func (w *wsClient) sendJSON(t *testing.T, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	w.send(t, 0x1, b)
}

func (w *wsClient) recv(t *testing.T) (byte, []byte) {
	t.Helper()
	var h [2]byte
	if _, err := io.ReadFull(w.r, h[:]); err != nil {
		t.Fatal(err)
	}
	if h[1]&0x80 != 0 {
		t.Fatal("server frame is masked")
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		io.ReadFull(w.r, b[:])
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		io.ReadFull(w.r, b[:])
		n = binary.BigEndian.Uint64(b[:])
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(w.r, p); err != nil {
		t.Fatal(err)
	}
	return h[0] & 0x0f, p
}

// events reads frames until a terminal event.
func (w *wsClient) events(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for {
		op, p := w.recv(t)
		if op != 0x1 {
			t.Fatalf("opcode %d", op)
		}
		var m map[string]any
		if err := json.Unmarshal(p, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
		if m["type"] == "response.completed" || m["type"] == "error" {
			return out
		}
	}
}

func wsCreate(input []any, extra map[string]any) map[string]any {
	m := codexRequest(input...)
	delete(m, "stream")
	m["type"] = "response.create"
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestResponsesWebSocketIncremental(t *testing.T) {
	s := New(Script{WebSocket: true, Turns: []Turn{
		Call("slow_echo", `{"text":"ws"}`).On("echo ws"),
		Say("Echoed ws.").On("echo ws"),
	}})
	defer s.Close()
	w := dialWS(t, s)
	defer w.c.Close()

	// Codex's prewarm: generate=false, no turn used.
	in := append(codexPreamble(), inputText("user", "echo ws please"))
	w.sendJSON(t, wsCreate(in[:2], map[string]any{"generate": false}))
	evs := w.events(t)
	warm := at(evs[len(evs)-1], "response", "id").(string)
	if s.Remaining() != 2 {
		t.Fatal("prewarm used a turn")
	}

	// A ping in between is answered with a pong.
	w.send(t, 0x9, []byte("p"))
	if op, p := w.recv(t); op != 0xA || string(p) != "p" {
		t.Fatalf("pong %d %q", op, p)
	}

	// Inference continues the warmup with only the new item; a large frame
	// exercises the 16-bit length.
	big := strings.Repeat("x", 70000)
	w.sendJSON(t, wsCreate([]any{inputText("user", "echo ws please "+big)}, map[string]any{"previous_response_id": warm}))
	evs = w.events(t)
	var call map[string]any
	for i, e := range evs {
		if e["sequence_number"] != float64(i) {
			t.Fatalf("sequence %v at %d", e["sequence_number"], i)
		}
		if e["type"] == "response.output_item.done" {
			call = e["item"].(map[string]any)
		}
	}
	if call == nil || call["name"] != "slow_echo" || call["namespace"] != "mcp__agentyard" {
		t.Fatalf("events %v", evs)
	}
	r := lastRequest(t, s)
	if !r.WebSocket || r.Turn != 0 || !strings.Contains(r.UserText, "environment_context") || !r.Auth.Is("SMOL_PLACEHOLDER_ws") {
		t.Fatalf("request %+v", r.Turn)
	}
	first := at(evs[len(evs)-1], "response", "id").(string)

	// The tool output arrives as the only new item.
	w.sendJSON(t, wsCreate([]any{map[string]any{"type": "function_call_output", "call_id": call["call_id"], "output": "ws"}},
		map[string]any{"previous_response_id": first}))
	evs = w.events(t)
	if got := at(evs[len(evs)-1], "response", "output", 0, "content", 0, "text"); got != "Echoed ws." {
		t.Fatalf("reply %v", got)
	}
	r = lastRequest(t, s)
	if r.Turn != 1 || len(r.ToolResults) != 1 || r.ToolResults[0].Name != "slow_echo" || !strings.Contains(r.UserText, "echo ws please") {
		t.Fatalf("request turn %d results %+v", r.Turn, r.ToolResults)
	}

	// An unknown previous response is an error event, not a hang.
	w.sendJSON(t, wsCreate(nil, map[string]any{"previous_response_id": "resp_nope"}))
	evs = w.events(t)
	if evs[0]["type"] != "error" || at(evs[0], "error", "code") != "previous_response_not_found" {
		t.Fatalf("events %v", evs)
	}

	// Close is echoed.
	w.send(t, 0x8, []byte{0x03, 0xe8})
	if op, _ := w.recv(t); op != 0x8 {
		t.Fatalf("close reply opcode %d", op)
	}
}
