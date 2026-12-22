package progress

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// RenderOptions say how a Renderer prints.
type RenderOptions struct {
	JSON    bool // JSON Lines, one Event per line
	Color   bool // ANSI colour (text only)
	Quiet   bool // only each agent's final line
	Verbose bool // build output lines too
	// Time prefixes each text line with the event's clock time (for the
	// long-running `agentyard events`), in Loc (nil: local).
	Time bool
	Loc  *time.Location
	// Agents pads the agent column to the longest of these names.
	Agents []string
	// Live draws a download's ticks (Event.Tick) on one line that each
	// tick redraws (a terminal); without it text output leaves them out.
	// Width is the terminal's (0: 80), which that line stays within.
	Live  bool
	Width int
}

// Renderer prints events. Safe for concurrent use.
type Renderer struct {
	w   io.Writer
	o   RenderOptions
	mu  sync.Mutex
	pad int
	// live: a tick's line is drawn, with no newline yet; rates are the
	// downloads' speeds, by agent and step.
	live  bool
	rates map[string]*Rate
}

// NewRenderer prints events to w.
func NewRenderer(w io.Writer, o RenderOptions) *Renderer {
	r := &Renderer{w: w, o: o}
	for _, a := range o.Agents {
		r.pad = max(r.pad, len(a))
	}
	return r
}

// Shown reports whether e would print under these options.
func (r *Renderer) Shown(e Event) bool {
	if e.Verbose() && !r.o.Verbose {
		return false
	}
	if e.Tick() && !r.o.JSON && (!r.o.Live || r.o.Quiet) {
		return false
	}
	if r.o.Quiet {
		return e.Final() || e.Step == StepReady || e.Step == StepOpen
	}
	return true
}

// Event prints e (if Shown).
func (r *Renderer) Event(e Event) {
	if !r.Shown(e) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.o.JSON {
		b, err := json.Marshal(e)
		if err != nil {
			return
		}
		r.w.Write(append(b, '\n'))
		return
	}
	r.pad = max(r.pad, len(e.Agent))
	if r.live {
		io.WriteString(r.w, "\r\x1b[K") // the tick's line gives way
		r.live = false
	}
	if e.Tick() {
		io.WriteString(r.w, r.tick(e))
		r.live = true
		return
	}
	delete(r.rates, e.Agent+"\x00"+e.Step)
	io.WriteString(r.w, r.text(e))
}

// tick is a download's line, for a terminal: no newline, as wide as the
// terminal at most.
func (r *Renderer) tick(e Event) string {
	if r.rates == nil {
		r.rates = map[string]*Rate{}
	}
	k := e.Agent + "\x00" + e.Step
	rt := r.rates[k]
	if rt == nil {
		rt = &Rate{}
		r.rates[k] = rt
	}
	rate := rt.Add(e.Time, e.Bytes.Done)
	bar := ""
	if pct, ok := e.Bytes.Percent(); ok {
		bar = fmt.Sprintf("%3d%% ", pct)
	}
	line := fmt.Sprintf("%-*s  %s %-8s  %s%s — %s", r.pad, e.Agent, Marker(Start), column(e.Step), bar, e.Msg, BytesLine(*e.Bytes, rate))
	width := r.o.Width
	if width <= 0 {
		width = 80
	}
	if rs := []rune(line); len(rs) > width-1 {
		line = string(rs[:width-2]) + "…"
	}
	return line
}

// ANSI styles.
const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	cyan   = "\x1b[36m"
)

func (r *Renderer) paint(style, s string) string {
	if !r.o.Color || s == "" || style == "" {
		return s
	}
	return style + s + reset
}

// Marker is a status's one-character marker.
func Marker(st Status) string {
	switch st {
	case Start:
		return "→"
	case OK:
		return "✓"
	case Fail:
		return "✗"
	case Skip:
		return "–"
	case Warn:
		return "!"
	}
	return "·"
}

func markerStyle(st Status) string {
	switch st {
	case Start:
		return cyan
	case OK:
		return green
	case Fail:
		return red
	case Warn:
		return yellow
	}
	return dim
}

// text is one event as lines: "agent  ✓ step      msg  1.2s", sub-steps
// indented under their step, a fail's hint on a line of its own.
func (r *Renderer) text(e Event) string {
	var b strings.Builder
	prefix := ""
	if r.o.Time {
		loc := r.o.Loc
		if loc == nil {
			loc = time.Local
		}
		prefix = r.paint(dim, e.Time.In(loc).Format("15:04:05")) + " "
	}
	agent := fmt.Sprintf("%-*s", r.pad, e.Agent)
	b.WriteString(prefix + r.paint(bold, agent) + "  ")
	mark := r.paint(markerStyle(e.Status), Marker(e.Status))
	msg := e.Msg
	if full := e.Str(DetailFull); full != "" && r.o.Verbose {
		msg = full
	}
	switch e.Step {
	case StepTemplateStep, StepTemplateOutput:
		b.WriteString("    " + mark + " ")
		if e.Step == StepTemplateOutput {
			msg = r.paint(dim, msg)
		}
	default:
		b.WriteString(mark + " " + r.paint(stepStyle(e.Status), fmt.Sprintf("%-8s", column(e.Step))) + "  ")
	}
	if e.Status == Fail {
		msg = r.paint(red, msg)
	}
	b.WriteString(msg)
	// A task or state line says its own times ("replied in 30s").
	if e.Elapsed > 0 && (e.Status == OK || e.Status == Fail) && e.Spawn() {
		b.WriteString("  " + r.paint(dim, Dur(e.Elapsed)))
	}
	b.WriteString("\n")
	if hint := e.Str(DetailHint); hint != "" {
		b.WriteString(prefix + strings.Repeat(" ", r.pad) + "    " + r.paint(yellow, "hint: "+hint) + "\n")
	}
	return b.String()
}

// column is a step's name in the step column: a task event's sub-step
// (task.replied) shows as "task", the message says which.
func column(step string) string {
	if strings.HasPrefix(step, "task.") {
		return "task"
	}
	return step
}

func stepStyle(st Status) string {
	if st == Fail {
		return red
	}
	return ""
}

// Short is a duration for people, in a sentence: 0.4s, 4.2s, 30s, 1m05s,
// 2h10m.
func Short(d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Round(time.Second).Seconds()))
	case d < time.Hour:
		d = d.Round(time.Second)
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	d = d.Round(time.Minute)
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// Dur is a duration for people: 0.4s, 12.3s, 1m05s.
func Dur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return d.Round(time.Minute).String()
}

// ColorEnabled is the --color decision: "always", "never", or "auto"
// (colour on a terminal, unless NO_COLOR is set or TERM is dumb).
func ColorEnabled(mode string, tty bool, getenv func(string) string) (bool, error) {
	switch mode {
	case "always":
		return true, nil
	case "never":
		return false, nil
	case "", "auto":
		return tty && getenv("NO_COLOR") == "" && getenv("TERM") != "dumb", nil
	}
	return false, fmt.Errorf("--color must be auto, always or never (got %q)", mode)
}
