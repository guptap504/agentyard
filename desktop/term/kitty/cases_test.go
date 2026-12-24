package kitty

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type kase struct {
	group, name string
	limit       int64 // Options.ImageLimit
	fn          func(h *H)
}

var cases []kase

func add(group, name string, fn func(h *H)) {
	cases = append(cases, kase{group: group, name: name, fn: fn})
}

const ms = time.Millisecond

func at(col, row int) string { return fmt.Sprintf("\x1b[%d;%dH", row+1, col+1) }
func wh(w, h int) string     { return fmt.Sprintf("s=%d,v=%d", w, h) }

// gfx is a graphics command, in chunks when its payload is long.
func gfx(keys string, payload []byte) string {
	s := base64.StdEncoding.EncodeToString(payload)
	if len(s) <= 4096 {
		if s == "" {
			return "\x1b_G" + keys + "\x1b\\"
		}
		return "\x1b_G" + keys + ";" + s + "\x1b\\"
	}
	var b strings.Builder
	extra := ""
	if strings.Contains(keys, "a=f") {
		extra = "a=f," // the spec asks for it on every chunk of a frame
	}
	for i := 0; i < len(s); i += 4096 {
		part, more := s[i:min(i+4096, len(s))], 0
		if i+4096 < len(s) {
			more = 1
		}
		if i == 0 {
			fmt.Fprintf(&b, "\x1b_G%s,m=%d;%s\x1b\\", keys, more, part)
		} else {
			fmt.Fprintf(&b, "\x1b_G%sm=%d;%s\x1b\\", extra, more, part)
		}
	}
	return b.String()
}

func solid3(w, h int, c RGB) []byte { return bytes.Repeat(c[:], w*h) }
func solid4(w, h int, c RGB, a uint8) []byte {
	return bytes.Repeat([]byte{c[0], c[1], c[2], a}, w*h)
}

// quad is red, green over blue, yellow.
func quad(w, h int) []byte {
	var b []byte
	for y := range h {
		for x := range w {
			c := [][]RGB{{red, green}, {blue, yellow}}[2*y/h][2*x/w]
			b = append(b, c[:]...)
		}
	}
	return b
}

func deflate(p []byte) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write(p)
	w.Close()
	return b.Bytes()
}

func pngOf(w, h int, c RGB, a uint8) []byte {
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(im.Pix); i += 4 {
		copy(im.Pix[i:], []byte{c[0], c[1], c[2], a})
	}
	var b bytes.Buffer
	png.Encode(&b, im)
	return b.Bytes()
}

// over is c at alpha a over d.
func over(c RGB, a uint8, d RGB) RGB {
	var o RGB
	for i := range o {
		o[i] = uint8((int(c[i])*int(a) + int(d[i])*(255-int(a)) + 127) / 255)
	}
	return o
}

// put transmits and shows a w×ht cell image of one color at a cell, C=1 and
// silent.
func (h *H) put(id, col, row, w, ht int, c RGB, keys string) string {
	return at(col, row) + gfx(fmt.Sprintf("a=T,f=24,q=2,C=1,i=%d,%s%s", id, wh(w*h.cw, ht*h.ch), keys), solid3(w*h.cw, ht*h.ch, c))
}

// send transmits only.
func (h *H) load(id, w, ht int, c RGB) string {
	return gfx(fmt.Sprintf("a=t,f=24,q=2,i=%d,%s", id, wh(w*h.cw, ht*h.ch)), solid3(w*h.cw, ht*h.ch, c))
}

func (h *H) mustBox(c RGB, col, row, w, ht int, why string) {
	h.t.Helper()
	h.WantBox(c, col*h.cw, row*h.ch, w*h.cw, ht*h.ch, 0, why)
}
func (h *H) none(c RGB, why string) {
	h.t.Helper()
	if x, y, w, ht, n := h.Box(c); n != 0 {
		h.Errorf("%s: %v still shows, %d×%d at %d,%d", why, c, w, ht, x, y)
	}
}

const ph = "\U0010EEEE"

var marks = []string{"\u0305", "\u030d", "\u030e", "\u0310"}

// holders is a c×r block of placeholder cells with every mark.
func holders(col, row, c, r int, sgr string) string {
	var b strings.Builder
	for y := range r {
		b.WriteString(at(col, row+y) + sgr)
		for x := range c {
			b.WriteString(ph + marks[y] + marks[x])
		}
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

func init() {
	// Formats, compression, chunks.
	show := func(name, keys string, data func(h *H) []byte, want RGB) {
		add("formats", name, func(h *H) {
			h.Send(at(2, 1) + gfx("a=T,i=1,"+strings.ReplaceAll(keys, "WH", wh(2*h.cw, 2*h.ch)), data(h)))
			h.WantReply("i=1;OK")
			switch name { // the background is known only now
			case "f=32 blends its alpha":
				want = over(red, 128, bg)
			case "f=100 with alpha":
				want = over(cyan, 128, bg)
			}
			h.mustBox(want, 2, 1, 2, 2, name)
		})
	}
	show("f=24", "f=24,WH", func(h *H) []byte { return solid3(2*h.cw, 2*h.ch, red) }, red)
	show("f=32", "f=32,WH", func(h *H) []byte { return solid4(2*h.cw, 2*h.ch, green, 255) }, green)
	show("f omitted is 32", "WH", func(h *H) []byte { return solid4(2*h.cw, 2*h.ch, blue, 255) }, blue)
	show("f=32 blends its alpha", "f=32,WH", func(h *H) []byte { return solid4(2*h.cw, 2*h.ch, red, 128) }, RGB{})
	show("f=100", "f=100", func(h *H) []byte { return pngOf(2*h.cw, 2*h.ch, magenta, 255) }, magenta)
	show("f=100 with alpha", "f=100", func(h *H) []byte { return pngOf(2*h.cw, 2*h.ch, cyan, 128) }, RGB{})
	show("f=8 indexed (0.50)", "f=8,WH", func(h *H) []byte { return bytes.Repeat([]byte{1}, 4*h.cw*h.ch) }, RGB{0xcd, 0x31, 0x31})
	show("f=16 indexed with alpha (0.50)", "f=16,WH", func(h *H) []byte { return bytes.Repeat([]byte{1, 255}, 4*h.cw*h.ch) }, RGB{0xcd, 0x31, 0x31})
	show("o=z f=24", "f=24,o=z,WH", func(h *H) []byte { return deflate(solid3(2*h.cw, 2*h.ch, red)) }, red)
	show("o=z f=32", "f=32,o=z,WH", func(h *H) []byte { return deflate(solid4(2*h.cw, 2*h.ch, green, 255)) }, green)
	add("formats", "o=z f=100 with S", func(h *H) {
		p := pngOf(2*h.cw, 2*h.ch, blue, 255)
		h.Send(at(2, 1) + gfx(fmt.Sprintf("a=T,i=1,f=100,o=z,S=%d", len(p)), deflate(p)))
		h.WantReply("i=1;OK")
		h.mustBox(blue, 2, 1, 2, 2, "zlib PNG")
	})
	bad := func(name, keys string, p []byte) {
		add("errors", name, func(h *H) {
			h.Send(at(2, 1) + gfx("a=T,i=1,"+keys, p))
			if r := h.Reply(); !strings.HasPrefix(r, "i=1;E") {
				h.Errorf("reply %q, want an error", r)
			}
			h.none(red, "a refused image")
		})
	}
	bad("too little data", "f=24,s=10,v=10", solid3(5, 5, red))
	bad("unknown format", "f=99,s=5,v=5", solid3(5, 5, red))
	bad("no size", "f=24", solid3(5, 5, red))
	bad("not a PNG", "f=100", []byte("not a png"))
	bad("corrupt zlib", "f=24,o=z,s=5,v=5", []byte("nonsense"))
	bad("a side over 10000", "f=24,s=10001,v=1", solid3(10001, 1, red))

	add("chunks", "three chunks, shown whole, at the last's cursor", func(h *H) {
		s := base64.StdEncoding.EncodeToString(solid3(2*h.cw, 2*h.ch, red))
		n := len(s) / 3 / 4 * 4
		h.Send(at(2, 1) + "\x1b_Ga=T,f=24,i=1," + wh(2*h.cw, 2*h.ch) + ",m=1;" + s[:n] + "\x1b\\")
		h.Send("\x1b_Gm=1;" + s[n:2*n] + "\x1b\\")
		h.none(red, "before the last chunk")
		h.WantReply("")
		h.Send(at(6, 4) + "\x1b_Gm=0;" + s[2*n:] + "\x1b\\")
		h.WantReply("i=1;OK")
		h.mustBox(red, 6, 4, 2, 2, "after the last chunk")
	})
	add("chunks", "an empty last chunk", func(h *H) {
		s := base64.StdEncoding.EncodeToString(solid3(h.cw, h.ch, red))
		h.Send(at(2, 1) + "\x1b_Ga=T,f=24,i=1," + wh(h.cw, h.ch) + ",m=1;" + s + "\x1b\\\x1b_Gm=0;\x1b\\")
		h.WantReply("i=1;OK")
		h.mustBox(red, 2, 1, 1, 1, "image")
	})
	add("chunks", "a delete aborts an upload", func(h *H) {
		s := base64.StdEncoding.EncodeToString(solid3(h.cw, h.ch, red))
		h.Send("\x1b_Ga=t,f=24,i=1,q=2," + wh(h.cw, h.ch) + ",m=1;" + s[:40] + "\x1b\\\x1b_Ga=d,d=i,i=99\x1b\\")
		h.Send(h.put(2, 3, 3, 1, 1, green, ""))
		h.mustBox(green, 3, 3, 1, 1, "the next image")
		h.Send("\x1b_Ga=p,i=1\x1b\\")
		h.WantCode("i=1", "ENOENT")
	})
	add("chunks", "300 KB in 4096-byte chunks", func(h *H) {
		w, ht := 20*h.cw, 10*h.ch
		h.Send(at(1, 1) + gfx("a=T,f=32,i=1,"+wh(w, ht), solid4(w, ht, blue, 255)))
		h.WantReply("i=1;OK")
		h.mustBox(blue, 1, 1, 20, 10, "image")
	})

	// Queries, answers, ids.
	add("replies", "a=q answers OK and stores nothing", func(h *H) {
		h.Send("\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\")
		h.WantReply("i=31;OK")
		h.Send("\x1b_Ga=p,i=31\x1b\\")
		h.WantCode("i=31", "ENOENT")
	})
	add("replies", "a=q leaves the image of its id", func(h *H) {
		h.Send(h.put(31, 2, 1, 1, 1, red, ""))
		h.Send("\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\")
		h.mustBox(red, 2, 1, 1, 1, "image 31")
	})
	add("replies", "a=q comes before DA1's answer", func(h *H) {
		h.Send("\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\\x1b[c")
		s := h.Raw()
		g, d := strings.Index(s, "\x1b_G"), strings.Index(s, "\x1b[?")
		if g < 0 || d < 0 || g > d || strings.Count(s, "\x1b_G") != 1 {
			h.Errorf("answers %q", s)
		}
	})
	add("replies", "a=q of a bad image is an error", func(h *H) {
		h.Send("\x1b_Gi=31,s=9,v=9,a=q,t=d,f=24;AAAA\x1b\\")
		if r := h.Reply(); !strings.HasPrefix(r, "i=31;E") {
			h.Errorf("reply %q, want an error", r)
		}
	})
	feature := func(name, q string, want ...string) {
		add("feature query (0.50)", name, func(h *H) {
			h.Send("\x1b_Ga=q,i=31," + q + "\x1b\\")
			k, m, _ := strings.Cut(h.Reply(), ";")
			got := map[string]bool{}
			for _, s := range strings.Split(k, ",") {
				got[s] = true
			}
			for _, w := range want {
				if !got[w] {
					h.Errorf("reply %q;%q lacks %s", k, m, w)
				}
			}
		})
	}
	feature("e=T U=1 C=1", "e=T,U=1,C=1", "i=31", "e=T", "U=1", "C=1")
	feature("e=f r=1 X=1", "e=f,r=1,X=1", "i=31", "e=f", "r=1", "X=1")
	add("replies", "no id, no answer", func(h *H) {
		h.Send(at(2, 1) + gfx("a=T,f=24,"+wh(h.cw, h.ch), solid3(h.cw, h.ch, red)))
		h.WantReply("")
		h.mustBox(red, 2, 1, 1, 1, "an image without an id")
	})
	add("replies", "placement id in the answer", func(h *H) {
		h.Send(h.load(1, 1, 1, red) + "\x1b_Ga=p,i=1,p=7\x1b\\")
		h.WantReply("i=1,p=7;OK")
	})
	add("replies", "a=p of no image is ENOENT", func(h *H) {
		h.Send("\x1b_Ga=p,i=77\x1b\\")
		h.WantCode("i=77", "ENOENT")
	})
	add("replies", "q=1 hides OK, not errors", func(h *H) {
		h.Send(gfx("a=t,f=24,q=1,i=1,"+wh(1, 1), solid3(1, 1, red)))
		h.WantReply("")
		h.Send("\x1b_Ga=p,q=1,i=77\x1b\\")
		h.WantCode("i=77", "ENOENT")
	})
	add("replies", "q=2 hides errors", func(h *H) {
		h.Send("\x1b_Ga=p,q=2,i=77\x1b\\")
		h.WantReply("")
	})
	add("replies", "i with I is EINVAL", func(h *H) {
		h.Send(gfx("a=t,f=24,i=1,I=2,"+wh(1, 1), solid3(1, 1, red)))
		if r := h.Reply(); !strings.Contains(r, ";EINVAL") {
			h.Errorf("reply %q, want EINVAL", r)
		}
	})
	add("numbers", "I= gives an id; the newest of a number is used", func(h *H) {
		w := wh(h.cw, h.ch)
		h.Send(gfx("a=t,f=24,I=13,"+w, solid3(h.cw, h.ch, red)))
		var id1, id2, n int
		r := h.Reply()
		if c, _ := fmt.Sscanf(r, "i=%d,I=%d;OK", &id1, &n); c != 2 || n != 13 || id1 == 0 {
			h.Errorf("reply %q", r)
		}
		h.Send(gfx("a=t,f=24,I=13,"+w, solid3(h.cw, h.ch, green)))
		r = h.Reply()
		if c, _ := fmt.Sscanf(r, "i=%d,I=%d;OK", &id2, &n); c != 2 || id2 == id1 || id2 == 0 {
			h.Errorf("second reply %q", r)
		}
		h.Send(at(2, 1) + "\x1b_Ga=p,I=13,C=1\x1b\\")
		h.mustBox(green, 2, 1, 1, 1, "a=p,I=13")
		h.Send(at(4, 1) + fmt.Sprintf("\x1b_Ga=p,i=%d,C=1,q=2\x1b\\", id1))
		h.mustBox(red, 4, 1, 1, 1, "a=p,i= of the first")
	})
	add("placements", "a=t shows nothing; a=p shows, many times", func(h *H) {
		h.Send(h.load(1, 1, 1, red))
		h.none(red, "a=t")
		h.Send(at(2, 1) + "\x1b_Ga=p,i=1,C=1\x1b\\" + at(5, 3) + "\x1b_Ga=p,i=1,C=1\x1b\\")
		h.WantReply("i=1;OK|i=1;OK")
		h.Want(2, 1, red, "first")
		h.Want(5, 3, red, "second")
	})
	add("placements", "the same i and p moves and resizes", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, ",p=5") + at(6, 4) + "\x1b_Ga=p,i=1,p=5,c=2,r=2,C=1,q=2\x1b\\")
		h.mustBox(red, 6, 4, 2, 2, "moved")
	})
	add("placements", "sending an id again drops its placements", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, ""))
		h.Send(h.load(1, 1, 1, green))
		h.none(red, "old")
		h.none(green, "new, not placed")
		h.Send(at(3, 3) + "\x1b_Ga=p,i=1,q=2\x1b\\")
		h.mustBox(green, 3, 3, 1, 1, "new, placed")
	})
	add("placements", "ids of 32 bits", func(h *H) {
		h.Send(at(2, 1) + gfx("a=T,f=24,C=1,i=4294967295,p=4294967295,"+wh(h.cw, h.ch), solid3(h.cw, h.ch, red)))
		h.WantReply("i=4294967295,p=4294967295;OK")
		h.mustBox(red, 2, 1, 1, 1, "image")
	})

	// Layout.
	add("layout", "source rectangle x y w h", func(h *H) {
		w, ht := 4*h.cw, 2*h.ch
		h.Send(at(2, 1) + gfx(fmt.Sprintf("a=T,f=24,q=2,C=1,i=1,%s,x=%d,y=%d,w=%d,h=%d", wh(w, ht), 2*h.cw, 0, 2*h.cw, h.ch), quad(w, ht)))
		h.mustBox(green, 2, 1, 2, 1, "the green quarter")
		h.none(red, "outside the rectangle")
		h.none(yellow, "outside the rectangle")
	})
	add("layout", "source rectangle past the image is cut", func(h *H) {
		w, ht := 4*h.cw, 2*h.ch
		h.Send(at(2, 1) + gfx(fmt.Sprintf("a=T,f=24,q=2,C=1,i=1,%s,x=%d,y=%d,w=9999,h=9999", wh(w, ht), 2*h.cw, h.ch), quad(w, ht)))
		h.mustBox(yellow, 2, 1, 2, 1, "the yellow quarter")
	})
	add("layout", "X and Y offsets", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 1, red, ",X=3,Y=4"))
		h.WantBox(red, 2*h.cw+3, h.ch+4, 2*h.cw, h.ch, 0, "offset")
	})
	add("layout", "c and r scale", func(h *H) {
		h.Send(at(2, 1) + gfx("a=T,f=24,q=2,C=1,i=1,c=4,r=4,"+wh(2*h.cw, 2*h.ch), quad(2*h.cw, 2*h.ch)))
		for _, c := range []struct {
			x, y int
			c    RGB
		}{{2, 1, red}, {3, 2, red}, {4, 1, green}, {5, 2, green}, {2, 3, blue}, {5, 4, yellow}, {6, 1, bg}, {2, 5, bg}} {
			h.Want(c.x, c.y, c.c, "4×4 cells")
		}
	})
	add("layout", "c alone keeps the shape", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 1, red, ",c=6"))
		h.WantBox(red, 2*h.cw, h.ch, 6*h.cw, 3*h.ch, 1, "c=6 of 2×1")
	})
	add("layout", "r alone keeps the shape", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 1, red, ",r=3"))
		h.WantBox(red, 2*h.cw, h.ch, 6*h.cw, 3*h.ch, 1, "r=3 of 2×1")
	})
	add("layout", "c with r letterboxes, not stretches", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, ",c=6,r=1"))
		if _, _, w, ht, _ := h.Box(red); w != h.cw || ht != h.ch {
			h.Errorf("a 1×1 cell image in c=6,r=1 is %d×%d px, want its shape kept: %d×%d", w, ht, h.cw, h.ch)
		}
	})
	add("layout", "cut at the right edge", func(h *H) {
		cols := h.wire.cols
		h.Send(h.put(1, cols-2, 1, 5, 1, red, ""))
		h.mustBox(red, cols-2, 1, 2, 1, "at the edge")
	})
	add("layout", "two pixels to a DIP", func(h *H) {
		h.tt.SetScale(2)
		h.tt.Frame()
		h.tt.Frame()
		// The screen has the new cells at once; the program's side is told
		// from a goroutine (the plugin's tellConn), as a kernel tells a
		// real one with SIGWINCH. One that draws for the cells it knew gets
		// what it asked for: pictures of half the size.
		cw, ch := h.cw, h.ch
		h.wait("the program to be told the cells' new size", func() bool {
			if h.settled != nil {
				h.settled()
			}
			h.wire.mu.Lock()
			defer h.wire.mu.Unlock()
			h.cw, h.ch = h.wire.cw, h.wire.ch
			return h.cw != cw && h.ch != ch
		})
		if h.rex != nil {
			h.settle()
		}
		h.calibrate()
		h.Send(h.put(1, 2, 1, 3, 2, red, ""))
		h.mustBox(red, 2, 1, 3, 2, "3×2 cells")
	})

	// The cursor.
	add("cursor", "moves past the image", func(h *H) {
		h.Send(at(2, 1) + gfx("a=T,f=24,q=2,i=1,"+wh(3*h.cw, 2*h.ch), solid3(3*h.cw, 2*h.ch, red)) + "\x1b[48;2;0;255;255m \x1b[0m")
		x, y, _, _, n := h.Box(cyan)
		// The spec says down by the rows, kitty itself goes to the last row.
		if n == 0 || x != 5*h.cw || y != 2*h.ch && y != 3*h.ch {
			h.Errorf("the next text is at %d,%d px, want column 5, row 2 (kitty) or 3", x, y)
		}
	})
	add("cursor", "C=1 leaves it", func(h *H) {
		h.Send(at(2, 1) + gfx("a=T,f=24,q=2,C=1,i=1,z=-1,"+wh(3*h.cw, 2*h.ch), solid3(3*h.cw, 2*h.ch, red)) + at(0, 9) + "\x1b[6n")
		h.Raw()
		h.Send(at(4, 4) + "\x1b_Ga=p,i=1,C=1,q=2\x1b\\\x1b[6n")
		if r := h.Raw(); !strings.Contains(r, "\x1b[5;5R") {
			h.Errorf("cursor %q, want 5;5", r)
		}
	})
	add("cursor", "an image at the bottom scrolls the screen", func(h *H) {
		rows := h.wire.rows
		h.Send(at(2, rows-1) + gfx("a=T,f=24,q=2,i=1,"+wh(h.cw, 3*h.ch), solid3(h.cw, 3*h.ch, red)))
		h.mustBox(red, 2, rows-3, 1, 3, "3 rows")
	})

	// Layers.
	block := "\x1b[38;2;255;255;255m\u2588\x1b[0m"
	add("layers", "z=0 is over text", func(h *H) {
		h.Send(at(2, 1) + block + h.put(1, 2, 1, 2, 1, red, ""))
		h.Want(2, 1, red, "over the text")
	})
	add("layers", "z=-1 is under text, over backgrounds", func(h *H) {
		h.Send(at(2, 1) + block + "\x1b[48;2;255;0;255m \x1b[0m" + h.put(1, 2, 1, 3, 1, red, ",z=-1"))
		h.Want(2, 1, white, "the text")
		h.Want(3, 1, red, "a cell with a background")
		h.Want(4, 1, red, "a plain cell")
	})
	add("layers", "z below -1073741824 is under backgrounds", func(h *H) {
		h.Send(at(2, 1) + block + "\x1b[48;2;255;0;255m \x1b[0m" + h.put(1, 2, 1, 3, 1, red, ",z=-1073741825"))
		h.Want(2, 1, white, "the text")
		h.Want(3, 1, magenta, "a cell with a background")
		h.Want(4, 1, red, "a plain cell")
		h.Send(h.put(2, 2, 4, 3, 1, red, ",z=-1073741824") + at(3, 4) + "\x1b[48;2;255;0;255m \x1b[0m")
		h.Want(3, 4, red, "z=-1073741824 itself is over backgrounds")
	})
	add("layers", "z orders images", func(h *H) {
		h.Send(h.put(1, 2, 1, 3, 1, red, ",z=5") + h.put(2, 2, 1, 2, 1, green, ",z=9") + h.put(3, 2, 1, 4, 1, blue, ",z=3"))
		h.Want(2, 1, green, "z=9")
		h.Want(4, 1, red, "z=5")
		h.Want(5, 1, blue, "z=3")
	})
	add("layers", "the same z: the lower id is lower", func(h *H) {
		cs := []RGB{red, green, blue, yellow, magenta, cyan, white}
		var s string
		for _, i := range []int{6, 2, 0, 4, 5, 1, 3} { // stair: id i+1 is i+1 cells wide from the right
			s += h.put(i+1, 2, 1, 7-i, 1, cs[i], "")
		}
		h.Send(s)
		for i := range 7 {
			h.Want(2+6-i, 1, cs[i], fmt.Sprintf("the top of ids 1 to %d", i+1))
		}
	})
	add("layers", "translucent images blend", func(h *H) {
		w, ht := h.cw, h.ch
		h.Send(h.put(1, 2, 1, 1, 1, red, ",z=1") + at(2, 1) + gfx("a=T,f=32,q=2,C=1,i=2,z=2,"+wh(w, ht), solid4(w, ht, blue, 128)))
		h.Want(2, 1, over(blue, 128, red), "blue at half over red")
	})

	// Unicode placeholders.
	quadV := func(h *H, id int, keys string) string {
		return gfx(fmt.Sprintf("a=T,U=1,f=24,q=2,i=%d,c=2,r=2,%s%s", id, wh(2*h.cw, 2*h.ch), keys), quad(2*h.cw, 2*h.ch))
	}
	wantQuad := func(h *H, col, row int, why string) {
		h.t.Helper()
		h.Want(col, row, red, why)
		h.Want(col+1, row, green, why)
		h.Want(col, row+1, blue, why)
		h.Want(col+1, row+1, yellow, why)
	}
	add("placeholders", "row and column marks", func(h *H) {
		h.Send(at(2, 1) + quadV(h, 42, ""))
		h.none(red, "a virtual placement alone")
		h.Send(holders(3, 2, 2, 2, "\x1b[38;5;42m"))
		wantQuad(h, 3, 2, "2×2")
		h.Want(5, 2, bg, "beside")
	})
	add("placeholders", "a=p,U=1 and a 24-bit id", func(h *H) {
		h.Send(gfx("a=t,f=24,q=2,i=1193046,"+wh(2*h.cw, 2*h.ch), quad(2*h.cw, 2*h.ch)) + "\x1b_Ga=p,U=1,i=1193046,c=2,r=2,q=2\x1b\\")
		h.Send(holders(3, 2, 2, 2, "\x1b[38;2;18;52;86m"))
		wantQuad(h, 3, 2, "id 0x123456")
	})
	add("placeholders", "the id's high byte", func(h *H) {
		h.Send(quadV(h, 42+2<<24, ""))
		id := 42 + 2<<24
		h.Send(quadV(h, id, "") + quadV(h, 42|2<<24, ""))
		s := "\x1b[38;5;42m"
		h.Send(at(3, 2) + s + ph + marks[0] + marks[0] + marks[2] + ph + marks[0] + marks[1] + marks[2] +
			at(3, 3) + ph + marks[1] + marks[0] + marks[2] + ph + marks[1] + marks[1] + marks[2] + "\x1b[0m")
		wantQuad(h, 3, 2, "id 42 + 2<<24")
	})
	add("placeholders", "left out marks carry on", func(h *H) {
		h.Send(quadV(h, 42, "") + at(3, 2) + "\x1b[38;5;42m" + ph + marks[0] + ph + at(3, 3) + ph + marks[1] + ph + "\x1b[0m")
		wantQuad(h, 3, 2, "only row marks")
		h.Send(at(8, 2) + "\x1b[38;5;42m" + ph + marks[1] + marks[0] + ph + marks[1] + "\x1b[0m")
		h.Want(8, 2, blue, "row 1, column 0")
		h.Want(9, 2, yellow, "row 1 again")
	})
	add("placeholders", "the underline color picks the placement", func(h *H) {
		w, ht := 2*h.cw, 2*h.ch
		h.Send(gfx("a=t,f=24,q=2,i=42,"+wh(w, ht), quad(w, ht)) +
			"\x1b_Ga=p,U=1,i=42,p=1,c=2,r=2,q=2\x1b\\\x1b_Ga=p,U=1,i=42,p=2,c=4,r=4,q=2\x1b\\")
		h.Send(at(3, 2) + "\x1b[38;5;42m\x1b[58;5;2m" + ph + marks[0] + marks[0] + ph + marks[0] + marks[1] + ph + marks[0] + marks[2] + "\x1b[0m")
		h.Want(4, 2, red, "column 1 of 4")
		h.Want(5, 2, green, "column 2 of 4")
	})
	add("placeholders", "fits the box, shape kept, background shows", func(h *H) {
		h.Send(gfx("a=T,U=1,f=24,q=2,i=42,c=4,r=1,"+wh(h.cw, h.ch), solid3(h.cw, h.ch, red)))
		h.Send(holders(3, 2, 4, 1, "\x1b[38;5;42;48;2;0;0;255m"))
		if _, _, w, ht, _ := h.Box(red); w < h.cw-1 || w > h.cw+1 || ht != h.ch {
			h.Errorf("red is %d×%d, want %d×%d", w, ht, h.cw, h.ch)
		}
		h.Want(3, 2, blue, "the cell's background")
	})
	add("placeholders", "go with the text", func(h *H) {
		h.Send(quadV(h, 42, "") + holders(3, 4, 2, 2, "\x1b[38;5;42m"))
		h.Send(at(0, h.wire.rows-1) + "\n\n")
		wantQuad(h, 3, 2, "after two lines of scroll")
		h.Send(at(0, 2) + "\x1b[2K")
		h.Want(3, 2, bg, "its line erased")
		h.Want(3, 3, blue, "the other line")
	})
	add("placeholders", "d=a spares virtual ones, d=i takes them", func(h *H) {
		h.Send(quadV(h, 42, "") + holders(3, 2, 2, 2, "\x1b[38;5;42m") + "\x1b_Ga=d,d=a\x1b\\")
		wantQuad(h, 3, 2, "after d=a")
		h.Send("\x1b_Ga=d,d=i,i=42\x1b\\")
		h.none(red, "after d=i")
	})
	add("placeholders", "new pixels for the id show", func(h *H) {
		h.Send(quadV(h, 42, "") + holders(3, 2, 2, 2, "\x1b[38;5;42m"))
		h.Shot()
		h.Send(gfx("a=T,U=1,f=24,q=2,i=42,c=2,r=2,"+wh(2*h.cw, 2*h.ch), solid3(2*h.cw, 2*h.ch, cyan)))
		h.mustBox(cyan, 3, 2, 2, 2, "the second image")
	})

	// Relative placements.
	parent := func(h *H, col, row int) string { return h.put(1, col, row, 2, 1, blue, ",p=1") }
	child := func(h *H, keys string) string {
		return h.load(2, 1, 1, red) + at(20, 9) + "\x1b_Ga=p,i=2,p=1,P=1,Q=1" + keys + "\x1b\\"
	}
	add("relative", "H and V from the parent", func(h *H) {
		h.Send(parent(h, 4, 3) + child(h, ",H=3,V=1") + "\x1b[6n")
		if r := h.Raw(); !strings.Contains(r, "i=2,p=1;OK") || !strings.Contains(r, "\x1b[10;21R") {
			h.Errorf("answers %q, want OK and the cursor left at 10;21", r)
		}
		h.mustBox(red, 7, 4, 1, 1, "H=3,V=1")
		h.Send("\x1b_Ga=p,i=2,p=1,P=1,Q=1,H=-2,V=-1,q=2\x1b\\")
		h.mustBox(red, 2, 2, 1, 1, "H=-2,V=-1")
	})
	add("relative", "moves and goes with the parent", func(h *H) {
		h.Send(parent(h, 4, 3) + child(h, ",H=3,V=1,q=2") + at(10, 6) + "\x1b_Ga=p,i=1,p=1,C=1,q=2\x1b\\")
		h.mustBox(red, 13, 7, 1, 1, "the parent moved")
		h.Send("\x1b_Ga=d,d=i,i=1,p=1\x1b\\")
		h.none(red, "the parent deleted")
		h.Send("\x1b_Ga=p,i=2\x1b\\")
		h.WantCode("i=2", "ENOENT")
	})
	add("relative", "a chain of 8", func(h *H) {
		s := parent(h, 1, 1) + h.load(2, 1, 1, red)
		for i := 1; i <= 8; i++ {
			p, q := 2, i-1
			if i == 1 {
				p, q = 1, 1
			}
			s += fmt.Sprintf("\x1b_Ga=p,i=2,p=%d,P=%d,Q=%d,H=1,V=1,q=1\x1b\\", i, p, q)
		}
		h.Send(s)
		h.WantReply("")
		h.Want(9, 9, red, "the eighth")
	})
	add("relative", "ECYCLE, ENOPARENT, EINVAL for virtual", func(h *H) {
		h.Send(parent(h, 4, 3) + child(h, ",H=3,q=2") + "\x1b_Ga=p,i=1,p=1,P=2,Q=1\x1b\\")
		h.WantCode("i=1,p=1", "ECYCLE")
		h.Send("\x1b_Ga=p,i=2,p=2,P=55,Q=1\x1b\\")
		h.WantCode("i=2,p=2", "ENOPARENT")
		h.Send("\x1b_Ga=p,i=2,p=3,U=1,c=1,r=1,P=1,Q=1\x1b\\")
		h.WantCode("i=2,p=3", "EINVAL")
	})
	add("relative", "to a placeholder, moving with the text", func(h *H) {
		h.Send(gfx("a=T,U=1,f=32,q=2,i=42,p=5,c=1,r=1,s=1,v=1", []byte{0, 0, 0, 0}) +
			at(3, 5) + "\x1b[38;5;42;58;5;5m" + ph + marks[0] + marks[0] + "\x1b[0m" + h.load(2, 1, 1, red) +
			"\x1b_Ga=p,i=2,p=1,P=42,Q=5,H=2,V=1\x1b\\")
		h.WantReply("i=2,p=1;OK")
		h.mustBox(red, 5, 6, 1, 1, "by the placeholder")
		h.Send(at(0, h.wire.rows-1) + "\n\n")
		h.mustBox(red, 5, 4, 1, 1, "after two lines of scroll")
	})

	// Deletion. Two images: 1 (red) at 2,1, z=1; 2 (green) at 6,3, z=2.
	del := func(name, keys string, redGoes, greenGoes bool) {
		for _, up := range []bool{false, true} {
			k := keys
			if up {
				if keys == "" {
					continue
				}
				k = "d=" + strings.ToUpper(keys[2:3]) + keys[3:]
			}
			n := strings.TrimSpace(k + " " + name)
			add("delete", n, func(h *H) {
				h.Send(h.put(1, 2, 1, 2, 2, red, ",z=1") + h.put(2, 6, 3, 2, 2, green, ",z=2") + at(3, 2) + "\x1b_G" + strings.TrimSuffix("a=d,"+k, ",") + "\x1b\\")
				for _, c := range []struct {
					id, col, row int
					c            RGB
					goes         bool
				}{{1, 2, 1, red, redGoes}, {2, 6, 3, green, greenGoes}} {
					if c.goes {
						h.none(c.c, k)
					} else {
						h.mustBox(c.c, c.col, c.row, 2, 2, k)
					}
				}
				h.Reply()
				h.Send("\x1b_Ga=p,i=1,p=9\x1b\\\x1b_Ga=p,i=2,p=9\x1b\\")
				want := func(goes bool) string {
					if goes && up {
						return "ENOENT"
					}
					return "OK"
				}
				r := strings.Split(h.Reply(), "|")
				if len(r) != 2 || !strings.Contains(r[0], ";"+want(redGoes)) || !strings.Contains(r[1], ";"+want(greenGoes)) {
					h.Errorf("then a=p of each answers %q, want %s and %s", r, want(redGoes), want(greenGoes))
				}
			})
		}
	}
	del("(no d)", "", true, true)
	del("all", "d=a", true, true)
	del("id", "d=i,i=1", true, false)
	del("at the cursor", "d=c", true, false)
	del("at a cell", "d=p,x=7,y=4", false, true)
	del("at a cell, another z", "d=q,x=7,y=4,z=1", false, false)
	del("at a cell and z", "d=q,x=7,y=4,z=2", false, true)
	del("range of ids", "d=r,x=2,y=5", false, true)
	del("column", "d=x,x=4", true, false)
	del("row", "d=y,y=5", false, true)
	del("z", "d=z,z=1", true, false)
	for _, d := range []string{"i", "I"} {
		add("delete", "d="+d+" with p", func(h *H) {
			h.Send(h.put(1, 2, 1, 1, 1, red, ",p=1") + at(6, 3) + "\x1b_Ga=p,i=1,p=2,C=1,q=2\x1b\\\x1b_Ga=d,i=1,p=1,d=" + d + "\x1b\\")
			h.mustBox(red, 6, 3, 1, 1, "placement 2 only")
			h.Send("\x1b_Ga=p,i=1,p=3\x1b\\")
			h.WantReply("i=1,p=3;OK") // still placed elsewhere: the data stays
		})
	}
	for _, d := range []string{"n", "N"} {
		add("delete", "d="+d+" the newest of a number", func(h *H) {
			w := wh(h.cw, h.ch)
			h.Send(at(2, 1) + gfx("a=T,C=1,f=24,q=2,I=13,"+w, solid3(h.cw, h.ch, red)) + at(5, 1) + gfx("a=T,C=1,f=24,q=2,I=13,"+w, solid3(h.cw, h.ch, green)))
			h.Send("\x1b_Ga=d,I=13,d=" + d + "\x1b\\")
			h.mustBox(red, 2, 1, 1, 1, "the older")
			h.none(green, "the newest")
		})
	}
	add("delete", "d=a spares what's in the scrollback", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + at(0, h.wire.rows-1) + strings.Repeat("\n", 30) + "\x1b_Ga=d,d=a\x1b\\")
		h.scrollTop()
		h.mustBox(red, 2, 1, 1, 1, "in the scrollback")
	})
	add("delete", "d=f and d=F take the frames", func(h *H) {
		h.Send(h.frames(100000) + "\x1b_Ga=a,i=1,c=2,q=2\x1b\\")
		h.Want(2, 1, green, "frame 2")
		// kitty: without r the frames after the root go, one a command.
		h.Send(strings.Repeat("\x1b_Ga=d,d=f,i=1,r=2\x1b\\", 2))
		h.Send("\x1b_Ga=a,i=1,c=2,q=2\x1b\\")
		h.Want(2, 1, red, "only the root is left")
	})

	// Animation.
	add("animation", "client-driven: a=a,c=N", func(h *H) {
		h.Send(h.frames(100000))
		h.Want(2, 1, red, "frame 1")
		for i, c := range []RGB{green, blue, red} {
			h.Send(fmt.Sprintf("\x1b_Ga=a,i=1,c=%d,q=2\x1b\\", []int{2, 3, 1}[i]))
			h.Want(2, 1, c, "after c=")
		}
	})
	add("animation", "a=f answers OK, ENOENT for no image", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + gfx("a=f,f=24,i=1,"+wh(h.cw, h.ch), solid3(h.cw, h.ch, green)))
		if r := h.Reply(); !strings.HasPrefix(r, "i=1") || !strings.HasSuffix(r, ";OK") {
			h.Errorf("reply %q", r)
		}
		h.Send(gfx("a=f,f=24,i=5,"+wh(1, 1), solid3(1, 1, green)))
		if r := h.Reply(); !strings.HasPrefix(r, "i=5") || !strings.Contains(r, ";ENOENT") {
			h.Errorf("reply %q, want ENOENT", r)
		}
	})
	add("animation", "part of a frame over a base (c=1), or over Y", func(h *H) {
		half := gfx(fmt.Sprintf("a=f,f=24,q=2,i=1,c=1,x=%d,y=0,%s", h.cw, wh(h.cw, h.ch)), solid3(h.cw, h.ch, green))
		h.Send(h.put(1, 2, 1, 2, 1, red, "") + half + "\x1b_Ga=a,i=1,c=2,q=2\x1b\\")
		h.Want(2, 1, red, "the base")
		h.Want(3, 1, green, "the part")
		h.Send(gfx(fmt.Sprintf("a=f,f=24,q=2,i=1,Y=%d,x=%d,y=0,%s", uint32(0x0000ffff), h.cw, wh(h.cw, h.ch)), solid3(h.cw, h.ch, green)) + "\x1b_Ga=a,i=1,c=3,q=2\x1b\\")
		h.Want(2, 1, blue, "Y")
		h.Want(3, 1, green, "the part")
	})
	add("animation", "frames blend, X=1 replaces", func(h *H) {
		f := func(x string) string {
			return gfx("a=f,f=32,q=2,i=1,c=1,"+wh(h.cw, h.ch)+x, solid4(h.cw, h.ch, blue, 128))
		}
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + f("") + f(",X=1") + "\x1b_Ga=a,i=1,c=2,q=2\x1b\\")
		h.Want(2, 1, over(blue, 128, red), "blended")
		h.Send("\x1b_Ga=a,i=1,c=3,q=2\x1b\\")
		h.Want(2, 1, over(blue, 128, bg), "replaced")
	})
	add("animation", "r= edits the frame shown", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 1, red, ""))
		h.Shot()
		h.Send(gfx(fmt.Sprintf("a=f,r=1,f=24,q=2,i=1,x=%d,%s", h.cw, wh(h.cw, h.ch)), solid3(h.cw, h.ch, cyan)))
		h.Want(2, 1, red, "left")
		h.Want(3, 1, cyan, "edited")
	})
	add("animation", "frames in chunks, o=z, PNG", func(h *H) {
		w, ht := 10*h.cw, 5*h.ch
		h.Send(h.put(1, 2, 1, 10, 5, red, "") +
			gfx("a=f,f=32,q=2,i=1,"+wh(w, ht), solid4(w, ht, green, 255)) +
			gfx("a=f,f=24,o=z,q=2,i=1,"+wh(w, ht), deflate(solid3(w, ht, blue))) +
			gfx("a=f,f=100,q=2,i=1", pngOf(w, ht, yellow, 255)))
		for i, c := range []RGB{green, blue, yellow} {
			h.Send(fmt.Sprintf("\x1b_Ga=a,i=1,c=%d,q=2\x1b\\", i+2))
			h.mustBox(c, 2, 1, 10, 5, "frame")
		}
	})
	add("animation", "a=c composes, C=1 replaces", func(h *H) {
		h.Send(h.frames(100000) + fmt.Sprintf("\x1b_Ga=c,i=1,r=2,c=1,w=%d,h=%d,X=0,Y=0,x=%d,y=%d,C=1\x1b\\", h.cw, h.ch, h.cw, h.ch))
		if r := h.Reply(); r != "" && !strings.HasSuffix(r, ";OK") {
			h.Errorf("reply %q", r)
		}
		h.Want(2, 1, red, "left alone")
		h.Want(3, 2, green, "composed onto the frame that shows")
	})
	add("animation", "a=c errors", func(h *H) {
		h.Send(h.frames(100000))
		h.Reply()
		for _, c := range [][2]string{{"i=1,r=9,c=1", "ENOENT"}, {"i=7,r=1,c=1", "ENOENT"}, {"i=1,r=2,c=1,x=9,w=9999", "EINVAL"}, {"i=1,r=1,c=1", "EINVAL"}} {
			h.Send("\x1b_Ga=c," + c[0] + "\x1b\\")
			if r := h.Reply(); !strings.Contains(r, ";"+c[1]) {
				h.Errorf("a=c,%s answers %q, want %s", c[0], r, c[1])
			}
		}
	})
	sample := func(h *H, d time.Duration, want RGB, why string) {
		h.t.Helper()
		h.Advance(d)
		h.Want(2, 1, want, why)
	}
	add("animation", "s=3 plays and loops", func(h *H) {
		h.Send(h.frames(1000) + "\x1b_Ga=a,i=1,s=3,q=2\x1b\\")
		h.Want(2, 1, red, "0 s")
		sample(h, 1500*ms, green, "1.5 s")
		sample(h, 1000*ms, blue, "2.5 s")
		sample(h, 1000*ms, red, "3.5 s, looped")
		sample(h, 1000*ms, green, "4.5 s")
	})
	add("animation", "s=1 stops, s=3 goes on", func(h *H) {
		h.Send(h.frames(1000) + "\x1b_Ga=a,i=1,s=3,q=2\x1b\\")
		h.Shot()
		sample(h, 1500*ms, green, "playing")
		h.Send("\x1b_Ga=a,i=1,s=1,q=2\x1b\\")
		sample(h, 3000*ms, green, "stopped")
		h.Send("\x1b_Ga=a,i=1,s=3,q=2\x1b\\")
		h.Shot()
		sample(h, 1500*ms, blue, "on again")
	})
	add("animation", "s=2 waits at the last for more frames", func(h *H) {
		h.Send(h.frames(1000) + "\x1b_Ga=a,i=1,s=2,q=2\x1b\\")
		h.Shot()
		sample(h, 1500*ms, green, "1.5 s")
		sample(h, 5000*ms, blue, "waiting")
		h.Send(gfx("a=f,f=24,q=2,i=1,z=1000,"+wh(2*h.cw, 2*h.ch), solid3(2*h.cw, 2*h.ch, yellow)))
		h.Shot()
		sample(h, 1200*ms, yellow, "a new frame")
	})
	add("animation", "v=2 plays a set number of loops", func(h *H) {
		h.Send(h.frames(1000) + "\x1b_Ga=a,i=1,s=3,v=2,q=2\x1b\\")
		h.Shot()
		sample(h, 1500*ms, green, "1.5 s")
		h.Advance(8000 * ms)
		a := h.Mid(2, 1)
		h.Advance(1000 * ms)
		b := h.Mid(2, 1)
		h.Advance(1000 * ms)
		if c := h.Mid(2, 1); a != b || b != c {
			h.Errorf("still playing after its loops: %v %v %v", a, b, c)
		}
	})
	add("animation", "z<0 frames are skipped", func(h *H) {
		f := func(c RGB, z int) string {
			return gfx(fmt.Sprintf("a=f,f=24,q=2,i=1,z=%d,%s", z, wh(h.cw, h.ch)), solid3(h.cw, h.ch, c))
		}
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + f(green, -1) + f(blue, 1000) + "\x1b_Ga=a,i=1,r=1,z=1000,q=2\x1b\\\x1b_Ga=a,i=1,s=3,q=2\x1b\\")
		seen := map[RGB]bool{h.Mid(2, 1): true}
		for range 30 {
			h.Advance(100 * ms)
			seen[h.Mid(2, 1)] = true
		}
		if !seen[red] || !seen[blue] || seen[green] {
			h.Errorf("colors seen %v, want red and blue only", seen)
		}
	})
	add("animation", "the gap is 40 ms when left out", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + gfx("a=f,f=24,q=2,i=1,"+wh(h.cw, h.ch), solid3(h.cw, h.ch, green)) +
			"\x1b_Ga=a,i=1,r=1,z=40,q=2\x1b\\\x1b_Ga=a,i=1,s=3,q=2\x1b\\")
		n, last := 0, h.Mid(2, 1)
		for range 62 { // a second of frames
			h.tt.Frame()
			h.img = h.tt.Image()
			if c := h.Mid(2, 1); c != last {
				n, last = n+1, c
			}
		}
		if n < 15 || n > 27 {
			h.Errorf("%d changes in a second, want about 25", n)
		}
	})
	add("animation", "plays in a placeholder", func(h *H) {
		w := wh(h.cw, h.ch)
		h.Send(gfx("a=T,U=1,c=1,r=1,f=24,q=2,i=1,"+w, solid3(h.cw, h.ch, red)) + gfx("a=f,z=1000,f=24,q=2,i=1,"+w, solid3(h.cw, h.ch, green)) +
			"\x1b_Ga=a,i=1,r=1,z=1000,q=2\x1b\\\x1b_Ga=a,i=1,s=3,q=2\x1b\\" + holders(2, 1, 1, 1, "\x1b[38;5;1m"))
		h.Want(2, 1, red, "0 s")
		sample(h, 1500*ms, green, "1.5 s")
	})

	// The rest of the terminal.
	add("screen", "scrolls with text, cut at the top", func(h *H) {
		h.Send(at(2, 2) + gfx("a=T,f=24,q=2,C=1,i=1,"+wh(2*h.cw, 4*h.ch), quad(2*h.cw, 4*h.ch)) + at(0, h.wire.rows-1) + "\n")
		h.Want(2, 1, red, "a line up")
		h.Want(2, 3, blue, "a line up")
		h.Send(strings.Repeat("\n", 3))
		h.Want(2, 0, blue, "its top half gone")
		h.Want(3, 1, yellow, "its top half gone")
		h.Want(2, 2, bg, "under it")
	})
	add("screen", "shows in the scrollback", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 2, red, "") + at(0, h.wire.rows-1) + strings.Repeat("\n", 40))
		h.none(red, "scrolled off")
		h.scrollTop()
		h.mustBox(red, 2, 1, 2, 2, "scrolled back")
	})
	add("screen", "scroll region: inside moves, outside stays, straddling stays", func(h *H) {
		h.Send("\x1b[4;10r" + h.put(1, 2, 5, 1, 2, red, "") + h.put(2, 4, 12, 1, 1, green, "") + h.put(3, 6, 2, 1, 3, blue, "") + at(0, 9) + "\n")
		h.mustBox(red, 2, 4, 1, 2, "inside")
		h.mustBox(green, 4, 12, 1, 1, "outside")
		h.mustBox(blue, 6, 2, 1, 3, "across the margin")
	})
	add("screen", "scroll region: cut at the margin", func(h *H) {
		h.Send("\x1b[4;10r" + h.put(1, 2, 3, 1, 2, red, "") + at(0, 9) + "\n")
		h.mustBox(red, 2, 3, 1, 1, "half of it left")
	})
	add("screen", "2J clears images", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + "\x1b[2J")
		h.none(red, "2J")
	})
	add("screen", "other erases and text leave images", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 2, red, "") + at(0, 1) + "\x1b[2K\x1b[J" + at(2, 1) + "\x1b[4X\x1b[1Kabcd")
		h.mustBox(red, 2, 1, 2, 2, "after EL, ED 0, ECH and text")
	})
	add("screen", "a reset (RIS) clears images", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + "\x1bc")
		h.none(red, "RIS")
	})
	add("screen", "the alternate screen has its own", func(h *H) {
		h.Send(h.put(1, 2, 1, 1, 1, red, "") + "\x1b[?1049h")
		h.none(red, "the main screen's")
		h.Send(h.put(2, 4, 1, 1, 1, green, ""))
		h.mustBox(green, 4, 1, 1, 1, "the alternate screen's")
		h.Send("\x1b[?1049l")
		h.none(green, "back on the main screen")
		h.mustBox(red, 2, 1, 1, 1, "back on the main screen")
		h.Send("\x1b[?1049h")
		h.none(green, "entering again clears it")
	})
	add("screen", "survives a resize", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 1, red, ""))
		for _, s := range [][2]float32{{300, 320}, {300, 200}, {600, 400}} {
			h.tt.Resize(s[0], s[1])
			h.tt.Frame()
			if h.rex != nil {
				h.settle()
			}
			h.Send("")
			h.mustBox(red, 2, 1, 2, 1, fmt.Sprintf("at %v", s))
		}
	})

	// Storage.
	cases = append(cases, kase{"limits", "over the limit the oldest goes", 1 << 20, func(h *H) {
		var s string
		for i := range 5 { // 256 KB each, 1 MiB in all
			s += at(3*i, 1) + gfx(fmt.Sprintf("a=T,f=32,o=z,q=2,C=1,c=2,r=1,i=%d,s=256,v=256", i+1), deflate(solid4(256, 256, red, 255)))
		}
		h.Send(s)
		h.Want(0, 1, bg, "the oldest")
		h.At(12, 1, 0, 0)
		if _, _, _, _, n := h.Box(red); n == 0 {
			h.Errorf("the newest don't show")
		}
	}}, kase{"limits", "images not placed go first", 1 << 20, func(h *H) {
		im := func(a string, id int, c RGB) string {
			return gfx(fmt.Sprintf("a=%s,f=32,o=z,q=2,C=1,c=1,r=1,i=%d,s=256,v=256", a, id), deflate(solid4(256, 256, c, 255)))
		}
		h.Send(at(1, 1) + im("T", 1, red) + im("t", 2, green) + im("t", 3, green) + im("t", 4, green) + at(5, 1) + im("T", 5, blue))
		if x, _, _, _, n := h.Box(red); n == 0 || x/h.cw != 1 {
			h.Errorf("the placed image went before those not placed")
		}
		if _, _, _, _, n := h.Box(blue); n == 0 {
			h.Errorf("the new image doesn't show")
		}
	}}, kase{"limits", "an image over the limit is refused", 1 << 20, func(h *H) {
		h.Send(at(1, 1) + gfx("a=T,f=32,o=z,i=1,s=600,v=600", deflate(solid4(600, 600, red, 255))))
		h.none(red, "too big")
		if h.rex == nil {
			if r := h.Reply(); !strings.HasPrefix(r, "i=1;E") {
				h.Errorf("reply %q, want an error", r)
			}
		}
	}}, kase{"limits", "ImageLimit<0 refuses all", -1, func(h *H) {
		h.Send(h.put(1, 1, 1, 1, 1, red, "") + "\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\")
		h.none(red, "refused")
		if h.rex == nil {
			h.WantReply("")
		}
	}})

	// Files and shared memory: paths on the terminal's machine.
	file := func(h *H, name string, p []byte) string {
		dir, _ := os.MkdirTemp("", "kgp")
		f := filepath.Join(dir, name)
		os.WriteFile(f, p, 0o600)
		return f
	}
	add("media", "t=f reads a PNG file", func(h *H) {
		f := file(h, "a.png", pngOf(h.cw, h.ch, red, 255))
		h.Send(at(2, 1) + gfx("a=T,f=100,t=f,i=1", []byte(f)))
		h.WantReply("i=1;OK")
		h.mustBox(red, 2, 1, 1, 1, "t=f")
	})
	for _, k := range []string{"", ",S=SZ", ",O=10,S=SZ", ",O=10"} {
		add("media", "t=f raw pixels"+strings.ReplaceAll(k, ",", " "), func(h *H) {
			px := solid3(h.cw, h.ch, green)
			if strings.Contains(k, "O=") {
				px = append([]byte("0123456789"), px...)
			}
			if k == ",O=10,S=SZ" {
				px = append(px, "trailing"...)
			}
			h.Send(at(4, 1) + gfx("a=T,f=24,t=f,i=2,"+wh(h.cw, h.ch)+strings.ReplaceAll(k, "SZ", fmt.Sprint(3*h.cw*h.ch)), []byte(file(h, "b.rgb", px))))
			h.WantReply("i=2;OK")
			h.mustBox(green, 4, 1, 1, 1, "raw")
		})
	}
	add("media", "t=t reads and deletes a temporary file", func(h *H) {
		f := file(h, "tty-graphics-protocol-1.png", pngOf(h.cw, h.ch, red, 255))
		h.Send(at(2, 1) + gfx("a=T,f=100,t=t,i=1", []byte(f)))
		h.WantReply("i=1;OK")
		h.mustBox(red, 2, 1, 1, 1, "t=t")
		if _, err := os.Stat(f); err == nil {
			h.Errorf("the file is still there")
		}
	})
	add("media", "t=s reads shared memory", func(h *H) {
		name := fmt.Sprintf("/kgp%d", time.Now().UnixNano()%1e9)
		mk := exec.Command("python3", "-I", "-c", `import sys,os,_posixshmem,mmap
d=sys.stdin.buffer.read(); fd=_posixshmem.shm_open(sys.argv[1],os.O_CREAT|os.O_RDWR,0o600); os.ftruncate(fd,len(d)); m=mmap.mmap(fd,len(d)); m[:]=d`, name)
		mk.Stdin = bytes.NewReader(solid3(h.cw, h.ch, red))
		if out, err := mk.CombinedOutput(); err != nil {
			h.t.Skipf("no shared memory: %v %s", err, out)
		}
		defer exec.Command("python3", "-I", "-c", "import sys,_posixshmem; _posixshmem.shm_unlink(sys.argv[1])", name).Run()
		h.Send(at(2, 1) + gfx("a=T,f=24,t=s,i=1,"+wh(h.cw, h.ch), []byte(name)))
		h.WantReply("i=1;OK")
		h.mustBox(red, 2, 1, 1, 1, "t=s")
	})
	add("media", "one error for every unreadable file", func(h *H) {
		dir, _ := os.MkdirTemp("", "kgp")
		small := file(h, "small", []byte("xx"))
		seen := map[string]bool{}
		special := "/dev/zero"
		if runtime.GOOS == "windows" {
			special = `\\.\NUL`
		}
		for _, p := range []string{filepath.Join(dir, "missing"), dir, special, small} {
			h.Send(gfx("a=q,f=24,t=f,i=1,s=10,v=10", []byte(p)))
			r := h.Reply()
			seen[r] = true
			if !strings.HasPrefix(r, "i=1;E") {
				h.Errorf("%s: reply %q, want an error", p, r)
			}
		}
		if len(seen) != 1 {
			h.Errorf("the answers tell the files apart: %v", seen)
		}
	})
	add("media", "one error for every file that isn't a PNG", func(h *H) {
		dir, _ := os.MkdirTemp("", "kgp")
		seen := map[string]bool{}
		for _, p := range []string{filepath.Join(dir, "missing"), dir, file(h, "text", []byte("not a PNG"))} {
			h.Send(gfx("a=q,f=100,t=f,i=1", []byte(p)))
			seen[h.Reply()] = true
		}
		if len(seen) != 1 {
			h.Errorf("the answers tell the files apart: %v", seen)
		}
	})
	add("media", "t=t leaves a file not named for it", func(h *H) {
		f := file(h, "keep.png", pngOf(h.cw, h.ch, red, 255))
		h.Send(at(2, 1) + gfx("a=T,f=100,t=t,i=1,q=2", []byte(f)))
		if _, err := os.Stat(f); err != nil {
			h.Errorf("deleted a file without tty-graphics-protocol in its name")
		}
	})

	add("reattach", "an image on screen", func(h *H) {
		h.Send(h.put(1, 2, 1, 2, 1, red, ""))
		h.needRex()
		h.mustBox(red, 2, 1, 2, 1, "before")
		h.Reattach()
		h.mustBox(red, 2, 1, 2, 1, "after")
	})
	add("reattach", "an image in the scrollback", func(h *H) {
		h.needRex()
		h.Send(h.put(1, 2, 1, 2, 1, red, "") + at(0, h.wire.rows-1) + strings.Repeat("\n", 40))
		h.scrollTop()
		h.mustBox(red, 2, 1, 2, 1, "before")
		h.Reattach()
		h.scrollTop()
		h.mustBox(red, 2, 1, 2, 1, "after")
	})
	add("reattach", "placeholders", func(h *H) {
		h.needRex()
		h.Send(quadV(h, 42, "") + holders(3, 2, 2, 2, "\x1b[38;5;42m"))
		h.Reattach()
		wantQuad(h, 3, 2, "after")
	})
	add("reattach", "the program can place its image again", func(h *H) {
		h.needRex()
		h.Send(h.put(1, 2, 1, 1, 1, red, ""))
		h.Reattach()
		h.Send(at(5, 5) + "\x1b_Ga=p,i=1,p=2,C=1\x1b\\")
		h.WantReply("i=1,p=2;OK")
		h.Want(5, 5, red, "a=p after the attach")
	})
}

func (h *H) needRex() {
	if h.rex == nil {
		h.t.Skip("only through Rex")
	}
}

// frames is image 1, 2×2 cells at 2,1: red, green and blue, each with the gap.
func (h *H) frames(gap int) string {
	w := wh(2*h.cw, 2*h.ch)
	f := func(c RGB) string {
		return gfx(fmt.Sprintf("a=f,f=24,q=2,i=1,z=%d,%s", gap, w), solid3(2*h.cw, 2*h.ch, c))
	}
	return h.put(1, 2, 1, 2, 2, red, "") + f(green) + f(blue) + fmt.Sprintf("\x1b_Ga=a,i=1,r=1,z=%d,q=2\x1b\\", gap)
}

func (h *H) scrollTop() {
	h.tt.Wheel(ui.Point{X: 50, Y: 50}, 0, -1e5, true, 0)
	h.tt.Frame()
	h.img = nil
}

var _ = color.NRGBA{}

// The known failures (PATCHES.md, "What stays wrong").
var knownDirect = map[string]string{
	"formats/f=8 indexed (0.50)":                   "Ghostty has no f=8",
	"formats/f=16 indexed with alpha (0.50)":       "Ghostty has no f=16",
	"feature query (0.50)/e=T U=1 C=1":             "Ghostty has no e=",
	"feature query (0.50)/e=f r=1 X=1":             "Ghostty has no e=",
	"layout/c with r letterboxes, not stretches":   "Ghostty stretches",
	"relative/moves and goes with the parent":      "Ghostty's d=i leaves the parent's children",
	"media/t=f reads a PNG file":                   "MyGo opens no files a program names, on purpose",
	"media/t=f raw pixels":                         "MyGo opens no files a program names, on purpose",
	"media/t=f raw pixels S=SZ":                    "MyGo opens no files a program names, on purpose",
	"media/t=f raw pixels O=10 S=SZ":               "MyGo opens no files a program names, on purpose",
	"media/t=f raw pixels O=10":                    "MyGo opens no files a program names, on purpose",
	"media/t=t reads and deletes a temporary file": "MyGo opens no files a program names, on purpose",
	"media/t=s reads shared memory":                "MyGo opens no files a program names, on purpose",
}

// Through Rex, its server reads the files, where the program runs.
var knownRex = map[string]string{
	"formats/f=8 indexed (0.50)":                 "Ghostty has no f=8",
	"formats/f=16 indexed with alpha (0.50)":     "Ghostty has no f=16",
	"feature query (0.50)/e=T U=1 C=1":           "Ghostty has no e=",
	"feature query (0.50)/e=f r=1 X=1":           "Ghostty has no e=",
	"layout/c with r letterboxes, not stretches": "Ghostty stretches",
	"relative/moves and goes with the parent":    "Ghostty's d=i leaves the parent's children",
	"media/t=f raw pixels":                       "Rex takes only PNG from a file",
	"media/t=f raw pixels S=SZ":                  "Rex takes only PNG from a file",
	"media/t=f raw pixels O=10 S=SZ":             "Rex takes only PNG from a file",
	"media/t=f raw pixels O=10":                  "Rex takes only PNG from a file",
}
