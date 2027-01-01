// Package report makes a problem with agentyard into a GitHub issue that a
// person can check before it's sent, and that a coding agent can work from:
// its parts are always the same ones, the exact source is named, the stack
// has places in the repository, and what's for machines is one block of JSON.
// docs/reports.md says how to read one.
//
// Nothing here sends anything. The user's names, folders, addresses and keys
// are taken out first (Scrubber), and what's left is shown to them.
package report

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
)

// Format is the version of a report's form: a new one is for what readers of
// the old would take wrong, not for what's added.
const Format = 1

const (
	repo  = "https://github.com/guptap504/agentyard"
	guide = repo + "/blob/main/docs/reports.md"
)

// New is where a new issue is written.
const New = repo + "/issues/new"

// Env is where it happened.
type Env struct {
	Version  string `json:"version"`            // agentyard's
	Commit   string `json:"commit,omitempty"`   // the source it was built from
	Modified bool   `json:"modified,omitempty"` // with changes that aren't in it
	From     string `json:"from"`               // app, or cli
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	System   string `json:"system,omitempty"` // the OS's version
	Go       string `json:"go"`
	Daemon   string `json:"daemon"` // running, stopped, or older or newer than this
	Agents   int    `json:"agents"`
	Machines int    `json:"machines"` // others that are linked to
	Links    int    `json:"links_up"`
	// Tools are the harnesses and what else agents run on, by their id: the
	// version, and what's said of it.
	Tools map[string]string `json:"tools,omitempty"`
}

// Build fills in what a program knows of itself.
func Build(version, from string) Env {
	e := Env{Version: version, From: from, OS: runtime.GOOS, Arch: runtime.GOARCH, Go: runtime.Version()}
	if b, ok := debug.ReadBuildInfo(); ok {
		for _, x := range b.Settings {
			switch x.Key {
			case "vcs.revision":
				e.Commit = x.Value
			case "vcs.modified":
				e.Modified = x.Value == "true"
			}
		}
	}
	return e
}

// Agent is the one it's about.
type Agent struct {
	Address     string `json:"-"`
	Name        string `json:"name"` // its number
	Kind        string `json:"kind,omitempty"`
	Harness     string `json:"harness,omitempty"`
	Version     string `json:"harness_version,omitempty"`
	Isolation   string `json:"isolation,omitempty"`
	Lifecycle   string `json:"lifecycle,omitempty"`
	Remote      bool   `json:"remote"`
	State       string `json:"state,omitempty"`
	StateReason string `json:"state_reason,omitempty"`
	StartError  string `json:"start_error,omitempty"`
}

// Problem is an error that agentyard ran into.
type Problem struct {
	Part   string // "The editor"
	Error  string // one line
	Frames []crash.Frame
}

// Panicked is the Problem of a panic.
func Panicked(part string, value any, stack []byte) *Problem {
	return &Problem{Part: part, Error: crash.Line(value), Frames: crash.Frames(stack, 20)}
}

var fault = regexp.MustCompile(`(?m)^(?:panic|fatal error|SIG[A-Z]+|runtime error|unexpected fault address)\b[^\n]*`)

// Crashed is the Problem of what ended a program, as Go's runtime wrote it.
func Crashed(part, trace string) *Problem {
	line := fault.FindString(trace)
	if line == "" {
		line, _, _ = strings.Cut(strings.TrimSpace(trace), "\n")
	}
	return &Problem{Part: part, Error: crash.Line(line), Frames: crash.Frames([]byte(trace), 20)}
}

// Facts are what agentyard knows, before the user says anything.
type Facts struct {
	Env    Env
	Agents []Agent
	Log    *Log
	Scrub  *Scrubber
	Now    time.Time

	mu     sync.Mutex
	events map[string][]Event // read once: a report is made at every key
}

func (f *Facts) lately(agent string, n int) []Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprint(n, " ", agent)
	if _, ok := f.events[key]; !ok {
		if f.events == nil {
			f.events = map[string][]Event{}
		}
		f.events[key] = f.Log.events(f.Scrub, agent, n)
	}
	return f.events[key]
}

// recent is how long ago a daemon's crash still is what a report is about.
const recent = 24 * time.Hour

// Words are the user's.
type Words struct {
	Happened, Expected, Steps string
	Agent                     string // the address of the one it's about; "" none
	Problem                   *Problem
	// NoEvents leaves out what the daemon did before, AllEvents has more.
	NoEvents, AllEvents bool
}

// Report is what's shown, and filed.
type Report struct {
	Title                     string
	Happened, Expected, Steps string
	Part, Error               string
	Frames                    []crash.Frame
	Events                    []Event
	Block                     Block
}

// Block is the part for machines.
type Block struct {
	Report int       `json:"agentyard_report"`
	Guide  string    `json:"guide"`
	Made   time.Time `json:"made"`
	Env
	// Fingerprint is the same for the same bug, whoever has it; "" when
	// there's no error to tell by.
	Fingerprint string `json:"fingerprint,omitempty"`
	Part        string `json:"part,omitempty"`
	At          string `json:"at,omitempty"` // the first place in the source
	Agent       *Agent `json:"agent,omitempty"`
	// Cut are the parts that the whole report has more of.
	Cut []string `json:"cut,omitempty"`
}

// Make is the report of what the user said.
func (f *Facts) Make(w Words) *Report {
	s := f.Scrub
	r := &Report{Happened: cut(s.Own(strings.TrimSpace(w.Happened)), 15000), Expected: cut(s.Own(strings.TrimSpace(w.Expected)), 15000), Steps: cut(s.Own(strings.TrimSpace(w.Steps)), 15000)}
	r.Block = Block{Report: Format, Guide: guide, Made: f.Now.UTC().Truncate(time.Second), Env: f.Env}
	for _, a := range f.Agents {
		if a.Address == w.Agent && w.Agent != "" {
			a.Name, a.StartError = s.Agent(a.Address), cut(s.Text(a.StartError), 1000)
			r.Block.Agent = &a
		}
	}
	p := w.Problem
	if p == nil && f.Log.crash != "" && f.Now.Sub(f.Log.at) < recent {
		p = Crashed("The daemon", f.Log.crash)
	}
	switch {
	case p != nil:
		r.Part, r.Error, r.Frames = p.Part, s.Text(p.Error), p.Frames
	case r.Block.Agent != nil && r.Block.Agent.StartError != "":
		r.Part, r.Error = "Starting an agent", r.Block.Agent.StartError
	}
	for _, x := range r.Frames {
		if x.At != "" {
			r.Block.At = x.At
			break
		}
	}
	r.Block.Part = r.Part
	if !w.NoEvents {
		n := most
		if w.AllEvents {
			n = more
		}
		r.Events = f.lately(w.Agent, n)
	}
	r.Block.Fingerprint = fingerprint(r)
	r.Title = title(r)
	return r
}

var (
	digits = regexp.MustCompile(`\d+`)
	quoted = regexp.MustCompile(`"[^"]*"|'[^']*'|\[[a-z]+(?: folder)?\]|(?:agent|machine)-(?:\d+|\?)`)
)

// fingerprint tells a bug by the functions it went through, not their lines,
// which every version moves; without a stack, by the words of the error.
func fingerprint(r *Report) string {
	h := sha256.New()
	switch {
	case len(r.Frames) > 0:
		for _, x := range r.Frames[:min(5, len(r.Frames))] {
			fmt.Fprintln(h, x.Func)
		}
	case r.Error != "":
		fmt.Fprintln(h, digits.ReplaceAllString(quoted.ReplaceAllString(r.Error, ""), "0"))
	default:
		return ""
	}
	return "ay-" + hex.EncodeToString(h.Sum(nil))[:12]
}

func title(r *Report) string {
	first, _, _ := strings.Cut(r.Happened, "\n")
	t := strings.TrimSpace(strings.TrimLeft(first, "#>*- "))
	if t == "" && r.Error != "" {
		t = cmp.Or(r.Part, "agentyard") + ": " + r.Error
	}
	return cut(cmp.Or(t, "A problem with agentyard"), 100)
}

// Markdown is the issue.
func (r *Report) Markdown() string {
	var b strings.Builder
	part := func(name, text string) {
		if text != "" {
			fmt.Fprintf(&b, "### %s\n\n%s\n\n", name, text)
		}
	}
	part("What happened", cmp.Or(r.Happened, "_Not said._"))
	part("What I expected", r.Expected)
	part("Steps to reproduce", r.Steps)
	if r.Error != "" {
		var t strings.Builder
		t.WriteString(r.Error)
		for _, x := range r.Frames {
			t.WriteString("\n  " + cmp.Or(x.At, "-") + "  " + short(x.Func))
		}
		part("Error", cmp.Or(r.Part, "agentyard")+":\n\n"+fence("text", t.String()))
	}
	if len(r.Events) > 0 {
		var t strings.Builder
		for _, e := range r.Events {
			t.Write(line1(e))
			t.WriteByte('\n')
		}
		part("What agentyard did before", fence("jsonl", strings.TrimSpace(t.String())))
	}
	j, _ := json.MarshalIndent(r.Block, "", "  ")
	part("Environment", fence("json agentyard-report", string(j)))
	return strings.TrimSpace(b.String()) + "\n"
}

func line1(v any) []byte {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(v)
	return []byte(strings.TrimSpace(b.String()))
}

// short is a function without where its package is: At says.
func short(fn string) string { return fn[strings.LastIndex(fn, "/")+1:] }

// fence is a code block that nothing in text ends.
func fence(lang, text string) string {
	bar := "```"
	for strings.Contains(text, bar) {
		bar += "`"
	}
	return bar + lang + "\n" + text + "\n" + bar
}

// Limits of an address. GitHub sends who isn't signed in to do so first, with
// the address in that one's, escaped once more: from about 7700 bytes of that
// on it forgets it without a word, and the report is gone (measured
// 2026-12-30; signed in, 8192 as it is). Windows cuts an address it's to open
// at 2083, as quietly.
const (
	maxEscaped    = 7000
	maxURLWindows = 2000
)

func fits(address, goos string) bool {
	return len(url.QueryEscape(address)) <= maxEscaped && (goos != "windows" || len(address) <= maxURLWindows)
}

// maxBody is what GitHub takes in an issue.
const maxBody = 65000

// Fit is how much of a report its address holds.
type Fit int

const (
	Whole   Fit = iota
	Shorter     // a report still, that says what was cut
	Paste       // only a word on where to paste it
)

// URL opens GitHub's form for a new issue with the report in it, or as much
// of it as an address on goos holds; the user sends it from there. It sets no
// label: GitHub shows a page that isn't there to those who may not.
func (r *Report) URL(goos string) (string, Fit) {
	x := *r
	address := ""
	made := func() bool {
		address = New + "?" + url.Values{"title": {x.Title}, "body": {x.Markdown()}}.Encode()
		return fits(address, goos)
	}
	if made() {
		return address, Whole
	}
	if goos == "windows" { // what's left would say too little
		return paste(x.Title)
	}
	mark := func(what string) {
		if !slices.Contains(x.Block.Cut, what) {
			x.Block.Cut = append(slices.Clone(x.Block.Cut), what)
		}
	}
	// The events first, the oldest first, but for those that failed.
	x.Events = slices.Clone(x.Events)
	for len(x.Events) > 0 {
		mark("events")
		i := slices.IndexFunc(x.Events[:max(0, len(x.Events)-5)], func(e Event) bool { return !e.failed() })
		x.Events = slices.Delete(x.Events, max(i, 0), max(i, 0)+1)
		if made() {
			return address, Shorter
		}
	}
	for len(x.Frames) > 5 {
		mark("stack")
		x.Frames = x.Frames[:len(x.Frames)-1]
		if made() {
			return address, Shorter
		}
	}
	return paste(x.Title) // the user wrote a lot: none of it is to go
}

func paste(title string) (string, Fit) {
	return New + "?" + url.Values{"title": {cut(title, 60)}, "body": {"The report is on your clipboard: paste it here, in place of this line."}}.Encode(), Paste
}

// Issue is the Markdown, short enough for an issue.
func (r *Report) Issue() string {
	x := *r
	for {
		m := x.Markdown()
		if len(m) <= maxBody || len(x.Events) == 0 {
			return cut(m, maxBody)
		}
		x.Block.Cut = []string{"events"}
		x.Events = x.Events[(len(x.Events)+9)/10:] // the oldest go
	}
}
