// Package wire is the shim <-> broker framing: newline-delimited JSON-RPC 2.0
// over a Unix stream socket (see spikes/README.md).
//
//	shim  -> broker  request       {"jsonrpc":"2.0","id":7,"method":"a2a_wait","params":{"seconds":600,"progress":true}}
//	broker -> shim   notification  {"jsonrpc":"2.0","method":"progress","params":{"id":7,"progress":10,"total":600,"message":"..."}}
//	broker -> shim   response      {"jsonrpc":"2.0","id":7,"result":{...}}   or "error":{"code":..,"message":..}
//	shim  -> broker  notification  {"jsonrpc":"2.0","method":"cancel","params":{"id":7}}   (MCP client cancelled / went away)
package wire

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
)

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Msg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Progress is the params of a broker -> shim "progress" notification.
type Progress struct {
	ID       json.RawMessage `json:"id"`
	Progress float64         `json:"progress"`
	Total    float64         `json:"total,omitempty"`
	Message  string          `json:"message,omitempty"`
}

// Cancel is the params of a shim -> broker "cancel" notification.
type Cancel struct {
	ID json.RawMessage `json:"id"`
}

// Writer serialises whole lines; safe for concurrent use.
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

func (w *Writer) Send(m Msg) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.w.Write(b)
	return err
}

// Reader yields one message per line.
type Reader struct{ s *bufio.Scanner }

func NewReader(r io.Reader) *Reader {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64*1024), 16*1024*1024)
	return &Reader{s: s}
}

func (r *Reader) Next() (Msg, error) {
	for r.s.Scan() {
		line := r.s.Bytes()
		if len(line) == 0 {
			continue
		}
		var m Msg
		if err := json.Unmarshal(line, &m); err != nil {
			return Msg{}, err
		}
		return m, nil
	}
	if err := r.s.Err(); err != nil {
		return Msg{}, err
	}
	return Msg{}, io.EOF
}

func MustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
