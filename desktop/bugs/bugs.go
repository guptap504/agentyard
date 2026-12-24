// Package bugs keeps the app's own panics in a file in its folder, bugs.log:
// when, which version, which part, and the stack. Nothing sends it anywhere.
//
// A panic says little of the user's: its value is one of Go's ("index out of
// range") or of our code, and a stack has functions and places in the
// source, not what they were given. The value is cut to one short line.
//
// What Go can't recover from (two goroutines writing one map, a crash in a
// system library) ends the app; its runtime writes that to crash.log, which
// the next start moves into bugs.log.
package bugs

import (
	"bytes"
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
)

const (
	maxFile  = 512 << 10 // then it starts anew, keeping one before it (bugs.old.log)
	maxStack = 32 << 10
	maxCrash = 128 << 10 // of the runtime's word, every goroutine's stack
	quiet    = time.Minute
	maxSites = 200
)

// Log is bugs.log.
type Log struct {
	dir, version string
	now          func() time.Time

	mu     sync.Mutex
	sites  map[uint64]*site // by the stack: a panic at every frame is one line
	seed   maphash.Seed
	failed bool // the last wasn't written
	ended  bool // Ended was called
}

type site struct {
	last time.Time
	more int // since, not written
}

// Open is the log in the app's folder. "" keeps none.
func Open(dir, version string) *Log {
	return &Log{dir: dir, version: version, now: time.Now, sites: map[uint64]*site{}, seed: maphash.MakeSeed()}
}

// File is where it is, for people: "" if there's none, or the last bug
// couldn't be written there.
func (l *Log) File() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return ""
	}
	return l.file()
}

func (l *Log) file() string {
	if l.dir == "" {
		return ""
	}
	return filepath.Join(l.dir, "bugs.log")
}

// open opens a file of the log's for writing. What isn't a file goes first: a
// pipe would hold up the app, and a link have it write elsewhere.
func open(file string, flags int) (*os.File, error) {
	if fi, err := os.Lstat(file); err == nil && !fi.Mode().IsRegular() {
		if err := os.Remove(file); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(file, os.O_WRONLY|os.O_CREATE|flags, 0o600)
}

// Note writes a panic down: part is what it broke, and where it was caught.
// One from the same place within a minute of the last is only counted. It
// says whether this is one of those.
func (l *Log) Note(part string, value any, stack []byte) (again bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	id := l.id(value, stack)
	x := l.sites[id]
	now := l.now()
	if x != nil && now.Sub(x.last) < quiet {
		x.more++
		return true
	}
	if x == nil {
		if len(l.sites) >= maxSites {
			clear(l.sites)
		}
		x = &site{}
		l.sites[id] = x
	}
	l.write(Text(l.version, part, value, stack, now), x.more)
	x.last, x.more = now, 0
	return false
}

// id is the same for panics of one place, whatever they say.
func (l *Log) id(value any, stack []byte) uint64 {
	var h maphash.Hash
	h.SetSeed(l.seed)
	fmt.Fprintf(&h, "%T", value)
	for _, f := range frames(stack, 6) {
		h.WriteString(f)
	}
	return h.Sum64()
}

func (l *Log) write(text string, more int) {
	if l.dir == "" {
		return
	}
	if more > 0 {
		text += fmt.Sprintf("(%d more like the last one of this place)\n", more)
	}
	file := l.file()
	l.failed = true
	if os.MkdirAll(l.dir, 0o700) != nil {
		return
	}
	if fi, err := os.Stat(file); err == nil && fi.Size() > maxFile {
		_ = os.Rename(file, filepath.Join(l.dir, "bugs.old.log"))
	}
	f, err := open(file, os.O_APPEND)
	if err != nil {
		return
	}
	defer f.Close()
	_, err = f.WriteString(text + "\n")
	l.failed = err != nil
}

// Text is a panic in full, for the log and to copy.
func Text(version, part string, value any, stack []byte, at time.Time) string {
	if len(stack) > maxStack {
		stack = append(bytes.Clone(stack[:maxStack]), "\n…"...)
	}
	return fmt.Sprintf("%s  %s\nagentyard %s, %s/%s, %s\n%s\n\n%s\n", at.Format("2006-01-02 15:04:05 -0700"), part,
		version, runtime.GOOS, runtime.GOARCH, runtime.Version(), crash.Line(value), bytes.TrimSpace(stack))
}

// Fatal has Go's runtime write to crash.log what ends the app, and moves
// what's there from the last time into the log: it returns that, "" for
// none. Call it once, as the app is ready (MyGo sets its own before).
func (l *Log) Fatal() string {
	if l.dir == "" {
		return ""
	}
	file := filepath.Join(l.dir, "crash.log")
	last := ""
	if fi, err := os.Lstat(file); err != nil || !fi.Mode().IsRegular() {
		// none
	} else if f, err := os.Open(file); err == nil {
		b, _ := io.ReadAll(io.LimitReader(f, maxCrash))
		f.Close()
		if last = crash.Plain(strings.TrimSpace(string(b))); last != "" {
			l.mu.Lock()
			l.write(fmt.Sprintf("%s  ended the app the last time\n%s\n", l.now().Format("2006-01-02 15:04:05 -0700"), last), 0)
			l.mu.Unlock()
		}
	}
	if os.MkdirAll(l.dir, 0o700) != nil {
		return last
	}
	f, err := open(file, os.O_TRUNC)
	if err != nil {
		return last
	}
	defer f.Close() // the runtime has its own
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	return last
}

// frames are the first n functions of a stack that aren't the runtime's or
// what caught the panic, the one that panicked first.
func frames(stack []byte, n int) []string {
	s := string(stack)
	// What's above the last "panic(" is the catching.
	if i := strings.LastIndex(s, "\npanic("); i >= 0 {
		s = s[i+1:]
	}
	var out []string
	lines := strings.Split(s, "\n")
	for i := 0; i+1 < len(lines) && len(out) < n; i++ {
		if strings.HasPrefix(lines[i], "\t") || !strings.HasPrefix(lines[i+1], "\t") {
			continue
		}
		if fn := lines[i]; !strings.HasPrefix(fn, "runtime.") && !strings.HasPrefix(fn, "panic(") {
			if j := strings.LastIndex(fn, "("); j > 0 { // its arguments
				fn = fn[:j]
			}
			out = append(out, fn)
		}
	}
	return out
}

// parts name the packages of the app, for "… hit a bug".
var parts = map[string]string{
	"activity": "The activity view", "add": "Adding an agent", "agent": "The agent's page", "canvas": "The canvas",
	"changes": "The changes view", "code": "The editor", "editor": "The editor", "home": "The agents view", "launcher": "The launcher",
	"machines": "The machines view", "messages": "Messages", "peers": "The peers view", "settings": "Settings", "shell": "The window",
	"switcher": "The list of agents", "palette": "The palette", "system": "A dialog", "term": "The terminal", "web": "The canvas", "core": "The app's work in the background",
	"rexattach": "The terminal", "terminal": "The terminal",
}

// Part is what people call a feature (its Name, a package of desktop/ui).
func Part(name string) string {
	if p := parts[name]; p != "" {
		return p
	}
	return "The app"
}

// PartOf is the part of the app a stack is in, for people.
func PartOf(stack []byte) string {
	for _, f := range frames(stack, 60) {
		dir, _, _ := strings.Cut(f[strings.LastIndex(f, "/")+1:], ".")
		switch dir { // drawing for others
		case "app", "kit", "forms", "ui", "reactive", "caught", "crash":
			continue
		}
		if name := parts[dir]; name != "" && (strings.Contains(f, "agentyard/") || dir == "terminal") {
			return name
		}
	}
	return "The app"
}
