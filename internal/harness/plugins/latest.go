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

// Latest is what the sources have now, in their order.
type Latest struct{ parts []part }

// part is one source's.
type part struct {
	from   Source
	list   []pluginindex.Plugin
	broken []string
	err    error // it couldn't be asked
}

// The lists are asked for once for all harnesses that are looked at together.
var looked struct {
	sync.Mutex
	at   time.Time
	from []Source
	last *Latest
}

const lookedFor = time.Minute

// Look asks the sources in use, unless they just were. It's an error if none
// of them answers.
func Look(ctx context.Context) (*Latest, error) {
	from, _ := From()
	looked.Lock()
	defer looked.Unlock()
	local := slices.ContainsFunc(from, Source.Local)
	if l := looked.last; l != nil && !local && slices.Equal(looked.from, from) && time.Since(looked.at).Abs() < lookedFor {
		return l, nil
	}
	l := &Latest{parts: make([]part, len(from))}
	var wg sync.WaitGroup
	for i, s := range from {
		wg.Go(func() {
			list, broken, err := s.List(ctx)
			l.parts[i] = part{s, list, broken, err}
		})
	}
	wg.Wait()
	var errs []error
	for _, p := range l.parts {
		if p.err != nil {
			errs = append(errs, p.why())
		}
	}
	if len(errs) > 0 && len(errs) == len(from) {
		return nil, errors.Join(errs...)
	}
	looked.last, looked.from, looked.at = l, from, time.Now()
	if len(errs) > 0 {
		looked.last = nil // it's asked again
	}
	return l, nil
}

// why is its error, with what it's of if that isn't agentyard's own.
func (p part) why() error {
	if p.from.Repo == "" {
		return p.err
	}
	return pluginindex.Explain(p.from.Repo, p.err)
}

// Forget has the next Look ask again.
func Forget() {
	looked.Lock()
	defer looked.Unlock()
	looked.last = nil
}

// List is all there are, each once. What a clone's say of themselves is read
// for it.
func (l *Latest) List() (out []pluginindex.Plugin) {
	seen := map[string]bool{}
	for _, part := range l.parts {
		var all []*one
		if part.from.Local() {
			all, _, _ = readFolder(part.from.At)
		}
		for _, p := range part.list {
			if seen[p.Name] {
				continue
			}
			seen[p.Name] = true
			for _, o := range all {
				if o.entry.Name == p.Name && !p.Newer {
					describe(&p, o.adapter)
				}
			}
			p.From = part.from.Repo
			out = append(out, p)
		}
	}
	return out
}

// Repos says how it goes with each source.
func (l *Latest) Repos() (out []pluginindex.Repo) {
	for _, p := range l.parts {
		r := pluginindex.Repo{At: p.from.Repo, Has: len(p.list)}
		if r.At == "" {
			r.At, r.Ours = Repo, true
		}
		if p.err != nil {
			r.Error = p.why().Error()
		} else {
			r.Error = strings.Join(p.broken, "\n")
		}
		out = append(out, r)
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

// Names are the harnesses there's a plugin of that can be used here.
func (l *Latest) Names() (out []string) {
	for _, part := range l.parts {
		for _, p := range part.list {
			if !p.Newer && !slices.Contains(out, p.Name) {
				out = append(out, p.Name)
			}
		}
	}
	return out
}

// Broken says what's wrong with those that can't be used, and with the sources.
func (l *Latest) Broken() (out []string) {
	for _, p := range l.parts {
		out = append(out, p.broken...)
		if p.err != nil {
			out = append(out, p.why().Error())
		}
	}
	return out
}

// Held is why there's a newer one that can't be had yet.
type Held struct{ Why string }

func (e *Held) Error() string { return e.Why }

// Of is the plugin of name there is, as a version to keep (no version: none).
func (l *Latest) Of(name string) (harness.Release, error) {
	for _, part := range l.parts {
		if part.err != nil {
			if part.from.Repo == cameFrom(name) { // another's isn't taken for it
				return harness.Release{}, part.why()
			}
			continue
		}
		for _, p := range part.list {
			if p.Name != name {
				continue
			}
			if p.Newer {
				return harness.Release{}, &Held{fmt.Sprintf("version %d needs a newer agentyard", p.Version)}
			}
			fp := fingerprint(p)
			rel := harness.Release{Version: luaharness.Key(strconv.Itoa(p.Version), fp), Sums: map[string]string{"files": fp}, From: part.from.Repo}
			if part.from.Local() {
				rel.Version = part.worked(p, fp)
			}
			return rel, nil
		}
		for _, b := range part.broken {
			if after, ok := strings.CutPrefix(b, name+": "); ok {
				return harness.Release{}, &Held{"the newest can't be used: " + after}
			}
		}
	}
	return harness.Release{}, nil
}

// worked names a plugin of a folder that's being worked on: one that changed
// is a newer one, though it still says the same version.
func (l *part) worked(p pluginindex.Plugin, fp string) string {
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
	for _, part := range l.parts {
		for _, p := range part.list {
			fp := fingerprint(p)
			if p.Name != name || !strings.HasSuffix(version, "-"+fp[:12]) {
				continue
			}
			files, err := part.from.Files(ctx, p)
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
	}
	// One from before: it's here, or it can't be had.
	return Open(h, name, version)
}
