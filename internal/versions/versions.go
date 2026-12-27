// Package versions keeps each harness at its newest version that works on
// this machine. The daemon asks each publisher once a day what the newest
// is, downloads it beside the one in use, and tries it with a stand-in for
// the model (Try, internal/selfcheck). What passes is what agents use from
// their next start; what fails is left alone until there's a newer one, and
// agents stay on the version they have. The version built into agentyard is
// what they use until one has passed here. A version that passed and then
// can't start for real is left the same way, once.
//
// The record is a file in the agentyard home (File), which every agentyard
// program reads at its start (Load) and only the daemon writes. No agent can
// reach it.
package versions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
)

// File is the record, in the agentyard home.
const File = "harnesses.json"

const (
	lookEvery = 24 * time.Hour
	retryIn   = time.Hour        // the network was away
	askAgain  = 10 * time.Minute // an agent was added: look again, unless it was just now
	waitFor   = 2 * time.Minute  // how long an agent's first start waits for a newer version
)

// record is what's kept of a harness.
type record struct {
	InUse  harness.Release `json:"in_use,omitzero"` // no version: the built-in one
	Before harness.Release `json:"before,omitzero"` // the last one that worked before it
	Newest harness.Release `json:"newest,omitzero"`
	Failed *Failed         `json:"failed,omitempty"`
	Worked []string        `json:"worked,omitempty"` // versions an agent started with here
	Looked time.Time       `json:"looked,omitzero"`
	Next   time.Time       `json:"next,omitzero"` // when to look again
	Note   string          `json:"note,omitempty"`
}

// Failed is a version that agents are kept off.
type Failed struct {
	Version string `json:"version"`
	// Check is the check it didn't pass ("": it passed them, and an agent
	// couldn't start with it), Why what happened.
	Check string    `json:"check,omitempty"`
	Why   string    `json:"why,omitempty"`
	At    time.Time `json:"at"`
}

// States of a harness's version.
const (
	Current  = "current"  // no newer one is known
	Checking = "checking" // looking for a newer one, or trying it
	Refused  = "failed"   // the newest didn't pass, or didn't start
	Waiting  = "waiting"  // a newer one couldn't be looked for, or tried: Note says why
)

// Status is a harness's version on a machine, for people.
type Status struct {
	Harness string    `json:"harness"`
	Label   string    `json:"label"`
	Version string    `json:"version"` // what agents use from their next start
	State   string    `json:"state"`
	Newest  string    `json:"newest,omitempty"` // when it's another
	Failed  *Failed   `json:"failed,omitempty"`
	Note    string    `json:"note,omitempty"`
	Looked  time.Time `json:"looked,omitzero"`
}

// Text says the state in a line.
func (s Status) Text() string {
	switch s.State {
	case Checking:
		if s.Newest != "" {
			return "checking " + harness.Plain(s.Newest)
		}
		return "checking"
	case Refused:
		if s.Failed.Check == "" {
			return fmt.Sprintf("%s didn't start here; agents stay on %s", harness.Plain(s.Failed.Version), harness.Plain(s.Version))
		}
		return fmt.Sprintf("%s didn't pass: %s; agents stay on %s", harness.Plain(s.Failed.Version), s.Failed.Check, harness.Plain(s.Version))
	case Waiting:
		return s.Note
	}
	if s.Looked.IsZero() {
		return "not looked for a newer one yet"
	}
	return "up to date"
}

func read(home string) map[string]*record {
	out := map[string]*record{}
	b, err := os.ReadFile(filepath.Join(home, File))
	if err != nil || json.Unmarshal(b, &out) != nil {
		return map[string]*record{}
	}
	for name, r := range out {
		if _, ok := harness.Get(name); !ok || r == nil || !r.sound() {
			delete(out, name)
		}
	}
	return out
}

// sound reports whether r's releases are ones to install.
func (r *record) sound() bool {
	for _, rel := range []harness.Release{r.InUse, r.Before, r.Newest} {
		if rel.Version != "" && rel.Check() != nil {
			return false
		}
	}
	return true
}

// Load has this process use the versions recorded in home.
func Load(home string) { load(home) }

func load(home string) map[string]*record {
	recs := read(home)
	for _, a := range harness.All() {
		in := a.Info()
		if r := recs[in.Name]; r != nil {
			r.apply(in)
		} else {
			(&record{}).apply(in)
		}
	}
	return recs
}

// Read is the Status of the harnesses in used, as recorded in home, for a
// machine whose daemon isn't running.
func Read(home string, used map[string][]string) []Status {
	return statuses(load(home), used, func(string) bool { return false })
}

// apply has this process use r's version. A built-in one that's newer (after
// an update of agentyard) is used instead, unless it's the one that failed.
func (r *record) apply(in harness.Info) {
	for _, rel := range []harness.Release{r.InUse, r.Before, r.Newest} {
		if rel.Version != "" {
			harness.Know(in.Name, rel)
		}
	}
	bad := ""
	if r.Failed != nil {
		bad = r.Failed.Version
	}
	if r.InUse.Version != "" && bad != in.Version && harness.Older(r.InUse.Version, in.Version) {
		r.InUse, r.Before = harness.Release{}, r.InUse
	}
	harness.Use(in.Name, r.InUse.Version)
	harness.Avoid(in.Name, bad)
}

// Config is what a Manager works with.
type Config struct {
	Home string
	// Agents are the harnesses this machine's agents have, each with the
	// versions its running ones run.
	Agents func() map[string][]string
	Fetch  harness.Fetch
	// Install gets a version into the home, beside the one in use, and
	// returns its program; Try tries it.
	Install func(ctx context.Context, rep *progress.Reporter, name, version string) (bin string, err error)
	Try     func(ctx context.Context, name, bin string) (Result, error)
	// Hold is why nothing can be tried now ("": it can).
	Hold func() string
	// Changed: what agents use of a harness is another version. Shown: what
	// Status says changed.
	Changed, Shown func()
	// Prune removes the versions of a harness that aren't in keep.
	Prune func(name string, keep []string)
	Log   *slog.Logger
	Now   func() time.Time
}

// Manager looks for newer versions and tries them, one at a time.
type Manager struct {
	c    Config
	wake chan struct{}

	mu    sync.Mutex
	recs  map[string]*record
	doing string          // the harness being looked at
	asked map[string]*ask // look at these now
}

// ask is a wish for a harness to be looked at now.
type ask struct {
	again bool // the version that failed too
	done  chan struct{}

	mu  sync.Mutex
	rep *progress.Reporter // the start that waits for it (nil: none)
}

func (q *ask) report() *progress.Reporter {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rep
}

func (q *ask) leave() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.rep = nil
}

// New reads home's record and uses it.
func New(c Config) *Manager {
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Manager{c: c, wake: make(chan struct{}, 1), recs: load(c.Home), asked: map[string]*ask{}}
}

// Run looks at the harnesses that are due until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	Sweep(ctx, m.c.Home)
	for name := range m.c.Agents() {
		m.prune(name)
	}
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		for ctx.Err() == nil {
			name, a := m.next()
			if name == "" {
				break
			}
			m.look(ctx, name, a)
			if ctx.Err() != nil { // stopped in the middle: the next daemon's first thing
				m.change(name, func(r *record) { r.Next = time.Time{} })
			}
			m.mu.Lock()
			m.doing = ""
			m.mu.Unlock()
			if a != nil {
				close(a.done)
			}
			m.shown()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.wake:
		}
	}
}

// Kick has Run look at what's due now: an agent was added.
func (m *Manager) Kick() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// next is the harness to look at now ("": none), what was asked for first.
func (m *Manager) next() (string, *ask) {
	used := m.c.Agents()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range harness.All() {
		name := a.Info().Name
		if q := m.asked[name]; q != nil {
			delete(m.asked, name)
			m.doing = name
			return name, q
		}
	}
	for _, a := range harness.All() {
		name := a.Info().Name
		if _, ok := used[name]; ok && !m.c.Now().Before(m.rec(name).Next) {
			m.doing = name
			return name, nil
		}
	}
	return "", nil
}

// rec is name's record. Callers hold mu.
func (m *Manager) rec(name string) *record {
	r := m.recs[name]
	if r == nil {
		r = &record{}
		m.recs[name] = r
	}
	return r
}

// change changes name's record, uses it and writes it.
func (m *Manager) change(name string, f func(r *record)) {
	a, _ := harness.Get(name)
	was := harness.VersionOf(a)
	m.mu.Lock()
	r := m.rec(name)
	f(r)
	r.apply(a.Info())
	b, err := json.MarshalIndent(m.recs, "", "  ")
	if err == nil {
		err = sys.WriteAtomic(filepath.Join(m.c.Home, File), append(b, '\n'), 0o600)
	}
	m.mu.Unlock()
	if err != nil {
		m.c.Log.Warn("couldn't write down which versions agents use", "error", err)
	}
	if harness.VersionOf(a) != was && m.c.Changed != nil {
		m.c.Changed()
	}
	m.shown()
}

func (m *Manager) shown() {
	if m.c.Shown != nil {
		m.c.Shown()
	}
}

// look asks what the newest version of name is, and tries it if it's newer
// than what agents use.
func (m *Manager) look(ctx context.Context, name string, q *ask) {
	a, _ := harness.Get(name)
	in, now := a.Info(), m.c.Now()
	if in.Newest == nil {
		m.change(name, func(r *record) { r.Next = now.Add(lookEvery) })
		return
	}
	if q == nil {
		q = &ask{}
	}
	m.shown()
	rel, err := in.Newest(ctx, m.c.Fetch)
	if err == nil {
		err = rel.Check()
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		next := lookEvery
		if _, answered := errors.AsType[*StatusError](err); !answered {
			next = retryIn
		}
		m.c.Log.Info("couldn't look for a newer "+in.Label, "error", err)
		q.report().Info(name, "couldn't look for a newer "+in.Label+": starting with "+harness.Plain(harness.VersionOf(a)), nil)
		m.change(name, func(r *record) { r.Next, r.Note = now.Add(next), "couldn't look for a newer one: "+err.Error() })
		return
	}
	use := harness.VersionOf(a)
	failed := false
	m.change(name, func(r *record) {
		// Not again before a while: a try that takes this computer down isn't
		// the first thing its next start does.
		r.Newest, r.Looked, r.Next, r.Note = rel, now, now.Add(retryIn), ""
		failed = r.Failed != nil && r.Failed.Version == rel.Version && !q.again
	})
	wait := func(next time.Duration, note string) {
		m.change(name, func(r *record) { r.Next, r.Note = now.Add(next), note })
	}
	if failed || !harness.Older(use, rel.Version) {
		wait(lookEvery, "")
		return
	}
	v := harness.Plain(rel.Version)
	if why := m.c.Hold(); why != "" {
		wait(retryIn, v+" waits: "+why)
		return
	}
	bin, err := m.c.Install(ctx, q.report(), name, rel.Version)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		m.c.Log.Warn("couldn't install "+in.Label+" "+rel.Version, "error", err)
		wait(lookEvery, "couldn't install "+v+": "+err.Error())
		return
	}
	q.report().Start(name, "trying "+in.Label+" "+v+" here, with a stand-in for the model", nil)
	res, err := m.try(ctx, name, bin)
	if ctx.Err() != nil {
		return
	}
	if err == nil && res.Failed != "" {
		// Is it the version, or this machine now? The one in use says.
		var have Result
		if bin, err = m.c.Install(ctx, q.report(), name, use); err == nil {
			have, err = m.try(ctx, name, bin)
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil && have.Failed != "" {
			err = fmt.Errorf("%s doesn't pass here now either: %s: %s", harness.Plain(use), have.Failed, have.Why)
		}
	}
	switch {
	case err != nil:
		m.c.Log.Warn("couldn't try "+in.Label+" "+rel.Version, "error", err)
		q.report().Info(name, "couldn't try "+in.Label+" "+v+": "+err.Error(), nil)
		wait(lookEvery, "couldn't try "+v+": "+err.Error())
	case res.Failed != "":
		m.c.Log.Warn(in.Label+" "+rel.Version+" didn't pass: "+res.Failed, "why", res.Why)
		q.report().Info(name, fmt.Sprintf("%s %s didn't pass: %s; agents stay on %s", in.Label, v, res.Failed, harness.Plain(use)), nil)
		m.change(name, func(r *record) {
			if r.InUse.Version == "" { // the next agentyard may have rel built in
				r.InUse = harness.BuiltIn(in)
			}
			r.Failed, r.Next = &Failed{Version: rel.Version, Check: res.Failed, Why: res.Why, At: now}, now.Add(lookEvery)
		})
	default:
		m.c.Log.Info(in.Label+" "+rel.Version+" passed its checks: agents use it from their next start", "took", res.Took)
		q.report().OK(name, in.Label+" "+v+" passed its checks here: agents use it from their next start", nil)
		m.change(name, func(r *record) {
			r.Before = r.InUse
			if r.Before.Version == "" {
				r.Before = harness.BuiltIn(in)
			}
			r.InUse, r.Failed, r.Next = rel, nil, now.Add(lookEvery)
		})
	}
	m.prune(name)
}

// try tries a program, twice if it fails: a machine that's busy may be slow.
func (m *Manager) try(ctx context.Context, name, bin string) (Result, error) {
	res, err := m.c.Try(ctx, name, bin)
	if ctx.Err() == nil && (err != nil || res.Failed != "") {
		res, err = m.c.Try(ctx, name, bin)
	}
	return res, err
}

// prune removes the versions of name that nothing uses.
func (m *Manager) prune(name string) {
	if m.c.Prune == nil {
		return
	}
	a, ok := harness.Get(name)
	if !ok {
		return
	}
	m.mu.Lock()
	keep := []string{harness.VersionOf(a), m.rec(name).Before.Version}
	m.mu.Unlock()
	m.c.Prune(name, append(keep, m.c.Agents()[name]...))
}

// Ask looks for a newer version of name now ("": of all that this machine's
// agents have), and tries it even if it failed before.
func (m *Manager) Ask(name string) error {
	names := []string{name}
	if name == "" {
		names = names[:0]
		for n := range m.c.Agents() {
			names = append(names, n)
		}
	} else if a, ok := harness.Get(name); !ok {
		return fmt.Errorf("no coding agent %q", name)
	} else {
		names[0] = a.Info().Name
	}
	for _, n := range names {
		m.ask(n, true, nil)
	}
	return nil
}

func (m *Manager) ask(name string, again bool, rep *progress.Reporter) *ask {
	m.mu.Lock()
	q := m.asked[name]
	if q == nil {
		q = &ask{done: make(chan struct{})}
		m.asked[name] = q
	}
	if rep != nil {
		q.mu.Lock()
		q.rep = rep
		q.mu.Unlock()
	}
	q.again = q.again || again
	m.mu.Unlock()
	m.Kick()
	return q
}

// First is for the first start of a new agent: it has the newest version if
// that can be had in a while, so it isn't one to restart a minute later.
func (m *Manager) First(ctx context.Context, name string, rep *progress.Reporter) {
	a, ok := harness.Get(name)
	if !ok || a.Info().Newest == nil {
		return
	}
	name = a.Info().Name
	m.mu.Lock()
	r := m.rec(name)
	now := m.c.Now()
	recent := now.Sub(r.Looked) < askAgain || r.Note != "" && now.Before(r.Next)
	m.mu.Unlock()
	if recent {
		return
	}
	rep.Info(name, "looking for the newest "+a.Info().Label, nil)
	q := m.ask(name, false, rep)
	defer q.leave()
	t := time.NewTimer(waitFor)
	defer t.Stop()
	select {
	case <-q.done:
	case <-t.C:
		rep.Info(name, "the newest "+a.Info().Label+" isn't ready yet: starting with "+harness.Plain(harness.VersionOf(a)), nil)
	case <-ctx.Done():
	}
}

// Started: an agent runs version of name.
func (m *Manager) Started(name, version string) {
	m.mu.Lock()
	known := version == "" || slices.Contains(m.rec(name).Worked, version)
	m.mu.Unlock()
	if !known {
		m.change(name, func(r *record) {
			r.Worked = append(r.Worked, version)
			r.Worked = r.Worked[max(0, len(r.Worked)-5):]
		})
	}
}

// StartFailed: an agent couldn't start with version of name, for a reason
// that may be the version's. It returns the version agents use instead from
// now on, or "": the version has worked here, or there's no other.
func (m *Manager) StartFailed(name, version, why string) string {
	a, ok := harness.Get(name)
	if !ok || version == "" {
		return ""
	}
	in := a.Info()
	m.mu.Lock()
	r, use := m.rec(name), harness.VersionOf(a)
	to := r.Before
	if harness.Plain(version) != harness.Plain(use) {
		to = harness.Release{Version: use} // the user's own newer one: agentyard's is there
	} else if to.Version == "" && r.InUse.Version != "" {
		to = harness.BuiltIn(in)
	}
	no := slices.Contains(r.Worked, version) || harness.Avoided(name, version) || to.Version == "" || harness.Plain(to.Version) == harness.Plain(version) ||
		harness.Avoided(name, to.Version)
	m.mu.Unlock()
	if no {
		return ""
	}
	m.c.Log.Warn(in.Label+" "+version+" doesn't start here: agents go back to "+to.Version, "why", why)
	m.change(name, func(r *record) {
		full := version
		if harness.Plain(version) == harness.Plain(use) {
			full = use
			r.InUse, r.Before = to, harness.Release{}
		}
		r.Failed = &Failed{Version: full, Why: why, At: m.c.Now()}
	})
	return to.Version
}

// Status is each harness's that this machine's agents have.
func (m *Manager) Status() []Status {
	used := m.c.Agents()
	m.mu.Lock()
	defer m.mu.Unlock()
	return statuses(m.recs, used, func(name string) bool { return m.doing == name || m.asked[name] != nil })
}

func statuses(recs map[string]*record, used map[string][]string, busy func(string) bool) []Status {
	out := []Status{}
	for _, a := range harness.All() {
		in := a.Info()
		if _, ok := used[in.Name]; !ok {
			continue
		}
		r := recs[in.Name]
		if r == nil {
			r = &record{}
		}
		s := Status{Harness: in.Name, Label: in.Label, Version: harness.VersionOf(a), State: Current, Note: r.Note, Looked: r.Looked}
		if harness.Older(s.Version, r.Newest.Version) {
			s.Newest = r.Newest.Version
		}
		switch {
		case busy(in.Name):
			s.State = Checking
		case r.Failed != nil && harness.Older(s.Version, r.Failed.Version):
			s.State, s.Failed = Refused, r.Failed
		case r.Note != "":
			s.State = Waiting
		case s.Newest != "": // a try that was cut off
			s.State, s.Note = Waiting, harness.Plain(s.Newest)+" is out: it's tried within the hour"
		}
		out = append(out, s)
	}
	return out
}
