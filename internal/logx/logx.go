// Package logx makes the daemon's structured logger (log/slog): JSON Lines
// when the log is a file (agentyardd.log, for jq and tools), and readable
// text, coloured unless NO_COLOR, when `agentyard daemon` runs on a
// terminal.
package logx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
)

// EnvLevel sets the level: debug, info (default), warn or error.
const EnvLevel = "AGENTYARD_LOG_LEVEL"

// Options say how to log.
type Options struct {
	TTY   bool // text for people instead of JSON
	Color bool // ANSI colour (TTY only)
	Level slog.Level
}

// ParseLevel reads a level name; "" and unknown names are info.
func ParseLevel(s string) slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(strings.TrimSpace(s))); err != nil {
		return slog.LevelInfo
	}
	return l
}

// New returns a logger writing to w.
func New(w io.Writer, o Options) *slog.Logger {
	if !o.TTY {
		return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: o.Level}))
	}
	return slog.New(&textHandler{w: w, color: o.Color, level: o.Level, mu: &sync.Mutex{}})
}

// textHandler prints "15:04:05.000 INFO  msg  key=value …"; a progress
// event (it has agent, step and status) prints as
// "15:04:05.000 ✓ agent step  msg  1.2s  detail".
type textHandler struct {
	w     io.Writer
	color bool
	level slog.Level
	attrs []slog.Attr
	group string
	mu    *sync.Mutex
}

func (h *textHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *textHandler) WithAttrs(as []slog.Attr) slog.Handler {
	c := *h
	c.attrs = append(slices.Clone(h.attrs), as...)
	return &c
}

func (h *textHandler) WithGroup(name string) slog.Handler {
	c := *h
	c.group = name
	return &c
}

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	cyan   = "\x1b[36m"
)

func (h *textHandler) paint(style, s string) string {
	if !h.color || s == "" || style == "" {
		return s
	}
	return style + s + reset
}

func (h *textHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := slices.Clone(h.attrs)
	r.Attrs(func(a slog.Attr) bool { attrs = append(attrs, a); return true })
	get := func(k string) (string, bool) {
		for _, a := range attrs {
			if a.Key == k {
				return a.Value.String(), true
			}
		}
		return "", false
	}
	var b strings.Builder
	b.WriteString(h.paint(dim, r.Time.Local().Format("15:04:05.000")) + " ")
	agent, hasAgent := get("agent")
	step, hasStep := get("step")
	status, hasStatus := get("status")
	used := map[string]bool{}
	if hasAgent && hasStep && hasStatus {
		mark, style := "·", dim
		switch status {
		case "start":
			mark, style = "→", cyan
		case "ok":
			mark, style = "✓", green
		case "fail":
			mark, style = "✗", red
		case "skip":
			mark = "–"
		}
		b.WriteString(h.paint(style, mark) + " " + h.paint(bold, agent) + " " + h.paint(cyan, step) + "  ")
		msg := r.Message
		if status == "fail" {
			msg = h.paint(red, msg)
		}
		b.WriteString(msg)
		if ms, ok := get("elapsed_ms"); ok {
			var n int64
			fmt.Sscan(ms, &n)
			b.WriteString("  " + h.paint(dim, dur(time.Duration(n)*time.Millisecond)))
		}
		for _, k := range []string{"agent", "step", "status", "elapsed_ms", "op"} {
			used[k] = true
		}
	} else {
		lv := r.Level.String()
		style := ""
		switch {
		case r.Level >= slog.LevelError:
			style = red
		case r.Level >= slog.LevelWarn:
			style = yellow
		case r.Level < slog.LevelInfo:
			style = dim
		}
		b.WriteString(h.paint(style, fmt.Sprintf("%-5s", lv)) + " ")
		if hasAgent {
			b.WriteString(h.paint(bold, agent) + ": ")
			used["agent"] = true
		}
		b.WriteString(r.Message)
	}
	var rest []string
	for _, a := range attrs {
		if used[a.Key] {
			continue
		}
		rest = append(rest, a.Key+"="+value(a.Value))
	}
	if len(rest) > 0 {
		b.WriteString("  " + h.paint(dim, strings.Join(rest, " ")))
	}
	b.WriteString("\n")
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.w, b.String())
	return err
}

func value(v slog.Value) string {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindString:
		s := v.String()
		if strings.ContainsAny(s, " \t\"=") {
			return fmt.Sprintf("%q", s)
		}
		return s
	case slog.KindAny:
		if b, err := json.Marshal(v.Any()); err == nil {
			return string(b)
		}
	}
	return v.String()
}

func dur(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}
