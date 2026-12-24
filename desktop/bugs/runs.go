package bugs

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxRuns is how much of runs.log is kept.
const maxRuns = 16 << 10

const began = "started"

// Began notes in runs.log that the app started, and what the last run left
// out: one that ended without a word was killed, or lost its power, or a
// crash, which bugs.log has. Call it after Fatal, whose word crashed is.
func (l *Log) Began(crashed bool) {
	if l.dir == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var b []byte
	if fi, err := os.Lstat(l.runs()); err == nil && fi.Mode().IsRegular() { // open replaces another kind
		b, _ = os.ReadFile(l.runs())
	}
	if len(b) > maxRuns {
		b = b[len(b)-maxRuns/2:]
		b = b[bytes.IndexByte(b, '\n')+1:]
		_ = os.WriteFile(l.runs(), b, 0o600)
	}
	last := string(bytes.TrimSpace(b))
	last = last[strings.LastIndexByte(last, '\n')+1:]
	if strings.Contains(last, "  "+began+" ") {
		how := "the last run ended without a word: it was killed, or the computer went off"
		if crashed {
			how = "the last run crashed: see bugs.log"
		}
		l.run(how)
	}
	l.run(fmt.Sprintf("%s %s, process %d", began, l.version, os.Getpid()))
}

// Ended notes how the app ends, in order: the first word counts.
func (l *Log) Ended(how string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dir == "" || l.ended {
		return
	}
	l.ended = true
	l.run("ended: " + how)
}

func (l *Log) runs() string { return filepath.Join(l.dir, "runs.log") }

func (l *Log) run(what string) {
	if os.MkdirAll(l.dir, 0o700) != nil {
		return
	}
	f, err := open(l.runs(), os.O_APPEND)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(l.now().Format(time.DateTime+" -0700") + "  " + what + "\n")
}
