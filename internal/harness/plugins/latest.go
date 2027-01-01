package plugins

import (
	"context"
	"fmt"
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
		if strings.HasPrefix(b, name+": ") {
			return harness.Release{}, &Held{"the newest can't be used: " + strings.TrimPrefix(b, name+": ")}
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
		a := luaharness.New(name, luaharness.MemFS(files)).Named(version)
		a.Others = harness.ByName
		if a.API() > luaharness.API {
			return nil, &Bad{ErrNewer}
		}
		if err := a.Check(harness.ByName()); err != nil {
			return nil, &Bad{err}
		}
		if v := a.Version(); v != p.Version {
			return nil, &Bad{fmt.Errorf("its script says version %d, and the list %d", v, p.Version)}
		}
		if rank := a.Info().Rank; Own(name) == nil {
			if d := harness.Default(); d != nil && d.Info().Name != name && rank <= d.Info().Rank {
				return nil, &Bad{fmt.Errorf("its rank, %d, would have new agents be it, and not %s", rank, d.Info().Label)}
			}
		}
		return a, Keep(h, name, version, files)
	}
	// One from before: it's here, or it can't be had.
	return Open(h, name, version)
}
