// Package versions keeps each harness that the user has (list.go), and what
// else registers (Keep: smolvm, Rex…), at its newest version that works on this
// machine. The daemon asks each publisher once a day what the newest is,
// downloads it beside the one in use, and tries it (Try): a
// harness with a stand-in for the model (internal/selfcheck), smolvm with a
// microVM of its own (internal/smolvmcheck). What passes is what agents use from
// their next start; what fails is left alone until there's a newer one, and
// agents stay on the version they have. A version that passed and then can't
// start for real gives way to the last one that an agent ran here. The
// version built into agentyard is only what a new machine starts with, and
// what's left when nothing has worked: an update of agentyard moves no agent.
//
// The user can have a tool installed before any agent needs it (Preinstall);
// it's looked after the same way. A harness's program is only got for an agent.
//
// The record is a file in the agentyard home (File), which every agentyard
// program reads at its start (Load) and only the daemon writes. No agent can
// reach it.
package versions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/pluginindex"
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
	// Kept: the user chose InUse, and newer ones aren't tried.
	Kept bool `json:"kept,omitempty"`
	// Wanted: the user installed it ahead of any agent (Preinstall), so it's
	// looked after like one that an agent has.
	Wanted bool `json:"wanted,omitempty"`
	// Passed are the last versions that passed here or were in use, the
	// latest last: they aren't tried again.
	Passed []harness.Release `json:"passed,omitempty"`
	Worked []string          `json:"worked,omitempty"` // versions an agent started with here, the last one last
	Looked time.Time         `json:"looked,omitzero"`
	Next   time.Time         `json:"next,omitzero"` // when to look again
	Note   string            `json:"note,omitempty"`
	// KeptAt is when the user last said which version they want. Want is the
	// one they chose that has to pass first (nil: none).
	KeptAt time.Time        `json:"kept_at,omitzero"`
	Want   *harness.Release `json:"want,omitempty"`
	// Own: the script in use is the user's own.
	Own bool `json:"own,omitempty"`
}

// Failed is a version that agents are kept off.
type Failed struct {
	Version string `json:"version"`
	// Check is the check it didn't pass ("": it passed them, and an agent
	// couldn't start with it), Why what happened.
	Check string    `json:"check,omitempty"`
	Why   string    `json:"why,omitempty"`
	At    time.Time `json:"at"`
	// With is what it failed with: of a program, its plugin's version, and the
	// other way round.
	With string `json:"with,omitempty"`
	// Chosen: the user had asked for it.
	Chosen bool `json:"chosen,omitempty"`
}

// States of a harness's version.
const (
	Current  = "current"  // no newer one is known
	Checking = "checking" // looking for a newer one, or trying it
	Refused  = "failed"   // the newest didn't pass, or didn't start
	Waiting  = "waiting"  // a newer one couldn't be looked for, or tried: Note says why

	// Of those in Available only.
	Absent = "absent" // not installed
	Idle   = "idle"   // installed, but no agent uses it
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
	// Kept: the user chose Version. Choices are those that can be: they
	// passed here (nil from a daemon that can't yet).
	Kept    bool     `json:"kept,omitempty"`
	Choices []string `json:"choices,omitempty"`
	// Removable: it's installed, and no agent uses it. Doing is how far
	// installing it is (Checking).
	Removable bool   `json:"removable,omitempty"`
	Doing     string `json:"doing,omitempty"`
	// Plugin is that of the plugin agentyard runs it with, whose Harness is the
	// name to look for, choose or keep one by (nil: none, or an older daemon).
	Plugin *Status `json:"plugin,omitempty"`
}

// Text says the state in a line.
func (s Status) Text() string {
	switch {
	case s.Doing != "":
		return s.Doing
	case s.State == Absent:
		return "not installed"
	case s.State == Idle:
		return "installed"
	}
	if s.Kept && s.State == Current {
		if s.Newest != "" {
			return "you keep it at this version; " + harness.Plain(s.Newest) + " is out"
		}
		return "you keep it at this version"
	}
	switch s.State {
	case Checking:
		if s.Newest != "" {
			return "checking " + harness.Plain(s.Newest)
		}
		return "checking"
	case Refused:
		if s.Failed.Check == "" {
			return fmt.Sprintf("%s didn't start here; %s stays in use", harness.Plain(s.Failed.Version), harness.Plain(s.Version))
		}
		if s.Failed.Check == checkPlugin {
			return fmt.Sprintf("%s can't be used; %s stays in use", harness.Plain(s.Failed.Version), harness.Plain(s.Version))
		}
		return fmt.Sprintf("%s didn't pass: %s; %s stays in use", harness.Plain(s.Failed.Version), s.Failed.Check, harness.Plain(s.Version))
	case Waiting:
		return s.Note
	}
	if s.Looked.IsZero() {
		return "not looked for a newer one yet"
	}
	return "up to date"
}

func read(home string, have map[string]bool) map[string]*record {
	out := map[string]*record{}
	b, err := sys.ReadAtomic(filepath.Join(home, File))
	if err != nil || json.Unmarshal(b, &out) != nil {
		register(nil, have)
		return map[string]*record{}
	}
	register(out, have)
	for name, r := range out {
		if t, ok := get(name); !ok || r == nil || !r.sound(t) {
			delete(out, name)
		}
	}
	return out
}

// sound reports whether r's releases are ones to install.
func (r *record) sound(t Tool) bool {
	for _, rel := range r.releases() {
		if t.check(rel) != nil {
			return false
		}
	}
	return true
}

func (r *record) releases() []harness.Release {
	all := append([]harness.Release{r.InUse, r.Before, r.Newest}, r.Passed...)
	if r.Want != nil {
		all = append(all, *r.Want)
	}
	return slices.DeleteFunc(all, func(rel harness.Release) bool { return rel.Version == "" })
}

// newer reports whether rel is newer than what's in use of t. A plugin from
// another repository than that is, whatever its number.
func (r *record) newer(t Tool, rel harness.Release) bool {
	use := t.inUse()
	return rel.Version != "" && rel.Version != use && (t.Of != "" && rel.From != r.InUse.From || harness.Older(use, rel.Version))
}

// outdated reports whether what's in use is older than what agentyard comes with.
func (r *record) outdated(t Tool) bool {
	return r.InUse.From == "" && harness.Older(t.inUse(), t.BuiltIn.Version)
}

// same reports whether two versions of t are one. Of a plugin, each script is
// one of its own.
func (t Tool) same(a, b string) bool {
	return a == b || t.Of == "" && harness.Plain(a) == harness.Plain(b)
}

// passed is version, if it passed here or was in use, and hasn't failed
// since. The one built into agentyard is, until another one is in use: a
// later agentyard's is tried like any other.
func (r *record) passed(t Tool, version string) (harness.Release, bool) {
	if version == "" || harness.Older(version, t.Min) || r.Failed != nil && t.same(r.Failed.Version, version) || t.has != nil && !t.has(version) {
		return harness.Release{}, false
	}
	known := append([]harness.Release{r.InUse, r.Before}, r.Passed...)
	if r.InUse.Version == "" || t.Of != "" { // a plugin that comes with agentyard was tried with it
		known = append(known, t.BuiltIn)
	}
	for _, rel := range known {
		if rel.Version != "" && t.same(rel.Version, version) {
			return rel, true
		}
	}
	return harness.Release{}, false
}

// remember adds rel to those that passed.
func (r *record) remember(rel harness.Release) {
	r.Passed = append(slices.DeleteFunc(r.Passed, func(p harness.Release) bool { return p.Version == rel.Version }), rel)
	r.Passed = r.Passed[max(0, len(r.Passed)-10):]
}

// lastWorking is the version to go back to from version: the last one that
// an agent ran here, else the newest that passed, else the one built into
// agentyard (none: that's version itself, or it failed).
func (r *record) lastWorking(t Tool, version string) (harness.Release, bool) {
	try := slices.Clone(r.Worked)
	slices.Reverse(try)
	for _, v := range append(try, r.choices(t)...) {
		if rel, ok := r.passed(t, v); ok && !t.same(v, version) {
			return rel, true
		}
	}
	b := t.BuiltIn
	return b, b.Version != "" && !t.same(b.Version, version) && (r.Failed == nil || r.Failed.Version != b.Version)
}

// choices are the versions that the user can have agents use, the newest
// first.
func (r *record) choices(t Tool) []string {
	var out []string
	for _, rel := range append(r.releases(), t.BuiltIn) {
		if _, ok := r.passed(t, rel.Version); ok && !slices.Contains(out, rel.Version) {
			out = append(out, rel.Version)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if harness.Older(b, a) {
			return -1
		}
		return 1
	})
	return out
}

// Load has this process use the versions recorded in home.
func Load(home string) { load(home) }

func load(home string) map[string]*record {
	plugins.Use(home)
	have := readList(home)
	recs := read(home, have)
	shelve(have)
	for _, plugin := range []bool{true, false} { // what a harness comes with is its plugin's to say
		for _, t := range all() {
			if t.Of != "" != plugin {
				continue
			}
			r := recs[t.Name]
			if r == nil {
				r = &record{}
			}
			r.apply(t)
		}
	}
	return recs
}

// Read is the Status of the harnesses in used, as recorded in home, for a
// machine whose daemon isn't running.
func Read(home string, used map[string][]string) []Status {
	return statuses(load(home), used, func(string) bool { return false })
}

// apply has this process use r's version: the last that worked here, which
// an update of agentyard with a newer one built in doesn't change (that one
// is tried first), unless this agentyard can't run it any more.
func (r *record) apply(t Tool) {
	if t.Of != "" {
		r.take(t)
		if v := r.InUse.Version; v != t.BuiltIn.Version {
			harness.Use(t.Name, v)
		} else {
			harness.Use(t.Name, "")
		}
		harness.Keep(t.Name, r.Kept)
		return
	}
	for _, rel := range r.releases() {
		harness.Know(t.Name, rel)
	}
	bad := ""
	if r.Failed != nil {
		bad = r.Failed.Version
	}
	if r.InUse.Version != "" && (t.Newest == nil || harness.Older(r.InUse.Version, t.Min)) {
		r.InUse, r.Before, r.Kept = harness.Release{}, harness.Release{}, false
	}
	harness.Use(t.Name, r.InUse.Version)
	harness.Avoid(t.Name, bad)
	harness.Keep(t.Name, r.Kept)
}

// Config is what a Manager works with.
type Config struct {
	Home string
	// Agents are the harnesses this machine's agents have, each with the
	// versions its running ones run.
	Agents func() map[string][]string
	// Can is what this machine can have, used or not (nil: nothing's said
	// of what isn't).
	Can   func() map[string]Have
	Fetch harness.Fetch
	// Install gets a version into the home, beside the one in use, and
	// returns its program; Try tries it.
	Install func(ctx context.Context, rep *progress.Reporter, name, version string) (bin string, err error)
	Try     func(ctx context.Context, name, bin string) (Result, error)
	// TryWith tries a harness's program with a plugin that isn't the one in
	// use, by its version (nil: plugins are only checked).
	TryWith func(ctx context.Context, name, bin, plugin string) (Result, error)
	// InstallWith is Install of a harness as such a plugin does it (nil:
	// Install).
	InstallWith func(ctx context.Context, rep *progress.Reporter, name, version, plugin string) (string, error)
	// Needs are the harnesses of all the user's agents, here or elsewhere, and
	// Found those that are on this computer, for a home that has no list yet
	// (ListFile).
	Needs, Found func() []string
	// Hold is why name can't be tried now ("": it can).
	Hold func(name string) string
	// Changed: what agents use of a harness is another version. Shown: what
	// Status says changed.
	Changed, Shown func()
	// Prune removes the versions of a harness that aren't in keep.
	Prune func(name string, keep []string)
	// First installs the version in use of what can't be tried before an
	// agent has used it, and reports whether name is that. Remove takes name
	// off this machine: no agent uses it.
	First  func(ctx context.Context, rep *progress.Reporter, name string) (bool, error)
	Remove func(ctx context.Context, name string) error
	Log    *slog.Logger
	Now    func() time.Time
}

// Manager looks for newer versions and tries them, one at a time.
type Manager struct {
	c    Config
	wake chan struct{}
	// trying is held while a version is tried: one at a time (Try's note).
	trying chan struct{}

	mu    sync.Mutex
	recs  map[string]*record
	doing string          // the harness being looked at
	asked map[string]*ask // look at these now
	// getting are those that Preinstall is at, and how far (nil: none yet).
	getting map[string]string
	have    map[string]bool // the list (ListFile); nil: none yet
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
	m := &Manager{c: c, wake: make(chan struct{}, 1), trying: make(chan struct{}, 1), recs: load(c.Home), have: readList(c.Home), asked: map[string]*ask{}}
	for _, t := range all() {
		r := m.recs[t.Name]
		if r == nil {
			continue
		}
		if t.Of != "" && r.Failed != nil && r.Failed.Check == checkPlugin { // this agentyard may be another one
			r.Failed, r.Next = nil, time.Time{}
		}
		if r.outdated(t) || r.Failed != nil && r.Failed.With != "" && r.Failed.With != m.with(t) { // an update of agentyard knows of a newer one
			r.Next = time.Time{}
		}
	}
	return m
}

// Run looks at the harnesses that are due until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	m.seed()
	if done, err := m.turn(ctx); err == nil {
		Sweep(ctx, m.c.Home)
		done()
	}
	for name := range m.c.Agents() {
		m.prune(name)
	}
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		m.ensure(ctx)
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
	used := m.used()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range all() {
		name := t.Name
		if q := m.asked[name]; q != nil {
			delete(m.asked, name)
			m.doing = name
			return name, q
		}
	}
	for _, t := range all() {
		name := t.Name
		if _, ok := used[name]; (ok || t.Of != "") && !m.c.Now().Before(m.rec(name).Next) {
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
func (m *Manager) change(name string, f func(r *record)) { m.changeWith(name, f, "", nil) }

// changeWith is change, of its partner's too if there's an other: they're used
// together or not at all.
func (m *Manager) changeWith(name string, f func(r *record), other string, g func(r *record)) {
	t, _ := get(name)
	was := t.inUse()
	m.mu.Lock()
	r := m.rec(name)
	newest := r.Newest.Version
	f(r)
	if other != "" {
		g(m.rec(other))
	}
	r.apply(t)
	if o, ok := partner(t); ok {
		m.follow(t, o, t.inUse() != was || r.Newest.Version != newest)
		if t.Of == "" { // its plugin may have changed too
			t, _ = get(name)
			r.apply(t)
		}
	}
	err := m.write()
	m.mu.Unlock()
	if err != nil {
		m.c.Log.Warn("couldn't write down which versions agents use", "error", err)
	}
	if t.inUse() != was && m.c.Changed != nil {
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
	in, _ := get(name)
	now := m.c.Now()
	if in.Newest == nil {
		m.change(name, func(r *record) { r.Next = now.Add(lookEvery) })
		return
	}
	if q == nil {
		q = &ask{}
	}
	m.shown()
	m.mu.Lock()
	want := m.rec(name).Want
	m.mu.Unlock()
	rel, err := harness.Release{}, error(nil)
	if want != nil {
		rel = *want
	} else if rel, err = in.Newest(ctx, m.c.Fetch); err == nil {
		err = in.check(rel)
	}
	if ctx.Err() != nil {
		return
	}
	if held, ok := errors.AsType[*plugins.Held](err); ok {
		m.change(name, func(r *record) { r.Looked, r.Next, r.Note, r.Failed = now, now.Add(in.every()), held.Why, nil })
		return
	}
	if err != nil {
		next := lookEvery
		_, answered := errors.AsType[*StatusError](err)
		if _, page := errors.AsType[*pluginindex.StatusError](err); !answered && !page {
			next = retryIn
		}
		m.c.Log.Info("couldn't look for a newer "+in.Label, "error", err)
		q.report().Info(name, "couldn't look for a newer "+in.Label+": starting with "+harness.Plain(in.inUse()), nil)
		m.change(name, func(r *record) { r.Next, r.Note = now.Add(next), "couldn't look for a newer one: "+err.Error() })
		return
	}
	use := in.inUse()
	failed, kept, passed, newer := false, false, false, false
	m.change(name, func(r *record) {
		// Not again before a while: a try that takes this computer down isn't
		// the first thing its next start does.
		r.Next, r.Note = now.Add(retryIn), ""
		if want != nil {
			_, passed = r.passed(in, rel.Version)
			return
		}
		r.Newest, r.Looked = rel, now
		failed = r.Failed != nil && r.Failed.Version == rel.Version && !q.again && (r.Failed.With == "" || r.Failed.With == m.with(in))
		_, passed = r.passed(in, rel.Version)
		kept = r.Kept
		if r.InUse.Version == rel.Version {
			r.InUse.From = rel.From
		}
		newer = r.newer(in, rel)
		if r.Failed != nil && r.Failed.Version != rel.Version && !newer {
			r.Failed = nil // it was taken back: what's in use is the newest again
		}
	})
	wait := func(next time.Duration, note string) {
		m.change(name, func(r *record) { r.Next, r.Note = now.Add(next), note })
	}
	if want == nil && (failed || kept || !newer) {
		wait(in.every(), "")
		return
	}
	if passed && in.Of != "" { // it may have been damaged since
		_, err := m.install(ctx, q.report(), in, rel.Version)
		passed = err == nil
	}
	if passed { // once is enough
		m.change(name, func(r *record) { r.took(in, rel, want); r.Next = now.Add(in.every()) })
		m.prune(name)
		return
	}
	v := harness.Plain(rel.Version)
	why := ""
	if prog, ok := partner(in); in.Of == "" {
		why = m.c.Hold(name)
	} else if ok && m.tries(prog) {
		why = m.c.Hold(prog.Name)
	}
	if why != "" {
		wait(retryIn, v+" waits: "+why)
		return
	}
	bin, err := m.install(ctx, q.report(), in, rel.Version)
	if ctx.Err() != nil {
		return
	}
	if bad, ok := errors.AsType[*plugins.Bad](err); ok {
		m.c.Log.Warn(in.Label+" "+v+" can't be used", "why", bad.Error())
		m.change(name, func(r *record) {
			r.Failed, r.Next = &Failed{Version: rel.Version, Check: checkPlugin, Why: bad.Error(), At: now}, now.Add(in.every())
		})
		return
	}
	if err != nil {
		m.c.Log.Warn("couldn't install "+in.Label+" "+rel.Version, "error", err)
		wait(lookEvery, "couldn't install "+v+": "+err.Error())
		return
	}
	q.report().Start(name, "trying "+in.Label+" "+v+" here"+how(in), nil)
	res, err := m.try(ctx, in, rel.Version, bin)
	if ctx.Err() != nil {
		return
	}
	if err == nil && res.Failed != "" && !in.Sure {
		// Is it the version, or this machine now? The one in use says.
		var have Result
		var old string
		if old, err = m.install(ctx, q.report(), in, use); err == nil {
			have, err = m.try(ctx, in, use, old)
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil && have.Failed != "" {
			err = fmt.Errorf("%s doesn't pass here now either: %s: %s", harness.Plain(use), have.Failed, have.Why)
		}
	}
	if err == nil && res.Failed != "" {
		// A new program may need a new plugin, and a plugin a new program.
		o, orel, two, ok, berr := m.both(ctx, q, in, rel, bin)
		if ctx.Err() != nil {
			return
		}
		if ok && berr == nil && two.Failed == "" {
			m.c.Log.Info(in.Label+" "+rel.Version+" passed its checks with "+o.Label+" "+orel.Version+": "+in.then(), "took", two.Took.Round(time.Second).String())
			q.report().OK(name, in.Label+" "+v+" passed its checks here with "+o.Label+" "+harness.Plain(orel.Version)+": "+in.then(), nil)
			m.changeWith(name, func(r *record) {
				r.Failed, r.Next = nil, now.Add(in.every())
				r.remember(rel)
				r.took(in, rel, want)
			}, o.Name, func(r *record) {
				r.Failed, r.Newest, r.Looked, r.Next, r.Note = nil, orel, now, now.Add(o.every()), ""
				r.remember(orel)
				r.use(o, orel)
			})
			m.prune(name)
			m.prune(o.Name)
			return
		}
	}
	switch {
	case err != nil:
		m.c.Log.Warn("couldn't try "+in.Label+" "+rel.Version, "error", err)
		q.report().Info(name, "couldn't try "+in.Label+" "+v+": "+err.Error(), nil)
		wait(lookEvery, "couldn't try "+v+": "+err.Error())
	case res.Failed != "":
		m.c.Log.Warn(in.Label+" "+rel.Version+" didn't pass: "+res.Failed, "why", res.Why)
		q.report().Info(name, fmt.Sprintf("%s %s didn't pass: %s; %s stays in use", in.Label, v, res.Failed, harness.Plain(use)), nil)
		m.change(name, func(r *record) {
			if r.InUse.Version == "" { // the next agentyard may have rel built in
				r.InUse = in.BuiltIn
			}
			r.Failed, r.Next = &Failed{Version: rel.Version, Check: res.Failed, Why: res.Why, At: now, With: m.with(in), Chosen: want != nil}, now.Add(in.every())
			if want != nil && r.Want == want {
				r.Want = nil
			}
		})
	default:
		m.c.Log.Info(in.Label+" "+rel.Version+" passed its checks: "+in.then(), "took", res.Took.Round(time.Second).String())
		q.report().OK(name, in.Label+" "+v+" passed its checks here: "+in.then(), nil)
		m.change(name, func(r *record) {
			r.Failed, r.Next = nil, now.Add(in.every())
			r.remember(rel)
			r.took(in, rel, want)
		})
	}
	m.prune(name)
}

// took has agents use rel, which passed: the one the user asked for (want), or
// a newer one. They may have chosen another meanwhile.
func (r *record) took(t Tool, rel harness.Release, want *harness.Release) {
	switch {
	case want == nil && r.Want == nil && !r.Kept:
		r.use(t, rel)
	case want != nil && r.Want == want:
		r.use(t, rel)
		r.Want, r.Kept = nil, true
	}
}

// use has agents use rel from now on.
func (r *record) use(t Tool, rel harness.Release) {
	if t.inUse() == rel.Version {
		r.InUse = rel
		return
	}
	r.Before = r.InUse
	if r.Before.Version == "" {
		r.Before = t.BuiltIn
	}
	r.remember(r.Before)
	r.InUse = rel
}

// Choose has agents use version of name, one of Status's Choices, from
// their next start, and stay on it. "" is the newest that works again.
func (m *Manager) Choose(name, version string) error {
	err := m.choose(name, version)
	if t, ok := get(name); ok && err == nil && version == "" {
		m.ask(t.Name, false, nil)
	}
	return err
}

func (m *Manager) choose(name, version string) error {
	t, ok := get(name)
	if !ok || t.Newest == nil {
		return fmt.Errorf("no version of %q can be chosen", name)
	}
	m.mu.Lock()
	r, kept := m.rec(t.Name), version != ""
	if version == "" { // the newest that passed
		version = t.inUse()
		if all := r.choices(t); len(all) > 0 {
			version = all[0]
		}
	}
	rel, ok := r.passed(t, version)
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%s %s hasn't passed its checks on this machine", t.Label, harness.Plain(version))
	}
	m.change(t.Name, func(r *record) { r.use(t, rel); r.Kept = kept })
	return nil
}

// try tries a program, twice if it fails: a machine that's busy may be slow.
func (m *Manager) try(ctx context.Context, t Tool, version, bin string) (Result, error) {
	done, err := m.turn(ctx)
	if err != nil {
		return Result{}, err
	}
	defer done()
	res, err := m.tryOnce(ctx, t, version, bin)
	if ctx.Err() == nil && !t.Sure && (err != nil || res.Failed != "") {
		res, err = m.tryOnce(ctx, t, version, bin)
	}
	return res, err
}

// turn waits until nothing is tried.
func (m *Manager) turn(ctx context.Context) (done func(), err error) {
	select {
	case m.trying <- struct{}{}:
		return func() { <-m.trying }, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// Get installs name because the user asked for it: the version in use, or
// where it never was, the newest that works here. Unlike an agent's first
// start it doesn't wait for what else is looked at, and ends with ctx. Its
// error says why no version of it works here.
func (m *Manager) Get(ctx context.Context, name string, rep *progress.Reporter) error {
	t, ok := get(name)
	if !ok || t.Newest == nil || t.Of != "" {
		return fmt.Errorf("there's no %q for this computer", name)
	}
	m.mu.Lock()
	r := m.rec(t.Name)
	first := len(r.Worked) == 0 && !r.Kept
	m.mu.Unlock()
	use := t.inUse()
	if first {
		rep.Info(t.Name, "looking for the newest "+t.Label, nil)
		rel, err := t.Newest(ctx, m.c.Fetch)
		if err == nil {
			err = rel.Check()
		}
		switch {
		case ctx.Err() != nil:
			return context.Cause(ctx)
		case err != nil:
			m.c.Log.Info("couldn't look for the newest "+t.Label, "error", err)
		default:
			now := m.c.Now()
			m.change(t.Name, func(r *record) { r.Newest, r.Looked, r.Next, r.Note = rel, now, now.Add(t.every()), "" })
			if harness.Older(use, rel.Version) {
				res, err := m.getOne(ctx, t, rel.Version, rep)
				if ctx.Err() != nil {
					return context.Cause(ctx)
				}
				if err == nil && res.Failed == "" {
					m.change(t.Name, func(r *record) { r.Failed = nil; r.remember(rel); r.use(t, rel) })
					m.Started(t.Name, rel.Version)
					return nil
				}
				m.c.Log.Warn("the newest "+t.Label+" can't be used", "version", rel.Version, "check", res.Failed, "why", res.Why, "error", err)
				if err == nil {
					m.change(t.Name, func(r *record) {
						r.Failed = &Failed{Version: rel.Version, Check: res.Failed, Why: res.Why, At: now, With: m.with(t)}
					})
				}
				rep.Info(t.Name, "the newest "+t.Label+" doesn't work here: getting "+harness.Plain(use), nil)
			}
		}
	}
	res, err := m.getOne(ctx, t, use, rep)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err == nil && res.Failed != "" {
		err = fmt.Errorf("%s %s doesn't work here: %s", t.Label, harness.Plain(use), res.Why)
	}
	if err != nil {
		return err
	}
	m.Started(t.Name, use)
	return nil
}

func (m *Manager) getOne(ctx context.Context, t Tool, version string, rep *progress.Reporter) (Result, error) {
	bin, err := m.install(ctx, rep, t, version)
	if err != nil {
		return Result{}, err
	}
	rep.Start(t.Name, "checking that "+t.Label+" "+harness.Plain(version)+" works here", nil)
	return m.try(ctx, t, version, bin)
}

// prune removes the versions of name that nothing uses.
func (m *Manager) prune(name string) {
	t, ok := get(name)
	if ok && t.Of != "" {
		m.dropPlugins(t)
		return
	}
	if m.c.Prune == nil || !ok {
		return
	}
	m.mu.Lock()
	keep := []string{t.inUse(), m.rec(name).Before.Version}
	if last, ok := m.rec(name).lastWorking(t, t.inUse()); ok {
		keep = append(keep, last.Version)
	}
	m.mu.Unlock()
	m.c.Prune(name, append(keep, m.c.Agents()[name]...))
}

// Ask looks for a newer version of name now ("": of all that this machine's
// agents have), and tries it even if it failed before.
func (m *Manager) Ask(name string) error {
	names := []string{name}
	if name == "" {
		names = names[:0]
		for n := range m.used() {
			names = append(names, n)
		}
	} else if t, ok := get(name); !ok {
		return fmt.Errorf("no coding agent %q", name)
	} else {
		names[0] = t.Name
		if p, ok := partner(t); ok && t.Of == "" {
			names = append(names, p.Name)
		}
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
	in, ok := get(name)
	if !ok || in.Newest == nil {
		return
	}
	name = in.Name
	m.mu.Lock()
	r := m.rec(name)
	now := m.c.Now()
	recent := r.Kept || now.Sub(r.Looked) < askAgain || r.Note != "" && now.Before(r.Next)
	m.mu.Unlock()
	if recent {
		return
	}
	rep.Info(name, "looking for the newest "+in.Label, nil)
	if p, ok := partner(in); ok { // it's looked at first
		m.ask(p.Name, false, nil)
	}
	q := m.ask(name, false, rep)
	defer q.leave()
	t := time.NewTimer(waitFor)
	defer t.Stop()
	select {
	case <-q.done:
	case <-t.C:
		rep.Info(name, "the newest "+in.Label+" isn't ready yet: starting with "+harness.Plain(in.inUse()), nil)
	case <-ctx.Done():
	}
}

// Started: an agent runs version of name.
func (m *Manager) Started(name, version string) {
	t, ok := get(name)
	if !ok || version == "" {
		return
	}
	m.mu.Lock()
	r := m.rec(name)
	builtIn := r.InUse.Version == "" && harness.Plain(version) == harness.Plain(t.BuiltIn.Version)
	known := !builtIn && len(r.Worked) > 0 && r.Worked[len(r.Worked)-1] == version
	m.mu.Unlock()
	if known {
		return
	}
	m.change(name, func(r *record) {
		if builtIn { // the next agentyard may have another one built in
			r.InUse = t.BuiltIn
		}
		r.Worked = append(slices.DeleteFunc(r.Worked, func(v string) bool { return v == version }), version)
		r.Worked = r.Worked[max(0, len(r.Worked)-5):]
	})
}

// StartFailed: an agent couldn't start with version of name, for a reason
// that may be the version's. It returns the version agents use instead from
// now on, the last that worked here, or "": this one has worked here, the
// user chose it, or there's no other.
func (m *Manager) StartFailed(name, version, why string) string {
	in, ok := get(name)
	if !ok || version == "" {
		return ""
	}
	m.mu.Lock()
	r, use := m.rec(name), in.inUse()
	if r.Kept || slices.Contains(r.Worked, version) || harness.Avoided(name, version) {
		m.mu.Unlock()
		return ""
	}
	mine := harness.Plain(version) == harness.Plain(use) // else it's the user's own newer one
	to := harness.Release{Version: use}
	if mine {
		to, ok = r.lastWorking(in, version)
	}
	ok = ok && !harness.Avoided(name, to.Version)
	m.mu.Unlock()
	if !ok {
		return ""
	}
	m.c.Log.Warn(in.Label+" "+version+" doesn't start here: agents go back to "+to.Version, "why", why)
	m.change(name, func(r *record) {
		full := version
		if mine {
			full = use
			r.InUse, r.Before = to, harness.Release{}
		}
		r.Passed = slices.DeleteFunc(r.Passed, func(p harness.Release) bool { return p.Version == full })
		r.Failed = &Failed{Version: full, Why: why, At: m.c.Now(), With: m.with(in)}
	})
	return to.Version
}

// Last is the last version of name that ran here beside the one in use ("":
// none did).
func (m *Manager) Last(name string) string {
	t, ok := get(name)
	if !ok {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rec(t.Name)
	if last, ok := r.lastWorking(t, t.inUse()); ok && slices.Contains(r.Worked, last.Version) {
		return last.Version
	}
	return ""
}

// Status is each harness's that this machine's agents have, and what the
// user installed ahead of them.
func (m *Manager) Status() []Status {
	used, can := m.c.Agents(), m.can()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := statuses(m.recs, used, func(name string) bool { return m.doing == name || m.asked[name] != nil || m.getting[name] != "" })
	for i := range out {
		_, has := used[out[i].Harness]
		out[i].Removable, out[i].Doing = !has || can[out[i].Harness].Free, m.getting[out[i].Harness]
	}
	return out
}

func statuses(recs map[string]*record, used map[string][]string, busy func(string) bool) []Status {
	out := []Status{}
	for _, in := range all() {
		r := recs[in.Name]
		if r == nil {
			r = &record{}
		}
		if _, ok := used[in.Name]; !ok && (!r.Wanted || isHarness(in.Name)) || in.Newest == nil || in.Of != "" {
			continue
		}
		s := statusOf(in, r, busy(in.Name))
		if p, ok := partner(in); ok {
			r := recs[p.Name]
			if r == nil {
				r = &record{}
			}
			of := statusOf(p, r, busy(p.Name))
			s.Plugin = &of
		}
		out = append(out, s)
	}
	return out
}

func statusOf(in Tool, r *record, busy bool) Status {
	s := Status{Harness: in.Name, Label: in.Label, Version: in.inUse(), State: Current, Note: r.Note, Looked: r.Looked, Kept: r.Kept, Choices: r.choices(in)}
	if r.newer(in, r.Newest) {
		s.Newest = r.Newest.Version
	}
	if r.Want != nil {
		s.Newest = r.Want.Version
	}
	switch {
	case busy:
		s.State = Checking
	case r.Want != nil:
		s.State, s.Note = Waiting, cmp.Or(r.Note, harness.Plain(r.Want.Version)+" is tried soon")
	case r.Failed != nil && r.Failed.Chosen:
		s.State, s.Failed = Refused, r.Failed
	case r.Kept:
	case r.Failed != nil && (in.Of != "" && s.Version != r.Failed.Version || harness.Older(s.Version, r.Failed.Version)):
		s.State, s.Failed = Refused, r.Failed
	case r.Note != "":
		s.State = Waiting
	case s.Newest != "": // a try that was cut off
		s.State, s.Note = Waiting, harness.Plain(s.Newest)+" is out: it's tried within the hour"
	}
	return s
}

// how says how t is tried.
func how(t Tool) string {
	if t.How == "" {
		return ""
	}
	return ", " + t.How
}
