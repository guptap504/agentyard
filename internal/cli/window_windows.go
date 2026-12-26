package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/term"

	"github.com/guptap504/agentyard/internal/sys"
)

// ctrlBreak is Ctrl+Break pressed and let go, as a terminal in win32 input
// mode writes the key (ESC [ Vk ; Sc ; Uc ; Kd ; Cs ; Rc _): a console
// always reads those.
const ctrlBreak = "\x1b[3;70;0;1;8;1_\x1b[3;70;0;0;8;1_"

// filterWindow runs argv in a pseudo-console, hosted by the OpenConsole.exe
// that hosts this window for Rex: Windows' own may lose images, so it's
// only for a Rex without one.
func filterWindow(in, out *os.File, argv []string) (int, error) {
	cols, rows, err := term.GetSize(int(out.Fd()))
	if err != nil {
		return windowFailed, fmt.Errorf("not in a terminal: %w", err)
	}
	restore, err := rawConsole(in, out)
	if err != nil {
		return windowFailed, fmt.Errorf("not in a terminal: %w", err)
	}
	defer restore()
	// Ctrl+Break isn't a key a console's program can read: it comes as this
	// signal (Ctrl+C is a key here), and argv's console makes it again.
	brk := make(chan os.Signal, 4)
	signal.Notify(brk, os.Interrupt)
	// The window closed: Windows gives this process a few seconds.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGTERM)

	host, _ := sys.OpenConsoleBesideRex()
	con, err := sys.StartConsole(host, argv, cols, rows)
	if err != nil && host != "" {
		con, err = sys.StartConsole("", argv, cols, rows)
	}
	if err != nil {
		return windowFailed, err
	}

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		readConsole(windows.Handle(in.Fd()), con, func() {
			if c, r, err := term.GetSize(int(out.Fd())); err == nil {
				_ = con.Resize(c, r)
			}
		})
	}()
	_, drained := passFiltered(out, con)
	type exit struct {
		code int
		err  error
	}
	exited := make(chan exit, 1)
	go func() {
		code, err := con.Wait()
		exited <- exit{code, err}
	}()

	hangup, kill := (<-chan struct{})(closed), (<-chan time.Time)(nil)
	end := func() {
		hangup = nil
		go con.Close()
		kill = time.After(3 * time.Second)
	}
	for {
		select {
		case <-brk:
			_, _ = con.Write([]byte(ctrlBreak))
		case <-hangup:
			end()
		case <-hup:
			end()
		case <-kill:
			_ = con.Kill()
		case e := <-exited:
			// Its console writes what it still has as it closes, and ends
			// what argv left running in it.
			go con.Close()
			select {
			case <-drained:
			case <-time.After(10 * drainQuiet):
			}
			if e.err != nil {
				return windowFailed, e.err
			}
			return e.code, nil
		}
	}
}

// rawConsole has the window's console give keys as a terminal's sequences,
// Ctrl+C too, and changes of its size, and pass output on as it is.
func rawConsole(in, out *os.File) (restore func(), err error) {
	hin, hout := windows.Handle(in.Fd()), windows.Handle(out.Fd())
	var im, om uint32
	if err := errors.Join(windows.GetConsoleMode(hin, &im), windows.GetConsoleMode(hout, &om)); err != nil {
		return nil, err
	}
	restore = func() {
		_ = windows.SetConsoleMode(hin, im)
		_ = windows.SetConsoleMode(hout, om)
	}
	const cooked = windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_MOUSE_INPUT
	if err := errors.Join(
		windows.SetConsoleMode(hin, im&^cooked|windows.ENABLE_VIRTUAL_TERMINAL_INPUT|windows.ENABLE_WINDOW_INPUT),
		windows.SetConsoleMode(hout, om|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN),
	); err != nil {
		restore()
		return nil, err
	}
	return restore, nil
}

var readConsoleInput = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleInputW")

// inputRecord is Windows' INPUT_RECORD, its event read as a key's.
type inputRecord struct {
	kind    uint16
	_       uint16
	down    int32
	repeat  uint16
	key     uint16
	scan    uint16
	char    uint16
	control uint32
}

// readConsole copies what is typed into the console in to w, until either
// ends. It reads the console's events, not its text: only they tell of a
// new size.
func readConsole(in windows.Handle, w io.Writer, resized func()) {
	recs := make([]inputRecord, 1024)
	passKeys(w, func(soon bool) ([]inputRecord, bool) {
		if soon {
			if ev, _ := windows.WaitForSingleObject(in, 10); ev != windows.WAIT_OBJECT_0 {
				return nil, true
			}
		}
		var n uint32
		if r, _, _ := readConsoleInput.Call(uintptr(in), uintptr(unsafe.Pointer(&recs[0])), uintptr(len(recs)), uintptr(unsafe.Pointer(&n))); r == 0 {
			return nil, false
		}
		return recs[:n], true
	}, resized)
}

// passKeys writes the characters of the events read gives to w, until either
// ends: each of them, in their order, whatever the pieces they come in.
//
// An ESC that ends a piece waits for the next one: it is Escape, or a
// sequence whose rest is on its way, and argv's console takes what comes in
// one piece as one. read is then asked for what comes soon only, and gives
// no events when nothing does: it was Escape.
func passKeys(w io.Writer, read func(soon bool) (recs []inputRecord, ok bool), resized func()) {
	var units []uint16
	var text []byte
	for {
		esc := len(units) > 0 && units[len(units)-1] == 0x1b
		recs, ok := read(esc)
		if !ok {
			return
		}
		if esc && len(recs) == 0 {
			if _, err := w.Write([]byte{0x1b}); err != nil {
				return
			}
			units = units[:0]
			continue
		}
		size := false
		for _, r := range recs {
			switch {
			case r.kind == windows.WINDOW_BUFFER_SIZE_EVENT:
				size = true
			case r.kind == windows.KEY_EVENT && typed(r):
				for range max(r.repeat, 1) {
					units = append(units, r.char)
				}
			}
		}
		if size {
			resized()
		}
		text, units = appendUTF16(text[:0], units)
		if len(text) > 0 {
			if _, err := w.Write(text); err != nil {
				return
			}
		}
	}
}

// typed says a key event gives a character: a key's press, but for keys that
// have none (Shift alone), and the release of Alt after a character's number.
// A console writes the sequences of the other keys, and Ctrl+Space's NUL,
// as presses of no key.
func typed(r inputRecord) bool {
	if r.down == 0 {
		return r.key == windows.VK_MENU && r.char != 0
	}
	return r.char != 0 || r.key == 0
}

// appendUTF16 appends units as UTF-8, and returns what waits for more: the
// first half of a character, or an ESC.
func appendUTF16(dst []byte, units []uint16) ([]byte, []uint16) {
	rest := units[:0]
	if n := len(units); n > 0 && (units[n-1] == 0x1b || units[n-1] >= 0xd800 && units[n-1] < 0xdc00) {
		rest = append([]uint16{}, units[n-1])
		units = units[:n-1]
	}
	for _, r := range utf16.Decode(units) {
		dst = utf8.AppendRune(dst, r)
	}
	return dst, rest
}
