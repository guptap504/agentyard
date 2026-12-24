package rexattach

import (
	"bytes"
	"testing"
)

// Rex's messages come out of what a program prints whichever way the bytes
// are cut into chunks, and every other byte stays, in its place.
func FuzzFilter(f *testing.F) {
	const nonce = 7
	f.Add([]byte("a\x1b_rex1;7;{}\x1b\\b\x1b_rex1;8;{}\x1b\\"), uint8(3))
	f.Add([]byte("\x1b\x1b_\x1b_rex1;7;\x1b_rex1;7;x\x1b\x1b\\\x1b_rex1;7"), uint8(1))
	f.Fuzz(func(t *testing.T, in []byte, n uint8) {
		if len(in) > maxMsg {
			return // a message that long is given up on, by chunk
		}
		run := func(size int) (out []byte, all []byte, pend []byte) {
			m := newMsgFilter(nonce)
			for b := in; len(b) > 0; {
				k := min(size, len(b))
				o, msgs := m.feed(b[:k:k])
				at := 0
				for _, x := range msgs {
					if x.at < at || x.at > len(o) {
						t.Fatalf("a message at %d of %d", x.at, len(o))
					}
					all = append(append(append(append(all, o[at:x.at]...), m.marker...), x.json...), stringTerminator...)
					at = x.at
				}
				all, out = append(all, o[at:]...), append(out, o...)
				b = b[k:]
			}
			return out, append(all, m.pend...), m.pend
		}
		one, all, _ := run(max(len(in), 1))
		if !bytes.Equal(all, in) {
			t.Errorf("%q came out as %q", in, all)
		}
		many, all, _ := run(int(n) + 1)
		if !bytes.Equal(all, in) || !bytes.Equal(one, many) {
			t.Errorf("in chunks of %d: %q, whole: %q", n+1, many, one)
		}
	})
}

func FuzzKeys(f *testing.F) {
	f.Add([]byte("\x1b[92;5u"))
	f.Add([]byte("\x1b[1;5:3A\x1b[27;5;92~\x1c"))
	key, err := ParseDetachKey("ctrl-\\")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if _, n, _ := DecodeKey(b); n < 0 || n > len(b) {
			t.Errorf("a key of %d bytes of %d", n, len(b))
		}
		if i, n := key.match(b); i >= 0 && (n < 0 || i+n > len(b)) {
			t.Errorf("the detach key at %d, %d long, of %d", i, n, len(b))
		}
		snap, _, rest, ok := splitSnapshot(b, 7)
		if ok && len(snap)+len(rest) > len(b) {
			t.Error("more came out than went in")
		}
	})
}
