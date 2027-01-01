package versions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
)

// A harness's plugin (internal/harness/plugins) is looked after like its
// program, under a name of its own (harness.PluginOf), and the two are tried
// together: a new plugin with the program in use, a new program with the
// plugin in use, and if that fails, both new. What's in the record for a
// plugin is as for a program; its version is its script's (harness.ScriptOf).

// checkPlugin is the check that a plugin which can't be used didn't pass.
const checkPlugin = "it's a plugin agentyard can use"

// pluginOf is the tool that a's plugin is (false: a is no plugin).
func pluginOf(a harness.Adapter) (Tool, bool) {
	if harness.ScriptOf(a) == "" {
		_, stub := a.(*luaharness.Adapter) // plugins.Gone's
		if !stub {
			return Tool{}, false
		}
	}
	in := a.Info()
	t := Tool{Name: harness.PluginOf(in.Name), Label: in.Label + "'s plugin", Of: in.Name, How: "with the " + in.Label + " in use",
		Newest: func(ctx context.Context, _ harness.Fetch) (harness.Release, error) { return newestPlugin(ctx, in.Name) },
		take:   func(version string) error { return plugins.Take(in.Name, version) },
		has:    func(version string) bool { return plugins.Has(in.Name, version) },
	}
	if o := plugins.Own(in.Name); o != nil {
		files, _ := o.Files()
		t.BuiltIn = harness.Release{Version: o.Script(), Sums: map[string]string{"files": luaharness.Fingerprint(files)}}
	}
	return t, true
}

func newestPlugin(ctx context.Context, name string) (harness.Release, error) {
	l, err := plugins.Look(ctx)
	if err != nil {
		return harness.Release{}, err
	}
	rel, err := l.Of(name)
	if err == nil && rel.Version == "" { // it's not there (any more): the one in use stays
		a, _ := harness.Get(name)
		return harness.Release{Version: harness.ScriptOf(a), Sums: map[string]string{}}, nil
	}
	return rel, err
}

// partner is what t is tried with: a program's plugin, or a plugin's program.
func partner(t Tool) (Tool, bool) {
	if t.Of != "" {
		return get(t.Of)
	}
	if _, ok := harness.Get(t.Name); !ok {
		return Tool{}, false
	}
	return get(harness.PluginOf(t.Name))
}

// register has there be the harnesses that recs knows of and agentyard doesn't
// come with: each is its plugin.
func register(recs map[string]*record) {
	for name, r := range recs {
		h, ok := harness.IsPlugin(name)
		if _, here := harness.Get(h); !ok || here || r == nil {
			continue
		}
		try := append([]string{r.InUse.Version, r.Before.Version}, r.Worked...)
		for _, p := range r.Passed {
			try = append(try, p.Version)
		}
		if !slices.ContainsFunc(try, func(v string) bool { return v != "" && plugins.Take(h, v) == nil }) {
			plugins.Gone(h)
		}
	}
}

// take has this process use r's plugin. What's damaged, or was made for a
// newer agentyard, gives way to the last one that worked, and that to
// agentyard's own. So does one that's older than agentyard's own, unless the
// user chose it.
func (r *record) take(t Tool) {
	if r.InUse.Version != "" && !r.Kept && harness.Older(r.InUse.Version, t.BuiltIn.Version) {
		r.remember(r.InUse)
		r.InUse = harness.Release{}
	}
	if use := r.InUse.Version; use != "" {
		if t.take(use) == nil {
			return
		}
		r.Kept, r.Next = false, r.Looked // it's got again, if it's still the newest
		try := slices.Clone(r.Worked)
		slices.Reverse(try)
		for _, v := range append(try, r.choices(t)...) {
			if rel, ok := r.passed(t, v); ok && v != use && !harness.Older(v, t.BuiltIn.Version) && t.take(v) == nil {
				r.InUse = rel
				return
			}
		}
		r.InUse = harness.Release{}
	}
	if t.take("") != nil {
		plugins.Gone(t.Of)
	}
}

// install gets version of t here, and gives its program; a plugin has none.
func (m *Manager) install(ctx context.Context, rep *progress.Reporter, t Tool, version string) (string, error) {
	if t.Of == "" {
		return m.c.Install(ctx, rep, t.Name, version)
	}
	if a, ok := harness.At(t.Of, version); ok && harness.ScriptOf(a) == version {
		if l, ok := a.(*luaharness.Adapter); ok && l.Load() == nil {
			return "", nil
		}
	}
	l, err := plugins.Look(ctx)
	if err != nil {
		return "", err
	}
	_, err = l.Get(ctx, m.c.Home, t.Of, version)
	return "", err
}

// tryOnce tries version of t, whose program is bin, with its partner as it's
// in use.
func (m *Manager) tryOnce(ctx context.Context, t Tool, version, bin string) (Result, error) {
	if t.Of == "" {
		return m.c.Try(ctx, t.Name, bin)
	}
	prog, ok := get(t.Of)
	if !ok || !m.tries(prog) {
		return Result{}, nil
	}
	bin, err := m.c.Install(ctx, nil, prog.Name, prog.inUse())
	if err != nil {
		return Result{}, fmt.Errorf("installing %s: %w", prog.Label, err)
	}
	return m.pair(ctx, prog.Name, prog.inUse(), bin, version)
}

// tries reports whether a plugin of prog is tried before it's used: once an
// agent ran it here. Before that its program isn't here, and is tried with the
// plugin when it's got.
func (m *Manager) tries(prog Tool) bool {
	if m.c.TryWith == nil {
		return false
	}
	_, used := m.used()[prog.Name]
	m.mu.Lock()
	defer m.mu.Unlock()
	return used && len(m.rec(prog.Name).Worked) > 0
}

// pair tries a program with a plugin.
func (m *Manager) pair(ctx context.Context, name, version, bin, script string) (Result, error) {
	a, ok := harness.At(name, script)
	if !ok || harness.ScriptOf(a) != script {
		return Result{}, fmt.Errorf("its plugin, %s, isn't here", harness.Plain(script))
	}
	if min := a.Info().MinVersion; harness.Older(version, min) {
		return Result{Failed: "it works with the version in use", Why: fmt.Sprintf("it needs %s %s, and %s is in use", a.Info().Label, min, harness.Plain(version))}, nil
	}
	return m.c.TryWith(ctx, name, bin, script)
}

// both tries rel of t, which didn't pass with its partner as it's in use, with
// the partner's newest. ok is false when there's none that's newer.
func (m *Manager) both(ctx context.Context, q *ask, t Tool, rel harness.Release, bin string) (o Tool, orel harness.Release, res Result, ok bool, err error) {
	o, ok = partner(t)
	if !ok || m.c.TryWith == nil {
		return o, orel, res, false, nil
	}
	if t.Of != "" { // what there is of its program, and how to get that, is the new plugin's to say
		a, known := harness.At(t.Of, rel.Version)
		if !known || harness.ScriptOf(a) != rel.Version || a.Info().Newest == nil {
			return o, orel, res, false, nil
		}
		o = toolOf(a)
	}
	if orel, err = o.Newest(ctx, m.c.Fetch); err == nil {
		err = o.check(orel)
	}
	m.mu.Lock()
	kept := m.rec(o.Name).Kept
	m.mu.Unlock()
	if err != nil || kept || !harness.Older(o.inUse(), orel.Version) {
		return o, orel, res, false, nil // what it's tried with isn't what's wrong with it
	}
	var obin string
	if t.Of != "" && m.c.InstallWith != nil {
		harness.Know(o.Name, orel)
		obin, err = m.c.InstallWith(ctx, q.report(), o.Name, orel.Version, rel.Version)
	} else {
		obin, err = m.install(ctx, q.report(), o, orel.Version)
	}
	if err != nil {
		return o, orel, res, false, nil
	}
	name, version, script := t.Name, rel.Version, orel.Version
	if t.Of != "" {
		name, version, script, bin = o.Name, orel.Version, rel.Version, obin
	}
	q.report().Start(name, "trying it with "+o.Label+" "+harness.Plain(orel.Version)+" too", nil)
	done, err := m.turn(ctx)
	if err != nil {
		return o, orel, res, false, err
	}
	defer done()
	res, err = m.pair(ctx, name, version, bin, script)
	if ctx.Err() == nil && (err != nil || res.Failed != "") {
		res, err = m.pair(ctx, name, version, bin, script)
	}
	return o, orel, res, true, err
}

// with is the newest known version of t's partner: what t failed with. Once
// there's another, it's tried again. Callers hold mu.
func (m *Manager) with(t Tool) string {
	o, ok := partner(t)
	if !ok {
		return ""
	}
	if r := m.recs[o.Name]; r != nil && harness.Older(o.inUse(), r.Newest.Version) {
		return r.Newest.Version
	}
	return o.inUse()
}

// follow has t's partner o used as it goes with t. If there's another t than
// there was, it's looked at again when it failed with that one, or t comes with
// a newer version of it. Callers hold mu.
func (m *Manager) follow(t, o Tool, changed bool) {
	r := m.rec(o.Name)
	if changed && (r.Failed != nil && r.Failed.With != "" && r.Failed.With != m.with(o) || harness.Older(o.inUse(), o.BuiltIn.Version)) {
		r.Next = r.Looked
	}
	r.apply(o) // it may not run with the version it had
}

// discover has the harnesses that there's a plugin of and agentyard doesn't
// come with be there like the others. Nothing of one is installed.
func (m *Manager) discover(ctx context.Context) {
	l, err := plugins.Look(ctx)
	if err != nil {
		return // said where its own plugins are looked at
	}
	for _, name := range l.Names() {
		if _, here := harness.Get(name); here {
			continue
		}
		rel, err := l.Of(name)
		if err != nil || rel.Version == "" || m.bad[rel.Version] {
			continue
		}
		a, err := l.Get(ctx, m.c.Home, name, rel.Version)
		if err != nil {
			m.c.Log.Warn("there's a plugin of a new coding agent, which can't be used", "name", name, "error", err.Error())
			if _, ok := errors.AsType[*plugins.Bad](err); ok {
				if m.bad == nil {
					m.bad = map[string]bool{}
				}
				m.bad[rel.Version] = true
			}
			continue
		}
		harness.Put(name, a)
		now := m.c.Now()
		m.change(harness.PluginOf(name), func(r *record) {
			r.InUse, r.Newest, r.Looked, r.Next = rel, rel, now, now.Add(lookEvery)
		})
		m.c.Log.Info("agentyard can run " + a.Info().Label + " now")
	}
}

// dropPlugins removes the plugins of t that nothing uses. All that passed stay:
// each is small, and only the newest can be got again.
func (m *Manager) dropPlugins(t Tool) {
	m.mu.Lock()
	r := m.rec(t.Name)
	keep := []string{t.inUse(), r.Newest.Version}
	for _, rel := range r.releases() {
		keep = append(keep, rel.Version)
	}
	m.mu.Unlock()
	keep = append(append(keep, r.Worked...), m.c.Agents()[t.Name]...)
	plugins.Drop(m.c.Home, t.Of, keep)
	if m.c.Prune != nil {
		m.c.Prune(t.Name, keep)
	}
}

// write writes the record. Callers hold mu.
func (m *Manager) write() error {
	b, err := json.MarshalIndent(m.recs, "", "  ")
	if err != nil {
		return err
	}
	return sys.WriteAtomic(filepath.Join(m.c.Home, File), append(b, '\n'), 0o600)
}

// PluginText says which plugin a harness is run with, and how that is, in a
// line ("": nothing says).
func (s Status) PluginText() string {
	if s.Plugin == nil {
		return ""
	}
	return "its plugin, which agentyard runs it with: " + cmp.Or(harness.Plain(s.Plugin.Version), "none") + ", " + s.Plugin.Text()
}
