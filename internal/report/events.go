package report

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// Event is a step of the daemon's, or a warning of its, from its log.
type Event struct {
	Time   time.Time         `json:"time"`
	Level  string            `json:"level,omitempty"` // WARN or ERROR
	Agent  string            `json:"agent,omitempty"`
	Op     string            `json:"op,omitempty"`
	Step   string            `json:"step,omitempty"`
	Status string            `json:"status,omitempty"`
	MS     int64             `json:"ms,omitempty"`
	Msg    string            `json:"msg,omitempty"`
	Detail map[string]string `json:"detail,omitempty"`
	Times  int               `json:"times,omitempty"` // so many like it, this the last
}

func (e *Event) failed() bool { return e.Status == "fail" || e.Level != "" }

// maxLog is how much of the daemon's log is read, from its end.
const maxLog = 2 << 20

// Log is the end of the daemon's log, read but not scrubbed.
type Log struct {
	lines []line
	crash string // what ended a daemon, as Go's runtime wrote it
	at    time.Time
}

type line struct {
	Event
	fields map[string]any
}

// ReadLog reads the end of the daemon's log. One that can't be read is empty.
func ReadLog(file string) *Log {
	f, err := os.Open(file)
	if err != nil {
		return &Log{}
	}
	defer f.Close()
	cut := false
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return &Log{}
	} else if fi.Size() > maxLog {
		_, _ = f.Seek(-maxLog, io.SeekEnd)
		cut = true
	}
	b, _ := io.ReadAll(io.LimitReader(f, maxLog))
	if cut {
		_, b, _ = bytes.Cut(b, []byte("\n"))
	}
	return ParseLog(b)
}

// ParseLog is ReadLog of what a log holds.
func ParseLog(b []byte) *Log {
	l := &Log{}
	var last time.Time
	for len(b) > 0 {
		var raw []byte
		rest := b
		raw, b, _ = bytes.Cut(b, []byte("\n"))
		raw = bytes.TrimSpace(raw)
		if !bytes.HasPrefix(raw, []byte("{")) {
			// Not the logger's: a daemon that ended with a bug.
			if bytes.HasPrefix(raw, []byte("panic: ")) || bytes.HasPrefix(raw, []byte("fatal error: ")) {
				if i := bytes.Index(rest, []byte("\n{\"time\":")); i >= 0 {
					rest, b = rest[:i], rest[i+1:]
				} else {
					b = nil
				}
				l.crash, l.at = string(rest[:min(len(rest), 64<<10)]), last
			}
			continue
		}
		var x line
		if json.Unmarshal(raw, &x.fields) != nil {
			continue
		}
		str := func(k string) string { v, _ := x.fields[k].(string); return v }
		x.Time, _ = time.Parse(time.RFC3339Nano, str("time"))
		x.Agent, x.Op, x.Step, x.Status, x.Msg = str("agent"), str("op"), str("step"), str("status"), str("msg")
		if v := str("level"); v == "WARN" || v == "ERROR" {
			x.Level = v
		}
		if ms, ok := x.fields["elapsed_ms"].(float64); ok {
			x.MS = int64(ms)
		}
		last = x.Time
		l.lines = append(l.lines, x)
	}
	return l
}

// Names are the agents and machines in it, some of which may be gone since.
func (l *Log) Names() (agents, machines []string) {
	as, ms := map[string]bool{}, map[string]bool{}
	for _, x := range l.lines {
		add := func(m map[string]bool, v any) {
			switch v := v.(type) {
			case string:
				if v != "" && len(v) < 200 && !strings.ContainsAny(v, " /\\\n") {
					m[v] = true
				}
			case []any:
				for _, v := range v {
					if v, ok := v.(string); ok && v != "" && !strings.ContainsAny(v, " /\\\n") {
						m[v] = true
					}
				}
			}
		}
		if x.Agent != "setup" {
			add(as, x.Agent)
		}
		if x.Op == "" {
			for _, k := range []string{"added", "removed", "stale", "agents"} {
				add(as, x.fields[k])
			}
			if strings.HasPrefix(x.Msg, "link") || strings.HasPrefix(x.Msg, "forwarded") {
				add(ms, x.fields["host"])
				add(ms, x.fields["self"])
			}
			if hosts, ok := strings.CutPrefix(x.Msg, "links: "); ok && !strings.Contains(hosts, " to ") {
				for h := range strings.SplitSeq(hosts, ", ") {
					add(ms, h)
				}
			}
			continue
		}
		detail, _ := x.fields["detail"].(map[string]any)
		if x.Op == "task" {
			for _, k := range []string{"from", "to"} {
				if v, _ := detail[k].(string); v != "user" && v != "you" {
					add(as, v)
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(as)), slices.Sorted(maps.Keys(ms))
}

// facts are the details that are agentyard's own words: the others name
// folders, addresses, accounts, or what somebody wrote.
var facts = map[string]bool{"error": true, "cause": true, "after": true, "queued": true, "reason": true, "state": true, "kind": true, "isolation": true, "harness": true,
	"version": true, "attempt": true, "code": true, "hint": true, "late": true, "limit": true, "layer": true, "retry_in_ms": true, "direction": true}

// most is how many events a report has, and more how many when asked for all.
const (
	most = 30
	more = 300
)

// events are the last n that may matter, oldest first, scrubbed: those of one
// agent and of none, unless agent is "".
func (l *Log) events(s *Scrubber, agent string, n int) []Event {
	var out []Event
	seen := map[string]int{} // warnings that repeat, by their words: their place in out
	for i := len(l.lines) - 1; i >= 0 && len(out) < n; i-- {
		x := l.lines[i]
		e := x.Event
		switch {
		case agent != "" && e.Agent != "" && e.Agent != agent:
			continue
		case e.Op == "" && e.Level == "" && !strings.HasPrefix(e.Msg, "running") && !strings.HasPrefix(e.Msg, "shutting down") && !strings.HasSuffix(e.Msg, " requested"):
			continue // other machines, sign-ins
		case e.Op == "ports", e.Op == "state" && e.Agent != agent:
			continue
		}
		detail := x.fields
		if e.Op != "" {
			detail, _ = x.fields["detail"].(map[string]any)
		}
		switch e.Op {
		case "browser", "canvas", "connector", "git", "result": // pages, words and files
			e.Msg, detail = "", nil
		case "task":
			if e.Status != "fail" { // what's asked
				e.Msg, detail = "", nil
			}
		}
		e.Time = e.Time.UTC().Truncate(time.Millisecond)
		e.Agent = s.Agent(e.Agent)
		e.Msg = cut(s.Text(e.Msg), 400)
		for k, v := range detail {
			if !facts[k] || e.Op != "" && !e.failed() {
				continue
			}
			var t string
			switch v := v.(type) {
			case string:
				t = cut(s.Text(v), 400)
			case float64, bool:
				b, _ := json.Marshal(v)
				t = string(b)
			}
			if t != "" && t != e.Msg {
				if e.Detail == nil {
					e.Detail = map[string]string{}
				}
				e.Detail[k] = t
			}
		}
		if e.Op == "" && e.Level != "" {
			key := digits.ReplaceAllString(e.Msg+e.Detail["error"]+e.Detail["cause"], "0")
			if at, ok := seen[key]; ok {
				out[at].Times = max(out[at].Times, 1) + 1
				continue
			}
			seen[key] = len(out)
		}
		out = append(out, e)
	}
	slices.Reverse(out)
	return out
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
