// Package harness is the one interface every coding-agent harness sits
// behind (PLAN.md §2.2), the neutral types it speaks, and the registry.
//
// Nothing outside a harness's script (internal/harness/scripts) names a
// harness: spec, creds, the broker, the state machine, the screen reader,
// the CLI and the app ask the registry. An adapter gets neutral inputs and
// returns plain data, so it never sees agentyard's spec, plan or drivers;
// this package imports only the standard library, so every package that
// uses it can.
//
// internal/harness/all registers them, and whoever needs the registry
// populated imports that.
package harness

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"sync"
)

// Adapter is one harness. Every harness implements all of it; a part a
// harness lacks is the zero value of its type.
type Adapter interface {
	// Info is what it is: names, pinned version, models, where it runs.
	Info() Info
	// Install is how a template, a tool layer or setup installs it.
	Install(in InstallInput) (Install, error)
	// Configure is the plan for one start (plan-time; it reads nothing but
	// the agent's own state dir): its config home, the files to render,
	// the launch, credentials, egress and auth.
	Configure(in Input) (Config, error)
	// Render writes the files Configure planned into its config home at
	// spawn, merging into what the harness keeps there (the caller opens
	// the home safely and reads the placeholder and login).
	Render(d Dir, files []File, in RenderInput) error
	// HasConversation says whether the agent's state dir holds a
	// conversation of this harness to continue.
	HasConversation(stateDir, workdir string) bool
	Auth() Auth
	Events() Events
	Status() Status
	Context() Context
	UI() UI
}

var (
	mu       sync.RWMutex
	adapters = map[string]Adapter{}
	// shelved are those that the user doesn't have: known by their name, so
	// that what names one isn't refused, and offered nowhere (Shelve).
	shelved = map[string]bool{}
	changed int
	// past are the scripts that gave way to another one while this process
	// runs, by name and Script, and open reads one that agents were started
	// with before it did.
	past = map[[2]string]Adapter{}
	open func(name, script string) (Adapter, bool)
)

// Register adds an adapter. A second adapter with the same name panics. One
// that's a plugin isn't read for it (placed).
func Register(a Adapter) {
	_, n := place(a)
	mu.Lock()
	defer mu.Unlock()
	if _, dup := adapters[n]; dup {
		panic("harness: two adapters named " + n)
	}
	adapters[n] = a
	changed++
}

// Put has a be the adapter named name, in the place of the one there is, if
// any. It isn't asked anything: one that's a plugin is read when it's first
// used. What had the other one goes on with it.
func Put(name string, a Adapter) {
	mu.Lock()
	was := adapters[name]
	adapters[name] = a
	changed++
	mu.Unlock()
	if was != nil && was != a {
		if s := ScriptOf(was); s != "" {
			mu.Lock()
			past[[2]string{name, s}] = was
			mu.Unlock()
		}
	}
}

// Replace is Put for a name that there has to be.
func Replace(name string, a Adapter) {
	if _, ok := Get(name); !ok {
		panic("harness: no adapter named " + name + " to replace")
	}
	Put(name, a)
}

// scripted is an adapter that's a plugin, which there may be several of: one
// that new starts use, and those that agents were started with.
type scripted interface {
	// Script says which one it is.
	Script() string
}

// ScriptOf says which script a is ("": it isn't one).
func ScriptOf(a Adapter) string {
	if s, ok := a.(scripted); ok {
		return s.Script()
	}
	return ""
}

// At is the adapter of name as an agent was started with it: script is what
// ScriptOf said then. One that can't be had any more, or "", is the one in use.
func At(name, script string) (Adapter, bool) {
	a, ok := Get(name)
	if script == "" || ok && ScriptOf(a) == script {
		return a, ok
	}
	key := [2]string{name, script}
	mu.RLock()
	was, had := past[key]
	get := open
	mu.RUnlock()
	if had {
		return was, true
	}
	if get != nil {
		if was, had = get(name, script); had {
			mu.Lock()
			past[key] = was
			mu.Unlock()
			return was, true
		}
	}
	return a, ok
}

// Forget drops what At keeps of one script, as a process that's started now has
// it.
func Forget(name, script string) {
	mu.Lock()
	defer mu.Unlock()
	delete(past, [2]string{name, script})
}

// SetPast is how At reads a script that isn't in use.
func SetPast(get func(name, script string) (Adapter, bool)) {
	mu.Lock()
	defer mu.Unlock()
	open = get
}

// PluginOf is the name that the plugin of the harness name has where versions
// are looked after (internal/versions). No harness can have such a name.
func PluginOf(name string) string { return name + pluginSuffix }

// IsPlugin is the harness whose plugin name is ("", false: it's none's).
func IsPlugin(name string) (string, bool) { return strings.CutSuffix(name, pluginSuffix) }

const pluginSuffix = "-plugin"

// ByName are the adapters, by name, none of them asked anything.
func ByName() map[string]Adapter {
	mu.RLock()
	defer mu.RUnlock()
	return maps.Clone(adapters)
}

// Cached is what work gives, worked out from all adapters, and again once one
// was registered or replaced. What it gives isn't to be changed.
func Cached[T any](work func() T) func() T {
	var (
		mu  sync.Mutex
		of  = -1
		was T
	)
	return func() T {
		mu.Lock()
		defer mu.Unlock()
		if n := changes(); n != of {
			was, of = work(), n
		}
		return was
	}
}

func changes() int {
	mu.RLock()
	defer mu.RUnlock()
	return changed
}

// Get is the adapter of the harness named name.
func Get(name string) (Adapter, bool) {
	mu.RLock()
	defer mu.RUnlock()
	a, ok := adapters[name]
	return a, ok
}

// Shelve has the harnesses for which off is true be known by their name only:
// Get gives them, and All doesn't. The others are as they were at first.
func Shelve(off func(name string) bool) {
	mu.Lock()
	defer mu.Unlock()
	now := map[string]bool{}
	for name := range adapters {
		if off(name) {
			now[name] = true
		}
	}
	if !maps.Equal(now, shelved) {
		shelved = now
		changed++
	}
}

// Shelved reports whether a harness is known by its name only.
func Shelved(name string) bool {
	mu.RLock()
	defer mu.RUnlock()
	return shelved[name]
}

// All is every adapter that the user has, in Rank order (the default first).
func All() []Adapter {
	return ranked(func(name string) bool { return !shelved[name] })
}

func ranked(keep func(name string) bool) []Adapter {
	mu.RLock()
	out := make([]Adapter, 0, len(adapters))
	for name, a := range adapters {
		if keep(name) {
			out = append(out, a)
		}
	}
	mu.RUnlock()
	slices.SortFunc(out, func(a, b Adapter) int {
		ra, na := place(a)
		rb, nb := place(b)
		return cmp.Or(cmp.Compare(ra, rb), cmp.Compare(na, nb))
	})
	return out
}

// placed is an adapter that knows its Rank and name without the rest of its
// Info: one that's a plugin takes some milliseconds to read, which each hook,
// a program of its own, would spend on every harness only to sort them.
type placed interface {
	Place() (rank int, name string)
}

func place(a Adapter) (int, string) {
	if p, ok := a.(placed); ok {
		return p.Place()
	}
	in := a.Info()
	return in.Rank, in.Name
}

// Known are the names of all there are, those on the shelf too, in Rank order.
func Known() []string {
	var out []string
	for _, a := range ranked(func(string) bool { return true }) {
		_, name := place(a)
		out = append(out, name)
	}
	return out
}

// Names are the names of All, in Rank order.
func Names() []string {
	var out []string
	for _, a := range All() {
		out = append(out, a.Info().Name)
	}
	return out
}

// Default is the harness an agent gets when its spec names none: the
// lowest Rank of all, also of those the user doesn't have, or what such an
// agent is would change with what's added. nil with no adapters registered.
func Default() Adapter {
	if all := ranked(func(string) bool { return true }); len(all) > 0 {
		return all[0]
	}
	return nil
}

// DefaultName is Default's name ("" with none).
func DefaultName() string {
	if a := Default(); a != nil {
		return a.Info().Name
	}
	return ""
}

// Where is every adapter for which keep is true, in Rank order.
func Where(keep func(Adapter) bool) []Adapter {
	var out []Adapter
	for _, a := range All() {
		if keep(a) {
			out = append(out, a)
		}
	}
	return out
}

// Labels are the labels of as.
func Labels(as []Adapter) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.Info().Label
	}
	return out
}

// Shorts are the short names of every harness, in the registry's order.
func Shorts() []string {
	var out []string
	for _, a := range All() {
		out = append(out, a.Info().Short)
	}
	return out
}

// Runs reports whether a runs under isolation.
func Runs(a Adapter, isolation string) bool { return slices.Contains(a.Info().Isolations, isolation) }

// ErrNoLogin means the host has no login of the harness to reuse (§6
// mode 3, login, is the fallback). Adapters wrap it with which login.
var ErrNoLogin = errors.New("no host login to reuse")

// IsMissing reports whether err says only that a place holds no login (a
// missing file, item or variable), so a HostLogin.Find goes on to the
// next place its harness looks.
func IsMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNoLogin)
}

// OldDialect reads one hook in the wire's old dialect, as a guest from
// before neutral events sent it (no events, just the event's name and
// input), through the adapter that speaks it (Events.OldDialect). nil
// when none does.
func OldDialect(event string, raw json.RawMessage) []Event {
	for _, a := range All() {
		if ev := a.Events(); ev.OldDialect {
			_, _, evs := ev.Translate(event, raw)
			return evs
		}
	}
	return nil
}
