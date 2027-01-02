package versions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/sys"
)

// ListFile names the coding agents that the user has in a home. There may be
// hundreds to have: nothing of another one is read, looked up or offered. One
// that's on the list is its plugin; its program is got when an agent first
// needs it.
//
// A home without the file has all that agentyard comes with, until Run makes
// it: of what's on the computer already, and what agents use.
const ListFile = "harness-list.json"

type listed struct {
	Harnesses []string `json:"harnesses"`
}

// readList is the list of home (nil: it has none yet).
func readList(home string) map[string]bool {
	b, err := sys.ReadAtomic(filepath.Join(home, ListFile))
	var l listed
	if err != nil || json.Unmarshal(b, &l) != nil {
		return nil
	}
	out := map[string]bool{}
	for _, n := range l.Harnesses {
		if pluginindex.IsName(n) {
			out[n] = true
		}
	}
	return out
}

// shelve has this process offer only those on the list.
func shelve(have map[string]bool) {
	harness.Shelve(func(name string) bool { return have != nil && !have[name] })
}

// has reports whether name is on the list.
func (m *Manager) has(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.have == nil || m.have[name]
}

// put puts names on the list, or takes them off it.
func (m *Manager) put(on bool, names ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := maps.Clone(m.have)
	if now == nil {
		now = map[string]bool{}
		for _, n := range harness.Known() {
			now[n] = true
		}
	}
	for _, n := range names {
		if on {
			now[n] = true
		} else {
			delete(now, n)
		}
	}
	return m.save(now)
}

// save writes the list and uses it. Callers hold mu.
func (m *Manager) save(now map[string]bool) error {
	b, err := json.MarshalIndent(listed{slices.Sorted(maps.Keys(now))}, "", "  ")
	if err != nil {
		return err
	}
	if err := sys.WriteAtomic(filepath.Join(m.c.Home, ListFile), append(b, '\n'), 0o600); err != nil {
		return err
	}
	m.have = now
	shelve(now)
	return nil
}

func (m *Manager) needs() []string {
	if m.c.Needs == nil {
		return nil
	}
	return m.c.Needs()
}

// seed makes the list of a home that has none: what agents use, and what's on
// this computer. Where that's nothing it's all that agentyard comes with, so
// that there's something to choose from.
func (m *Manager) seed() {
	m.mu.Lock()
	done := m.have != nil
	m.mu.Unlock()
	if done || m.c.Found == nil {
		return
	}
	now := map[string]bool{}
	for _, n := range append(m.needs(), m.c.Found()...) {
		now[n] = true
	}
	if len(now) == 0 {
		for _, n := range harness.Known() {
			now[n] = true
		}
	}
	m.mu.Lock()
	err := m.save(now)
	m.mu.Unlock()
	if err != nil {
		m.c.Log.Warn("couldn't write down which coding agents there are", "error", err)
		return
	}
	m.changed()
}

// ensure adds what an agent is and isn't on the list, such as one that was
// written into mesh.yaml by hand.
func (m *Manager) ensure(ctx context.Context) {
	for _, n := range m.needs() {
		if m.has(n) {
			continue
		}
		if err := m.Add(ctx, n); err != nil {
			m.c.Log.Warn("an agent is one that isn't here", "harness", n, "error", err)
		}
	}
}

// changed tells that there are others to choose from.
func (m *Manager) changed() {
	if m.c.Changed != nil {
		m.c.Changed()
	}
	m.shown()
}

// Add has the user have the coding agent name: its plugin, the one agentyard
// comes with or else the published one. Its program isn't got for it.
func (m *Manager) Add(ctx context.Context, name string) error {
	if !pluginindex.IsName(name) {
		return fmt.Errorf("%.40q is no name of a coding agent", name)
	}
	if a, ok := harness.Get(name); !ok || harness.ScriptOf(a) == "" && plugins.Own(name) == nil && isStub(a) {
		rel, a, err := m.published(ctx, name)
		if err != nil {
			return err
		}
		harness.Put(name, a)
		now := m.c.Now()
		m.change(harness.PluginOf(name), func(r *record) {
			r.InUse, r.Newest, r.Looked, r.Next = rel, rel, now, now.Add(lookEvery)
		})
	}
	if err := m.put(true, name); err != nil {
		return err
	}
	m.changed()
	m.ask(harness.PluginOf(name), false, nil) // agentyard's own may be an old one
	return nil
}

// isStub: there's only its name (plugins.Gone).
func isStub(a harness.Adapter) bool {
	_, ok := a.(*luaharness.Adapter)
	return ok
}

// published gets the published plugin of name.
func (m *Manager) published(ctx context.Context, name string) (harness.Release, harness.Adapter, error) {
	l, err := plugins.Look(ctx)
	if err != nil {
		return harness.Release{}, nil, fmt.Errorf("couldn't look for it: %w", err)
	}
	rel, err := l.Of(name)
	if err == nil && rel.Version == "" {
		err = fmt.Errorf("there's no coding agent %q", name)
	}
	if err != nil {
		return rel, nil, err
	}
	a, err := l.Get(ctx, m.c.Home, name, rel.Version)
	if err != nil {
		return rel, nil, err
	}
	return rel, a, nil
}

// Drop takes one that no agent is off the list, with the copy of its program
// that agentyard made, and a script of the user's own.
func (m *Manager) Drop(ctx context.Context, name string) error {
	a, ok := harness.Get(name)
	if !ok || !m.has(name) {
		return fmt.Errorf("there's no coding agent %q here", name)
	}
	label := a.Info().Label
	if slices.Contains(m.needs(), name) {
		return fmt.Errorf("an agent of yours is %s: remove the agent first, or have it be another", label)
	}
	m.mu.Lock()
	busy := m.doing == name || m.doing == harness.PluginOf(name)
	m.mu.Unlock()
	if busy {
		return fmt.Errorf("%s is being checked: try again once that's done", label)
	}
	if m.c.Remove != nil {
		if err := m.c.Remove(ctx, name); err != nil {
			return err
		}
	}
	plug := harness.PluginOf(name)
	m.change(plug, func(r *record) { *r = record{} })
	m.change(name, func(r *record) { *r = record{} })
	if err := m.put(false, name); err != nil {
		return err
	}
	plugins.Drop(m.c.Home, name, m.c.Agents()[plug])
	m.changed()
	return nil
}

// ---- the user's own script

// Files are the files of the plugin of name that's in use, for the user to
// change.
func (m *Manager) Files(name string) (map[string][]byte, error) {
	a, ok := harness.Get(name)
	l, lua := a.(*luaharness.Adapter)
	if !ok || !lua {
		return nil, fmt.Errorf("there's no coding agent %q here", name)
	}
	return l.Files()
}

// Write has name be the user's own files from now on: agents get them at their
// next start, and no published one takes their place until Restore.
func (m *Manager) Write(name string, files map[string][]byte) error {
	return m.writeAt(name, files, m.c.Now())
}

func (m *Manager) writeAt(name string, files map[string][]byte, at time.Time) error {
	a, err := plugins.Made(name, files, func(version int) string { return fmt.Sprintf("%d.%d", version, at.Unix()) })
	if err != nil {
		return err
	}
	if err := plugins.Keep(m.c.Home, name, a.Script(), files); err != nil {
		return err
	}
	if _, ok := harness.Get(name); !ok {
		harness.Put(name, a)
	}
	rel := harness.Release{Version: a.Script(), Sums: map[string]string{"files": luaharness.Fingerprint(files)}}
	t, ok := get(harness.PluginOf(name))
	if !ok {
		return fmt.Errorf("%s is no plugin", name)
	}
	m.change(t.Name, func(r *record) {
		r.Failed = nil
		r.remember(rel)
		r.use(t, rel)
		r.Kept, r.Own, r.KeptAt = true, true, at.Round(0)
	})
	if t, _ := get(t.Name); t.inUse() != rel.Version {
		return errors.New("it can't be used: agentyard's log says why")
	}
	if err := m.put(true, name); err != nil {
		return err
	}
	m.changed()
	return nil
}

// Restore has name be the published one again, or what agentyard comes with if
// that can't be asked for now.
func (m *Manager) Restore(ctx context.Context, name string) error {
	return m.restoreAt(ctx, name, m.c.Now())
}

func (m *Manager) restoreAt(ctx context.Context, name string, at time.Time) error {
	plug := harness.PluginOf(name)
	m.mu.Lock()
	own := m.rec(plug).Own
	m.mu.Unlock()
	if !own {
		return fmt.Errorf("%s isn't your own version", name)
	}
	rel, _, err := m.published(ctx, name)
	if err != nil {
		if plugins.Own(name) == nil {
			return err
		}
		rel = harness.Release{} // the next look gets it
	}
	m.change(plug, func(r *record) { *r = record{InUse: rel, KeptAt: at.Round(0)} })
	m.prune(plug)
	return nil
}

// ---- which version

// Set has agents be version of the coding agent name from their next start,
// and stay on it: one that passed here at once, another once it has. Where no
// agent is one yet, it's got when one first is. "" is the newest that works
// again.
func (m *Manager) Set(ctx context.Context, name, version string) error {
	t, ok := get(name)
	if !ok || t.Of != "" || t.Newest == nil || !m.has(t.Name) {
		return fmt.Errorf("there's no coding agent %q here", name)
	}
	at := m.c.Now()
	if version == "" {
		return m.unpin(t, at)
	}
	rel, err := m.release(ctx, t, version)
	if err != nil {
		return err
	}
	return m.want(t, rel, at)
}

func (m *Manager) unpin(t Tool, at time.Time) error {
	m.change(t.Name, func(r *record) { r.Want, r.KeptAt = nil, at.Round(0); r.forgive() })
	return m.Choose(t.Name, "")
}

// release is what's published of one version.
func (m *Manager) release(ctx context.Context, t Tool, version string) (harness.Release, error) {
	m.mu.Lock()
	all := append(m.rec(t.Name).releases(), t.BuiltIn)
	m.mu.Unlock()
	for _, rel := range all {
		if rel.Version == version || harness.Plain(rel.Version) == version {
			return rel, nil
		}
	}
	if err := harness.CheckVersion(version); err != nil {
		return harness.Release{}, err
	}
	if t.Release == nil {
		return harness.Release{}, fmt.Errorf("its publisher gives only the newest %s: %s can't be had any more", t.Label, version)
	}
	rel, err := t.Release(ctx, m.c.Fetch, version)
	if s, ok := errors.AsType[*StatusError](err); ok && strings.HasPrefix(s.Status, "404") {
		return rel, fmt.Errorf("there's no %s %s", t.Label, version)
	}
	if err == nil {
		err = t.check(rel)
	}
	if err == nil && harness.Plain(rel.Version) != harness.Plain(version) {
		err = fmt.Errorf("it's %s", rel.Version)
	}
	if err != nil {
		return rel, fmt.Errorf("looking for %s %s: %w", t.Label, version, err)
	}
	return rel, nil
}

// want has agents stay on rel.
func (m *Manager) want(t Tool, rel harness.Release, at time.Time) error {
	if harness.Older(rel.Version, t.Min) {
		return fmt.Errorf("agentyard runs %s from %s on, not %s", t.Label, t.Min, harness.Plain(rel.Version))
	}
	m.mu.Lock()
	_, passed := m.rec(t.Name).passed(t, rel.Version)
	ran := len(m.rec(t.Name).Worked) > 0
	m.mu.Unlock()
	_, used := m.used()[t.Name]
	if !passed && ran && used {
		m.change(t.Name, func(r *record) { r.Want, r.KeptAt, r.Note = &rel, at.Round(0), ""; r.forgive() })
		m.ask(t.Name, true, nil)
		return nil
	}
	m.change(t.Name, func(r *record) {
		r.forgive()
		if r.Failed != nil && r.Failed.Version == rel.Version {
			r.Failed = nil
		}
		r.use(t, rel)
		r.Want, r.Kept, r.KeptAt = nil, true, at.Round(0)
	})
	return nil
}

// forgive forgets that one the user chose didn't pass: they chose again.
func (r *record) forgive() {
	if r.Failed != nil && r.Failed.Chosen {
		r.Failed = nil
	}
}

// ---- for the user to see

// Listed is a coding agent that the user has.
type Listed struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	About string `json:"about,omitempty"`
	// Program is its version, as Status says it, with its plugin's.
	Program Status `json:"program"`
	// Ran: an agent here has been one, so its program is here. Any: each
	// version can be chosen, not only those in Choices.
	Ran bool `json:"ran,omitempty"`
	Any bool `json:"any,omitempty"`
	// Wanted is the version that the user chose and that isn't in use yet.
	Wanted string `json:"wanted,omitempty"`
	// Own: its script is the user's own. Broken is what's wrong with it.
	Own    bool   `json:"own,omitempty"`
	Broken string `json:"broken,omitempty"`
	// What it is for people who choose.
	pluginindex.HarnessSummary
}

// Listed are those on the list, in the order new agents are offered them.
func (m *Manager) Listed() []Listed {
	out := []Listed{}
	for _, a := range harness.All() {
		t := toolOf(a)
		m.mu.Lock()
		r := m.rec(t.Name)
		busy := func(name string) bool { return m.doing == name || m.asked[name] != nil }
		x := Listed{Name: t.Name, Label: t.Label, Program: statusOf(t, r, busy(t.Name)), Ran: len(r.Worked) > 0, Any: t.Release != nil}
		if r.Want != nil {
			x.Wanted = r.Want.Version
		}
		if p, ok := pluginOf(a); ok {
			pr := m.rec(p.Name)
			s := statusOf(p, pr, busy(p.Name))
			x.Program.Plugin, x.Own = &s, pr.Own
		}
		m.mu.Unlock()
		if l, ok := a.(*luaharness.Adapter); ok {
			if err := l.Load(); err != nil {
				x.Broken = err.Error()
			}
			x.About, x.HarnessSummary = plugins.Says(l)
		}
		out = append(out, x)
	}
	return out
}

// Shared is a coding agent that can be added.
type Shared struct {
	pluginindex.Plugin
	// Here: agentyard comes with it, so adding it needs no network.
	Here bool `json:"here,omitempty"`
}

// Library is what there is, with what's on the list already.
type Library struct {
	From  string             `json:"from"`            // what they're from, if Fixed
	Fixed bool               `json:"fixed,omitempty"` // by AGENTYARD_HARNESSES
	Repos []pluginindex.Repo `json:"repos,omitempty"`
	List  []Shared           `json:"list"`
	Error string             `json:"error,omitempty"` // why there may be more
}

// Library lists what's published, and what agentyard comes with. now looks again even if that was just done.
func (m *Manager) Library(ctx context.Context, now bool) Library {
	out := Library{From: plugins.Repo, List: []Shared{}}
	if at, fixed := plugins.From(); fixed {
		out.From, out.Fixed = at[0].At, true
	}
	if now {
		plugins.Forget()
	}
	var all []pluginindex.Plugin
	if l, err := plugins.Look(ctx); err != nil {
		out.Error = err.Error()
	} else {
		all, out.Error, out.Repos = l.List(), strings.Join(l.Broken(), "\n"), l.Repos()
	}
	repos, _ := pluginindex.ReposOf(m.c.Home, pluginindex.Harness)
	if !out.Fixed {
		out.Repos = repos.All(plugins.Repo, out.Repos)
	}
	for _, p := range plugins.Shipped() {
		if (out.Fixed || !repos.NotOurs) && !slices.ContainsFunc(all, func(x pluginindex.Plugin) bool { return x.Name == p.Name }) {
			all = append(all, p)
		}
	}
	for _, p := range all {
		out.List = append(out.List, Shared{p, plugins.Own(p.Name) != nil && p.From == ""})
	}
	slices.SortFunc(out.List, func(a, b Shared) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// LookAll looks now for newer ones of all that are on the list, and of the
// programs that agents here have.
func (m *Manager) LookAll() {
	plugins.Forget()
	used := m.used()
	for _, a := range harness.All() {
		name := a.Info().Name
		m.ask(harness.PluginOf(name), true, nil)
		if _, ok := used[name]; ok {
			m.ask(name, true, nil)
		}
	}
}

// ---- the user's other machines

// Choice is what the user chose of one coding agent, for the machines that
// this one connects to: there's one list and one version for all of them.
type Choice struct {
	Name string `json:"name"`
	// Version is the one to stay on (nil: the newest that works), chosen At.
	Version *harness.Release `json:"version,omitempty"`
	At      time.Time        `json:"at,omitzero"`
	// Files are the user's own script's (nil: the published one), written
	// WrittenAt.
	Files     map[string][]byte `json:"files,omitempty"`
	WrittenAt time.Time         `json:"written_at,omitzero"`
}

// Choices are this machine's.
func (m *Manager) Choices() []Choice {
	var out []Choice
	for _, name := range harness.Names() {
		m.mu.Lock()
		r, p := *m.rec(name), *m.rec(harness.PluginOf(name))
		m.mu.Unlock()
		c := Choice{Name: name, At: r.KeptAt, WrittenAt: p.KeptAt}
		switch {
		case r.Want != nil:
			c.Version = r.Want
		case r.Kept:
			c.Version = &r.InUse
		}
		if p.Own {
			var err error
			if c.Files, err = m.Files(name); err != nil {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// Follow does here what the user chose on another machine, unless they chose
// something here since. What's only here stays. Its error is of all that
// couldn't be done.
func (m *Manager) Follow(ctx context.Context, all []Choice) error {
	var errs []error
	for _, c := range all {
		if err := m.followOne(ctx, c); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) followOne(ctx context.Context, c Choice) error {
	if !pluginindex.IsName(c.Name) {
		return errors.New("that's no name of a coding agent")
	}
	m.mu.Lock()
	r, p := *m.rec(c.Name), *m.rec(harness.PluginOf(c.Name))
	m.mu.Unlock()
	if c.WrittenAt.After(p.KeptAt) {
		if c.Files != nil {
			if err := m.writeAt(c.Name, c.Files, c.WrittenAt); err != nil {
				return err
			}
		} else if p.Own {
			if err := m.restoreAt(ctx, c.Name, c.WrittenAt); err != nil {
				return err
			}
		}
	}
	if !m.has(c.Name) {
		if err := m.Add(ctx, c.Name); err != nil {
			return err
		}
	}
	if !c.At.After(r.KeptAt) {
		return nil
	}
	t, ok := get(c.Name)
	if !ok || t.Newest == nil {
		return nil
	}
	if c.Version == nil {
		return m.unpin(t, c.At)
	}
	if err := t.check(*c.Version); err != nil {
		return err
	}
	return m.want(t, *c.Version, c.At)
}

// errFixed: the environment says where plugins are from.
var errFixed = errors.New("agentyard was started with " + plugins.EnvFrom + ", which says where coding agents come from: start it without that first")

// AddRepo has coding agents come from the repository at too, or from
// agentyard's own again.
func (m *Manager) AddRepo(ctx context.Context, at string) error {
	if _, fixed := plugins.From(); fixed {
		return errFixed
	}
	err := pluginindex.AddRepo(m.c.Home, pluginindex.Harness, plugins.Repo, at, func(at string) error {
		list, broken, err := plugins.Source{At: pluginindex.ListOf(at), Repo: at}.List(ctx)
		if err != nil {
			return pluginindex.Explain(at, err)
		}
		if len(list) == 0 {
			return errors.New(strings.Join(append([]string{pluginindex.Called(at) + " has no coding agent"}, broken...), "\n"))
		}
		return nil
	})
	if err == nil {
		m.elsewhere()
	}
	return err
}

// DropRepo has none come from it any more. One that the user has from it stays
// as it is, or is another repository's if that has it too.
func (m *Manager) DropRepo(at string) error {
	if _, fixed := plugins.From(); fixed {
		return errFixed
	}
	err := pluginindex.DropRepo(m.c.Home, pluginindex.Harness, plugins.Repo, at)
	if err == nil {
		m.elsewhere()
	}
	return err
}

// Repos are those the user chose, for the machines this one dials.
func (m *Manager) Repos() (pluginindex.Repos, error) {
	return pluginindex.ReposOf(m.c.Home, pluginindex.Harness)
}

// FollowRepos has coding agents come from where those of the computer from do,
// besides where they come from here.
func (m *Manager) FollowRepos(from string, r pluginindex.Repos) error {
	changed, err := pluginindex.TellRepos(m.c.Home, from, r)
	if changed && err == nil {
		m.elsewhere()
	}
	return err
}

// elsewhere looks at once at what the repositories there are now have.
func (m *Manager) elsewhere() {
	plugins.Forget()
	for _, n := range harness.Names() {
		if m.has(n) {
			m.ask(harness.PluginOf(n), false, nil)
		}
	}
	m.shown()
}
