package daemon

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
)

var t0 = time.Date(2026, 12, 17, 18, 35, 1, 250e6, time.UTC)

func event() progress.Event {
	return progress.Event{Time: t0, Agent: "tessera", Op: progress.OpUp, Step: progress.StepVM, Status: progress.OK,
		Msg: "created tessera-agent (new)", Elapsed: 600 * time.Millisecond, Detail: map[string]any{"action": "created"}}
}

// A log file gets JSON Lines: one object per record, events with their
// fields as attributes.
func TestJSON(t *testing.T) {
	var buf bytes.Buffer
	l := newLogger(&buf, logOptions{})
	l.Info("running", "pid", 42)
	progress.LogEvent(l, event())
	l.Debug("hidden")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines:\n%s", buf.String())
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &m); err != nil {
		t.Fatal(err)
	}
	if m["msg"] != "created tessera-agent (new)" || m["agent"] != "tessera" || m["step"] != "vm" || m["status"] != "ok" || m["op"] != "up" ||
		m["elapsed_ms"] != 600.0 || m["detail"].(map[string]any)["action"] != "created" || m["time"] != "2026-12-17T18:35:01.25Z" {
		t.Errorf("event record: %s", lines[1])
	}
}

// A terminal gets readable lines, coloured unless asked not to.
func TestText(t *testing.T) {
	var buf bytes.Buffer
	l := newLogger(&buf, logOptions{TTY: true})
	progress.LogEvent(l, event())
	l.With("agent", "tessera").Warn("notice: run claude", "until", "15:04")
	ts := t0.Local().Format("15:04:05.000")
	want := ts + " ✓ tessera vm  created tessera-agent (new)  0.6s  detail={\"action\":\"created\"}\n"
	if got := strings.SplitAfter(buf.String(), "\n")[0]; got != want {
		t.Errorf("event line:\n%q\nwant\n%q", got, want)
	}
	if second := strings.SplitAfter(buf.String(), "\n")[1]; !strings.Contains(second, " WARN  tessera: notice: run claude  until=15:04\n") {
		t.Errorf("warn line: %q", second)
	}
	if strings.Contains(buf.String(), "\x1b[") {
		t.Error("colour without Color")
	}
	buf.Reset()
	l = newLogger(&buf, logOptions{TTY: true, Color: true, Level: slog.LevelDebug})
	progress.LogEvent(l, event())
	if !strings.Contains(buf.String(), "\x1b[32m✓\x1b[0m \x1b[1mtessera\x1b[0m \x1b[36mvm\x1b[0m") {
		t.Errorf("coloured: %q", buf.String())
	}
}

func TestParseLevel(t *testing.T) {
	if parseLogLevel("debug") != slog.LevelDebug || parseLogLevel("") != slog.LevelInfo || parseLogLevel("nonsense") != slog.LevelInfo || parseLogLevel("WARN") != slog.LevelWarn {
		t.Error("ParseLevel")
	}
}
