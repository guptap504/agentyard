// Copied from internal/wire (spike: never imported, never imported from).
package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// DefaultMaxLine bounds one message. P3 saw a 700 KB hook input cross in one
// line; PLAN §3 pastes go up to 100 KB. 16 MiB leaves room for large tool
// results without letting a guest exhaust host memory.
const DefaultMaxLine = 16 << 20

// ErrLineTooLong reports a line longer than the reader's limit. The reader
// has already skipped the rest of that line, so reading may continue.
var ErrLineTooLong = errors.New("wire: line too long")

// LineError is a problem with one line. The reader has consumed the whole
// line, so the caller can answer it (for a request, with NewError(ID, …))
// and keep reading. Err is ErrLineTooLong or a *Error with CodeParseError or
// CodeInvalidRequest.
type LineError struct {
	Line int             // 1-based index of the line on this connection
	ID   json.RawMessage // the request id, if it could be read
	Err  error
}

func (e *LineError) Error() string { return fmt.Sprintf("wire: line %d: %v", e.Line, e.Err) }
func (e *LineError) Unwrap() error { return e.Err }

// Reader reads one message per line. It is not safe for concurrent use.
type Reader struct {
	br   *bufio.Reader
	max  int
	line int
}

// NewReader returns a Reader with DefaultMaxLine.
func NewReader(r io.Reader) *Reader { return NewReaderSize(r, DefaultMaxLine) }

// NewReaderSize returns a Reader that rejects lines longer than max bytes
// (not counting the newline).
func NewReaderSize(r io.Reader, max int) *Reader {
	return &Reader{br: bufio.NewReaderSize(r, 64<<10), max: max}
}

// Next returns the next message. Blank lines are skipped and a trailing \r is
// ignored.
//
// Errors:
//   - *LineError: that line was bad (too long, invalid JSON, not JSON-RPC
//     2.0). It has been consumed; call Next again for the next line.
//   - io.EOF: the stream ended cleanly at a line boundary.
//   - io.ErrUnexpectedEOF: the stream ended inside a line. Writers always end
//     a message with '\n', so a partial line means the peer died mid-write;
//     it is dropped, never parsed.
//   - anything else: a read error from the connection.
func (r *Reader) Next() (*Message, error) {
	for {
		line, err := r.readLine()
		if err != nil {
			return nil, err
		}
		line = bytes.TrimRight(line, "\r")
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		return r.parse(line)
	}
}

// readLine returns the next line without its '\n', or a *LineError for an
// oversized line after skipping to its end.
func (r *Reader) readLine() ([]byte, error) {
	var buf []byte
	tooLong := false
	for {
		chunk, err := r.br.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > r.max+1 { // +1 for the newline itself
				tooLong, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case err == nil:
			r.line++
			if tooLong {
				return nil, &LineError{Line: r.line, Err: ErrLineTooLong}
			}
			return buf[:len(buf)-1], nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(buf) == 0 && !tooLong && len(chunk) == 0 {
				return nil, io.EOF
			}
			return nil, io.ErrUnexpectedEOF
		default:
			return nil, err
		}
	}
}

func (r *Reader) parse(line []byte) (*Message, error) {
	var m Message
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, &LineError{Line: r.line, Err: &Error{Code: CodeParseError, Message: "parse error: " + err.Error()}}
	}
	bad := func(why string) error {
		return &LineError{Line: r.line, ID: m.ID, Err: &Error{Code: CodeInvalidRequest, Message: why}}
	}
	switch {
	case m.JSONRPC != "2.0":
		return nil, bad(fmt.Sprintf("jsonrpc must be \"2.0\", got %q", m.JSONRPC))
	case m.Method != "" && (m.Result != nil || m.Error != nil):
		return nil, bad("a message can't have both method and result/error")
	case m.Method == "" && m.Result == nil && m.Error == nil:
		return nil, bad("message has no method, result or error")
	}
	return &m, nil
}

// Writer writes one message per line. It is safe for concurrent use: each
// message is marshalled first and then written with a single Write, so lines
// never interleave.
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

// NewWriter returns a Writer on w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Send writes m as one line, setting jsonrpc to "2.0".
func (w *Writer) Send(m *Message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("wire: marshal: %w", err)
	}
	b = append(b, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.w.Write(b)
	return err
}
