package rexattach

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

// History is how many lines of scrollback an attach paints by default:
// as many as the app's terminal keeps (gui/frontend/src/term/widget.ts).
const History = 10000

// maxReply is the most a format or blob_read reply carries (960 KiB):
// Rex refuses a whole reply over 1 MiB, so a longer history comes in parts.
const maxReply = 983040

// vtSource is the Rex side of reading a block's screen as VT: format, its
// first part with the result's id and total length (id 0: that was all of
// it), and read, the result's bytes from an offset on.
type vtSource struct {
	format func(ctx context.Context, maxBytes int) (content string, id, total int, err error)
	read   func(ctx context.Context, id, offset, maxBytes int) (string, error)
}

// blockVT reads a block of the Rex connection.
func blockVT(ct *control, sid, bid string) vtSource {
	return vtSource{
		format: func(ctx context.Context, maxBytes int) (string, int, int, error) {
			var f struct {
				Content string `json:"content"`
				ID      int    `json:"id"`
				Total   int    `json:"total"`
			}
			err := ct.blockCall(ctx, "com.superlogical.terminal.format", sid, bid, map[string]any{
				"format": "vt", "extra_charsets": true, "extra_cursor": true, "extra_hyperlink": true,
				"extra_keyboard": true, "extra_kitty_keyboard": true, "extra_modes": true, "extra_palette": true,
				"extra_protection": true, "extra_scrolling_region": true, "extra_style": true, "extra_tabstops": true,
				"max_bytes": maxBytes,
			}, &f)
			return f.Content, f.ID, f.Total, err
		},
		read: func(ctx context.Context, id, offset, maxBytes int) (string, error) {
			var r struct {
				Data string `json:"data"`
			}
			err := ct.blockCall(ctx, "com.superlogical.terminal.blob_read", sid, bid,
				map[string]any{"id": id, "offset": offset, "max_bytes": maxBytes}, &r)
			return r.Data, err
		},
	}
}

// screenVT is the block's screen as VT that paints it, with at most lines
// lines of it and its scrollback. A screen that fits in one reply comes
// whole, as Rex gave it. A longer one is read in parts: its start, which
// sets the palette, modes and tab stops, then back from the end until it
// holds lines lines; the lines before those are left out. Every line Rex
// writes ends in CRLF and starts its style afresh, so the cut leaves no
// style behind.
func screenVT(ctx context.Context, src vtSource, lines int) (string, error) {
	head, id, total, err := src.format(ctx, maxReply)
	if err != nil || id == 0 {
		return head, err
	}
	start := len(head) // where the parts after the first begin
	var tail []byte    // the result from `from` to its end
	from, step := total, 1<<20
	for from > start && bytes.Count(tail, crlf) <= lines {
		off := max(start, from-step)
		if off > start {
			if off, err = charStart(ctx, src, id, off); err != nil {
				return "", err
			}
		}
		part, err := readRange(ctx, src, id, off, from)
		if err != nil {
			return "", err
		}
		tail = append(part, tail...)
		from, step = off, step*2
	}
	settings := vtSettings(head)
	if from <= start { // back to the first part: the whole history
		tail = append([]byte(head[len(settings):]), tail...)
		if bytes.Count(tail, crlf) <= lines {
			return head + string(tail[len(head)-len(settings):]), nil
		}
	}
	// Drop the lines beyond lines, and the one a read began inside.
	cut := 0
	for range bytes.Count(tail, crlf) - lines {
		cut += bytes.Index(tail[cut:], crlf) + len(crlf)
	}
	// The start's settings; a style or link the first line opened ends.
	return settings + "\x1b[0m\x1b]8;;\x1b\\" + string(tail[cut:]), nil
}

var crlf = []byte("\r\n")

// charStart is off, or the next offset that starts a character: a read
// from inside one begins with U+FFFD, and the bytes it skipped would
// throw out where the next read starts. A character is at most 4 bytes.
func charStart(ctx context.Context, src vtSource, id, off int) (int, error) {
	for k := range 4 {
		d, err := src.read(ctx, id, off+k, 16)
		if err != nil {
			return 0, err
		}
		if !strings.HasPrefix(d, "\uFFFD") {
			return off + k, nil
		}
	}
	return off, nil // a real U+FFFD; the line it's in is dropped anyway
}

// readRange reads the result's bytes [from, to); both start characters.
func readRange(ctx context.Context, src vtSource, id, from, to int) ([]byte, error) {
	out := make([]byte, 0, to-from)
	for at := from; at < to; {
		d, err := src.read(ctx, id, at, min(maxReply, to-at))
		if err != nil {
			return nil, err
		}
		if d == "" {
			return nil, fmt.Errorf("reading the terminal's history: nothing at byte %d of %d", at, to)
		}
		b := []byte(d)[:min(len(d), to-at)]
		out = append(out, b...)
		at += len(b)
	}
	return out, nil
}

// vtSettings is the run of escape sequences VT output starts with, before
// its first line: the palette, modes, tab stops, the cursor sent home. A
// style or a link is the first line's own.
func vtSettings(s string) string {
	i := 0
	for i+1 < len(s) && s[i] == 0x1b {
		n := escLen(s[i:])
		if n == 0 || s[i+n-1] == 'm' && s[i+1] == '[' || strings.HasPrefix(s[i:], "\x1b]8;") {
			break
		}
		i += n
	}
	return s[:i]
}

// escLen is the length of the escape sequence s starts with, or 0 if it
// doesn't end in s.
func escLen(s string) int {
	switch s[1] {
	case '[': // CSI: parameters and intermediates, then a final byte
		for j := 2; j < len(s); j++ {
			if s[j] >= 0x40 && s[j] <= 0x7e {
				return j + 1
			}
		}
	case ']', 'P', '_', '^': // a string, to BEL or ST
		for j := 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
	default: // intermediates, then a final byte: ESC H, ESC ( B, ESC 7
		for j := 1; j < len(s); j++ {
			if s[j] >= 0x30 && s[j] <= 0x7e {
				return j + 1
			}
			if s[j] < 0x20 || s[j] > 0x2f {
				return 0
			}
		}
	}
	return 0
}
