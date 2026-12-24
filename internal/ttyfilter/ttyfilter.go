// Package ttyfilter takes out of a program's terminal output the kitty
// graphics commands that name an image by a file or a shared memory object
// (t=f, t=t, t=s) instead of sending its data (t=d, the default).
//
// A terminal opens such a name on the machine it runs on. For a sandboxed
// agent that is the wrong side: its program runs inside, its terminal (Rex,
// or the user's own under agentyard attach) outside, with the user's files.
// So the output passes this filter on the trusted side first.
//
// The filter follows a terminal's parser closely enough to find every
// command a terminal would (Ghostty's, which Rex has, is lenient: it skips
// bytes over 0x7f and takes 8-bit controls inside an escape sequence), and
// passes a graphics command on only when its control data is well formed and
// names no medium but d. All other bytes pass as they are, but for 8-bit
// controls where no program means them.
package ttyfilter

import "bytes"

type state uint8

const (
	ground  state = iota // text, and the inside of every string but a graphics command's control data
	esc                  // after ESC; held ESCs aren't written yet
	inter                // after ESC and an intermediate byte: up to the final byte
	params               // CSI, or a DCS's header: up to the final byte
	apc                  // after ESC _
	control              // a graphics command's control data
	drop                 // a refused command's payload
	dropEsc              // ESC in it: its terminator, or the next sequence
)

const (
	bESC, bCAN, bSUB, bDEL = 0x1b, 0x18, 0x1a, 0x7f

	// maxControl bounds the control data held back (every key kitty has,
	// each with a full 32-bit value, is under 500 bytes).
	maxControl = 1024
	// maxHeld bounds a run of ESCs held back (tmux's passthrough doubles
	// them at each level).
	maxHeld = 64
)

// Filter is one terminal stream's filter. The zero value drops refused
// commands without a word.
type Filter struct {
	// Answer puts a query that fails in a refused command's place, so the
	// terminal itself tells the program, in turn with its other answers,
	// that the command failed, as one that reads no files does. The
	// program then sends the data instead.
	Answer bool

	st   state
	held int     // ESCs not written yet (esc, apc, control, dropEsc)
	ctl  []byte  // control data so far
	more bool    // the refused command goes on in further chunks (m=1)
	last [3]byte // the last bytes written
}

// Append appends what of b passes to dst. It holds back only an escape
// sequence's start that ends b, until the next call.
func (f *Filter) Append(dst, b []byte) []byte {
	base := len(dst)
	for len(b) > 0 {
		if f.st == ground {
			i := bytes.IndexByte(b, bESC)
			if i < 0 {
				dst = f.text(dst, base, b)
				break
			}
			dst = f.text(dst, base, b[:i])
			b = b[i+1:]
			f.st, f.held = esc, 1
			continue
		}
		if f.st == drop {
			i := 0
			for i < len(b) && !ends(b[i]) {
				i++
			}
			if i == len(b) {
				break
			}
			if b[i] == bESC {
				f.st, f.held = dropEsc, 1
			} else {
				f.st = ground
			}
			b = b[i+1:]
			continue
		}
		c := b[0]
		b = b[1:]
		dst = f.step(dst, c)
	}
	// For a character split across calls.
	for _, c := range dst[max(base, len(dst)-len(f.last)):] {
		f.last[0], f.last[1], f.last[2] = f.last[1], f.last[2], c
	}
	return dst
}

// step takes one byte of an escape sequence.
func (f *Filter) step(dst []byte, c byte) []byte {
	switch f.st {
	case esc:
		switch {
		case c == bESC:
			if f.held++; f.held > maxHeld {
				f.held--
				dst = append(dst, bESC)
			}
		case c == bCAN || c == bSUB:
			dst = append(f.flush(dst), c)
			f.st = ground
		case c < 0x20: // acts at once, inside the sequence: the same before it
			dst = append(dst, c)
		case c == bDEL || c >= 0x80 && c < 0xa0: // ignored, or an 8-bit control
		case c >= 0xa0: // ignored: the sequence goes on
			dst = append(f.flush(dst), c)
		case c == '_':
			f.st = apc
		default:
			dst = append(f.flush(dst), c)
			switch {
			case c == '[' || c == 'P':
				f.st = params
			case c < 0x30:
				f.st = inter
			default:
				f.st = ground
			}
		}
	case inter, params:
		switch {
		case c == bESC:
			f.st, f.held = esc, 1
			return dst
		case c >= 0x80 && c < 0xa0: // an 8-bit control: it could start a command
			return dst
		case c == bCAN || c == bSUB,
			c >= 0x40 && c < bDEL,
			f.st == inter && c >= 0x30 && c < 0x40:
			f.st = ground
		}
		dst = append(dst, c)
	case apc:
		switch {
		case c >= 0x80: // skipped by the terminal
		case c == 'G':
			f.st, f.ctl = control, f.ctl[:0]
		default: // another protocol's
			dst = append(f.flush(dst), '_')
			if c == bESC {
				f.st, f.held = esc, 1
				return dst
			}
			dst = append(dst, c)
			f.st = ground
		}
	case control:
		if c == ';' || ends(c) {
			return f.command(dst, c)
		}
		if f.ctl = append(f.ctl, c); len(f.ctl) > maxControl {
			f.more = false
			dst = f.refuse(dst, nil)
			f.st = drop
		}
	case dropEsc:
		switch c {
		case bESC:
			f.held = min(f.held+1, maxHeld)
		case '\\':
			f.st, f.held = ground, 0
		default: // the command ended where another sequence begins
			f.st = esc
			return f.step(dst, c)
		}
	}
	return dst
}

// ends says c ends a terminal's string.
func ends(c byte) bool { return c == bESC || c == bCAN || c == bSUB || c == 0x9c }

// flush writes the held ESCs.
func (f *Filter) flush(dst []byte) []byte {
	for ; f.held > 0; f.held-- {
		dst = append(dst, bESC)
	}
	return dst
}

// command decides on a graphics command once its control data ended at end.
func (f *Filter) command(dst []byte, end byte) []byte {
	keys, ok := parse(f.ctl)
	switch {
	case f.more && ok && keys.chunk: // the rest of a refused command
		f.more = keys.more
	case ok && !keys.named:
		f.more = false
		dst = append(append(f.flush(dst), '_', 'G'), f.ctl...)
		if end == bESC {
			f.st, f.held = esc, 1
			return dst
		}
		f.st = ground
		return append(dst, end)
	default:
		f.more = ok && keys.more
		dst = f.refuse(dst, &keys)
	}
	switch end {
	case ';':
		f.st = drop
	case bESC:
		f.st, f.held = dropEsc, 1
	default:
		f.st = ground
	}
	return dst
}

// refuse writes what takes a refused command's place: with Answer, one
// with the same ids and no data, which fails (a query; for an image number,
// which a query's answer leaves out, a transmission); else a lone string
// terminator. Either way the terminal is where the filter is: out of
// whatever sequence the command's ESC cut short.
func (f *Filter) refuse(dst []byte, k *keys) []byte {
	n := max(f.held, 1) // doubled, as the command's were, inside a passthrough
	if !f.Answer || k == nil || len(k.id)+len(k.number) == 0 {
		return append(f.flush(dst), '\\')
	}
	f.held = 0
	escs := func() {
		for range n {
			dst = append(dst, bESC)
		}
	}
	escs()
	if len(k.number) > 0 {
		dst = append(dst, "_Ga=t"...)
	} else {
		dst = append(dst, "_Ga=q"...)
	}
	dst = append(dst, ",t=d,f=24,s=1,v=1"...)
	for _, kv := range [][]byte{k.id, k.number, k.placement, k.quiet} {
		if len(kv) > 0 {
			dst = append(append(dst, ','), kv...)
		}
	}
	dst = append(dst, ';')
	escs()
	return append(dst, '\\')
}

// keys is what the filter needs of a command's control data.
type keys struct {
	named bool // it names a file or shared memory (or an unknown medium)
	more  bool // m=1
	chunk bool // it can be a further chunk: m, and no key that starts a command

	id, number, placement, quiet []byte // "i=1", as written
}

// parse reads control data: key=value pairs, a letter each and a letter or
// a number. ok is false for anything else, which no program sends and
// terminals read in different ways.
func parse(b []byte) (k keys, ok bool) {
	k.chunk = true
	hasMore := false
	for len(b) > 0 {
		var kv []byte
		kv, b, _ = bytes.Cut(b, []byte{','})
		if len(kv) < 3 || !letter(kv[0]) || kv[1] != '=' || !value(kv[2:]) {
			return k, false
		}
		v := kv[2:]
		num := !letter(v[0]) && v[0] != '-' && len(v) <= 10
		switch kv[0] {
		case 't':
			k.chunk = false
			if len(v) != 1 || v[0] != 'd' { // every one: which of two counts is the terminal's choice
				k.named = true
			}
		case 'm':
			hasMore, k.more = true, len(v) == 1 && v[0] == '1'
		case 'q':
			if num {
				k.quiet = kv
			}
		case 'i':
			if num {
				k.id = kv
			}
		case 'I':
			if num {
				k.number = kv
			}
		case 'p':
			k.chunk = false
			if num {
				k.placement = kv
			}
		case 'a': // a frame's chunks repeat a=f
			k.chunk = k.chunk && v[0] == 'f'
		default:
			k.chunk = false
		}
	}
	k.chunk = k.chunk && hasMore
	return k, true
}

func letter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func value(v []byte) bool {
	if len(v) == 1 && letter(v[0]) {
		return true
	}
	if v[0] == '-' {
		v = v[1:]
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(v) > 0
}

// text copies text, with U+FFFD for an 8-bit APC (0x9f, or U+009F) that
// isn't part of a character: what a UTF-8 terminal shows for it, while one
// that takes 8-bit controls would start a command there.
func (f *Filter) text(dst []byte, base int, b []byte) []byte {
	for {
		i := bytes.IndexByte(b, 0x9f)
		if i < 0 {
			return append(dst, b...)
		}
		dst = append(dst, b[:i]...)
		b = b[i+1:]
		var p [3]byte // the bytes before it, last first
		for n := range p {
			if j := len(dst) - 1 - n; j >= base {
				p[n] = dst[j]
			} else if j = len(f.last) + j - base; j >= 0 {
				p[n] = f.last[j]
			}
		}
		if continues(p) {
			dst = append(dst, 0x9f)
		} else {
			dst = append(dst, "\uFFFD"...)
		}
	}
}

// continues says 0x9f goes on a UTF-8 character after p (last first).
func continues(p [3]byte) bool {
	second := func(lead, c byte) bool { // c can follow lead
		switch {
		case lead == 0xe0:
			return c >= 0xa0 && c < 0xc0
		case lead == 0xed:
			return c >= 0x80 && c < 0xa0
		case lead == 0xf0:
			return c >= 0x90 && c < 0xc0
		case lead == 0xf4:
			return c >= 0x80 && c < 0x90
		}
		return c >= 0x80 && c < 0xc0
	}
	three := func(c byte) bool { return c >= 0xe0 && c < 0xf0 }
	four := func(c byte) bool { return c >= 0xf0 && c <= 0xf4 }
	switch {
	case p[0] >= 0xc3 && p[0] < 0xe0:
		return true
	case three(p[0]), four(p[0]):
		return second(p[0], 0x9f)
	case three(p[1]), four(p[1]):
		return second(p[1], p[0])
	case four(p[2]):
		return second(p[2], p[1]) && p[0] >= 0x80 && p[0] < 0xc0
	}
	return false
}
