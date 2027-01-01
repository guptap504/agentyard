package plugins

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/pluginindex"
)

// Latest is what the source has now.
type Latest struct {
	from   Source
	list   []pluginindex.Plugin
	broken []string
}

// The list is asked for once for all harnesses that are looked at together.
var looked struct {
	sync.Mutex
	at   time.Time
	from string
	last *Latest
}

const lookedFor = time.Minute

// Look asks the source in use, unless it just was.
func Look(ctx context.Context) (*Latest, error) {
	from := From()
	looked.Lock()
	defer looked.Unlock()
	if l := looked.last; l != nil && !from.Local() && looked.from == from.At && time.Since(looked.at).Abs() < lookedFor {
		return l, nil
	}
	list, broken, err := from.List(ctx)
	if err != nil {
		return nil, err
	}
	looked.last, looked.from, looked.at = &Latest{from, list, broken}, from.At, time.Now()
	return looked.last, nil
}

// Forget has the next Look ask again.
func Forget() {
	looked.Lock()
	defer looked.Unlock()
	looked.last = nil
}

// List is all it has. What a clone's say of themselves is read for it.
func (l *Latest) List() []pluginindex.Plugin {
	if !l.from.Local() {
		return l.list
	}
	out := slices.Clone(l.list)
	all, _, _ := readFolder(l.from.At)
	for i := range out {
		for _, o := range all {
			if o.entry.Name == out[i].Name && !out[i].Newer {
				describe(&out[i], o.adapter)
			}
		}
	}
	return out
}

// Shipped are those that agentyard comes with, as the list would have them.
func Shipped() []pluginindex.Plugin {
	var out []pluginindex.Plugin
	for _, a := range own() {
		out = append(out, Entry(a))
	}
	return out
}

// Entry is a as the list would have it, without its files.
func Entry(a *luaharness.Adapter) pluginindex.Plugin {
	p := pluginindex.Plugin{Name: a.Name(), Kind: pluginindex.Harness, API: a.API(), Version: a.Version(), Title: a.Name()}
	describe(&p, a)
	return p
}

func describe(p *pluginindex.Plugin, a *luaharness.Adapter) {
	d, err := a.Declared()
	if err != nil {
		return
	}
	about, says := Says(a)
	p.Title, p.About, p.Harness = cmp.Or(d.Title, p.Name), about, &says
}

// Says is what a plugin says of itself: what it is, and in short what it uses.
func Says(a *luaharness.Adapter) (about string, s pluginindex.HarnessSummary) {
	d, err := a.Declared()
	if err != nil {
		return "", s
	}
	s.Hosts, s.Isolations = d.Hosts, a.Info().Isolations
	for _, n := range d.Reads.Items {
		s.Logins = append(s.Logins, n+" in the system's keychain")
	}
	s.Logins = append(s.Logins, d.Reads.Files...)
	for _, n := range d.Reads.Keys {
		s.Logins = append(s.Logins, "$"+n)
	}
	for _, n := range d.Reads.Commands {
		s.Logins = append(s.Logins, "what "+n+" says")
	}
	return d.About, s
}

// Names are the harnesses it has a plugin of that can be used here.
func (l *Latest) Names() (out []string) {
	for _, p := range l.list {
		if !p.Newer {
			out = append(out, p.Name)
		}
	}
	return out
}

// Broken says what's wrong with those that can't be used.
func (l *Latest) Broken() []string { return l.broken }

// Held is why there's a newer one that can't be had yet.
type Held struct{ Why string }

func (e *Held) Error() string { return e.Why }

// Of is the plugin of name it has, as a version to keep (no version: none).
func (l *Latest) Of(name string) (harness.Release, error) {
	for _, p := range l.list {
		if p.Name != name {
			continue
		}
		if p.Newer {
			return harness.Release{}, &Held{fmt.Sprintf("version %d needs a newer agentyard", p.Version)}
		}
		fp := fingerprint(p)
		rel := harness.Release{Version: luaharness.Key(strconv.Itoa(p.Version), fp), Sums: map[string]string{"files": fp}}
		if l.from.Local() {
			rel.Version = l.worked(p, fp)
		}
		return rel, nil
	}
	for _, b := range l.broken {
		if after, ok := strings.CutPrefix(b, name+": "); ok {
			return harness.Release{}, &Held{"the newest can't be used: " + after}
		}
	}
	return harness.Release{}, nil
}

// worked names a plugin of a folder that's being worked on: one that changed
// is a newer one, though it still says the same version.
func (l *Latest) worked(p pluginindex.Plugin, fp string) string {
	key := luaharness.Key(strconv.Itoa(p.Version), fp)
	a, ok := harness.Get(p.Name)
	if !ok {
		return key
	}
	have := harness.ScriptOf(a)
	if strings.HasSuffix(have, "-"+fp[:12]) {
		return have
	}
	if v, _, _ := strings.Cut(have, "-"); harness.Older(v, strconv.Itoa(p.Version)) {
		return key
	}
	at := time.Now()
	if all, _, err := readFolder(l.from.At); err == nil {
		for _, o := range all {
			if o.entry.Name == p.Name {
				at = o.at
			}
		}
	}
	return luaharness.Key(fmt.Sprintf("%d.%d", p.Version, at.Unix()), fp)
}

// fingerprint is luaharness.Fingerprint, of files that only the list tells of.
func fingerprint(p pluginindex.Plugin) string {
	sums := map[string]string{}
	for _, f := range p.Files {
		sums[f.Path] = f.SHA256
	}
	return luaharness.FingerprintOf(sums)
}

// Bad is a plugin that can't be used: not how it was got, but what it is.
type Bad struct{ Why error }

func (e *Bad) Error() string { return e.Why.Error() }
func (e *Bad) Unwrap() error { return e.Why }

// Made is the plugin of name that files are, checked to be one that can be used
// beside the harnesses there are. key names its script, by the version it says;
// with none of a hash, that's put after it.
func Made(name string, files map[string][]byte, key func(version int) string) (*luaharness.Adapter, error) {
	if !pluginindex.IsName(name) {
		return nil, &Bad{errors.New("a name is lower case letters, digits and _, and begins with a letter")}
	}
	if len(files) > maxFiles {
		return nil, &Bad{fmt.Errorf("it has %d files, and may have %d", len(files), maxFiles)}
	}
	for n, b := range files {
		if !pluginindex.IsFile(n) {
			return nil, &Bad{fmt.Errorf("a file can't be named %q", n)}
		}
		if len(b) > maxFile {
			return nil, &Bad{fmt.Errorf("%s is over %d KB", n, maxFile>>10)}
		}
	}
	a := luaharness.New(name, luaharness.MemFS(files))
	script := key(max(a.Version(), 0))
	if !IsScript(script) {
		script = luaharness.Key(script, luaharness.Fingerprint(files))
	}
	a.Named(script).Others = harness.ByName
	if a.API() > luaharness.API {
		return nil, &Bad{ErrNewer}
	}
	if err := a.Check(harness.ByName()); err != nil {
		return nil, &Bad{err}
	}
	if rank := a.Info().Rank; Own(name) == nil {
		if d := harness.Default(); d != nil && d.Info().Name != name && rank <= d.Info().Rank {
			return nil, &Bad{fmt.Errorf("its rank, %d, would have new agents be it, and not %s", rank, d.Info().Label)}
		}
	}
	return a, nil
}

// Get gets the script named version of name into h, and checks that it's one
// that can be used beside the harnesses there are. Nothing uses it yet.
func (l *Latest) Get(ctx context.Context, h, name, version string) (*luaharness.Adapter, error) {
	for _, p := range l.list {
		fp := fingerprint(p)
		if p.Name != name || !strings.HasSuffix(version, "-"+fp[:12]) {
			continue
		}
		files, err := l.from.Files(ctx, p)
		if err != nil {
			return nil, err
		}
		a, err := Made(name, files, func(v int) string { return version })
		if err != nil {
			return nil, err
		}
		if v := a.Version(); v != p.Version {
			return nil, &Bad{fmt.Errorf("its script says version %d, and the list %d", v, p.Version)}
		}
		return a, Keep(h, name, version, files)
	}
	// One from before: it's here, or it can't be had.
	return Open(h, name, version)
}
