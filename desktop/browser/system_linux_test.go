package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/unix"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

func loadSystem() {
	displays = func() []mygo.Display { return nil }
	layouts = func() (string, []uint64) { return "", nil }
}

func TestKeyOf(t *testing.T) {
	for _, x := range []struct {
		what       string
		ev         ui.KeyEvent
		vk, native int
	}{
		{"a", ui.KeyEvent{Key: ui.KeyA, Code: ui.CodeKeyA}, 'A', 38},
		{"French a, where Q is", ui.KeyEvent{Key: ui.KeyA, Code: ui.CodeKeyQ}, 'A', 24},
		{"a Russian letter, by its place", ui.KeyEvent{Code: ui.CodeKeyQ}, 'Q', 24},
		{"0", ui.KeyEvent{Key: ui.Key0, Code: ui.CodeDigit0}, '0', 19},
		{"F24", ui.KeyEvent{Code: ui.CodeF13 + 11}, 0x87, 202},
		{"7 of the keypad", ui.KeyEvent{Key: ui.Key7, Code: ui.CodeNumpad7}, 0x67, 79},
		{"Home there", ui.KeyEvent{Key: ui.KeyHome, Code: ui.CodeNumpad7}, 0x24, 79},
		{"Caps Lock as Escape", ui.KeyEvent{Key: ui.KeyEscape, Code: ui.CodeCapsLock}, 0x1b, 66},
	} {
		if vk, native := keyOf(x.ev, true); vk != x.vk || native != x.native {
			t.Errorf("%s: %#x %d, want %#x %d", x.what, vk, native, x.vk, x.native)
		}
	}
}

// A page hears of each key once, before its text, and of its end after that.
func TestTyping(t *testing.T) {
	a, b, shift := ui.KeyEvent{Key: ui.KeyA, Code: ui.CodeKeyA}, ui.KeyEvent{Key: ui.KeyB, Code: ui.CodeKeyB}, ui.KeyEvent{Code: ui.CodeShiftLeft}
	down, up := func(ev ui.KeyEvent) func(*view) { return func(v *view) { v.KeyComes(ev, true) } }, func(ev ui.KeyEvent) func(*view) {
		return func(v *view) { v.KeyComes(ev, false) }
	}
	text := func(s string) func(*view) { return func(v *view) { v.InsertText(s, false, 0, 0) } }
	composes := func(s string) func(*view) { return func(v *view) { v.Compose(s, len(s), false, 0, 0) } }
	left := func(ev ui.KeyEvent) func(*view) { return func(v *view) { v.keyDown(ev) } }
	for what, x := range map[string]struct {
		do   []func(*view)
		want []string
	}{
		"a letter":              {[]func(*view){down(a), text("a"), up(a)}, []string{"down 65 a", "type a", "up 65"}},
		"its text comes late":   {[]func(*view){down(a), up(a), down(b), text("a"), text("b"), up(b)}, []string{"down 65 a", "type a", "up 65", "down 66 b", "type b", "up 66"}},
		"Shift stays":           {[]func(*view){down(shift), left(shift), down(a), text("A"), up(a), up(shift)}, []string{"down 16", "down 65 A", "type A", "up 65", "up 16"}},
		"no text":               {[]func(*view){down(a), left(a), up(a)}, []string{"down 65", "up 65"}},
		"a dead key":            {[]func(*view){down(b), composes("´"), up(b), down(a), text("á"), up(a)}, []string{"down 229", "compose ´", "up 66", "down 229", "commit á", "up 65"}},
		"a word":                {[]func(*view){down(a), text("日本"), up(a)}, []string{"down 229", "commit 日本", "up 65"}},
		"beyond 16 bits":        {[]func(*view){text("😀")}, []string{"commit 😀"}},
		"let go of, not here":   {[]func(*view){up(a)}, nil},
		"nothing was composed":  {[]func(*view){composes("")}, nil},
		"a key that's repeated": {[]func(*view){down(a), text("a"), down(a), text("a"), up(a)}, []string{"down 65 a", "type a", "down 65 a", "type a", "up 65"}},
	} {
		on := &process{more: make(chan struct{}, 1)}
		v := &view{}
		v.p = &page{id: 1, on: on, view: v}
		for _, f := range x.do {
			f(v)
		}
		var got []string
		for _, k := range on.queue {
			s := ""
			switch {
			case k.Do == wire.Key && !k.On:
				s = fmt.Sprint("up ", k.VK)
			case k.Do == wire.Key && k.Char != 0:
				s = fmt.Sprintf("down %d %c", k.VK, rune(k.Char))
			case k.Do == wire.Key:
				s = fmt.Sprint("down ", k.VK)
			case k.Do == wire.Type:
				s = "type " + string(rune(k.Char))
			case k.Do == wire.Commit:
				s = "commit " + k.Text
			case k.Do == wire.Compose:
				s = "compose " + k.Text
			}
			got = append(got, s)
		}
		if !slices.Equal(got, x.want) {
			t.Errorf("%s: %q, want %q", what, got, x.want)
		}
	}
}

// A picture is only read from a file that's long enough and stays so: else
// reading it could end the app.
func TestMapped(t *testing.T) {
	file := func(size int64, seals int) int {
		t.Helper()
		f, err := unix.MemfdCreate("test", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
		if err == nil {
			err = unix.Ftruncate(f, size)
		}
		if err == nil {
			_, err = unix.FcntlInt(uintptr(f), unix.F_ADD_SEALS, seals)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(f) })
		return f
	}
	b, err := mapped(file(4*3*4, unix.F_SEAL_SHRINK), 4, 3)
	if err != nil || len(b) != 48 {
		t.Fatal(len(b), err)
	}
	_ = unix.Munmap(b)
	onDisk, err := os.Create(filepath.Join(t.TempDir(), "x"))
	if err == nil {
		defer onDisk.Close()
		err = onDisk.Truncate(48)
	}
	if err != nil {
		t.Fatal(err)
	}
	for what, f := range map[string]int{"too short": file(47, unix.F_SEAL_SHRINK), "may shrink": file(48, 0), "on a disk": int(onDisk.Fd()), "none": -1} {
		if _, err := mapped(f, 4, 3); err == nil {
			t.Errorf("%s: mapped", what)
		}
	}
	for _, f := range []wire.Frame{{Wide: 0, High: 3}, {Wide: 4, High: -1}, {Wide: 1 << 20, High: 1 << 20}} {
		if _, err := newPicture(f, file(48, unix.F_SEAL_SHRINK)); err == nil {
			t.Errorf("%d by %d", f.Wide, f.High)
		}
	}
}

// The engine hears that a picture is done with once no frame reads it.
func TestHeld(t *testing.T) {
	p, n := &picture{}, 0
	did := func() { n++ }
	if p.after(did); n != 1 {
		t.Error("it waits for nothing")
	}
	p.hold()
	p.hold()
	p.after(did)
	p.release()
	if n != 1 {
		t.Error("a frame still reads it")
	}
	if p.release(); n != 2 {
		t.Error("nobody was told")
	}
	p.hold()
	if p.release(); n != 2 {
		t.Error("told twice")
	}
}
