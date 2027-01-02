package connectors

// The connectors people share. agentyard gets the list of them (index.go),
// and the script of one when the user looks at it. It's used once they added
// it, which copies the script to theirs; a newer one in the list changes
// nothing until they take it.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/sys"
)

// PluginsRepo is where people propose them, and pluginsIndex the list its CI
// makes of them.
const (
	PluginsRepo  = "https://github.com/guptap504/agentyard-plugins"
	pluginsIndex = "https://raw.githubusercontent.com/guptap504/agentyard-plugins/published/" + indexFile
)

// pluginsFresh is how long a list does without a look for a newer one.
const pluginsFresh = time.Hour

// Plugins is what's shared.
type Plugins struct {
	From    string             `json:"from"`            // what they're from, if Fixed
	Fixed   bool               `json:"fixed,omitempty"` // by AGENTYARD_PLUGINS
	Repos   []pluginindex.Repo `json:"repos,omitempty"`
	List    []Plugin           `json:"list,omitempty"`
	Broken  []string           `json:"broken,omitempty"` // why some of them can't be used
	Checked time.Time          `json:"checked,omitzero"` // when they were last looked at
	Error   string             `json:"error,omitempty"`  // why they couldn't be now: List is what there was
}

// source is where plugins come from: the address of a list, or a folder.
type source struct {
	at   string
	repo string // as the user gave it, "" for agentyard's own
}

func (s source) local() bool { return filepath.IsAbs(s.at) }

func (s source) why(err error) error {
	if s.repo == "" || err == nil {
		return err
	}
	return pluginindex.Explain(s.repo, err)
}

// sources are those in use, in their order: what's in several is the first
// one's. AGENTYARD_PLUGINS is the one there is, if it's set (fixed): another
// list, or one's own clone of the repository, to write plugins in.
func (s *Set) sources() (all []source, fixed bool) {
	if at := strings.TrimSpace(os.Getenv("AGENTYARD_PLUGINS")); at != "" {
		return []source{{at: at}}, true
	}
	for _, at := range pluginindex.Sources(s.home, pluginindex.Connector, PluginsRepo) {
		if at == PluginsRepo {
			all = append(all, source{at: pluginsIndex})
		} else {
			all = append(all, source{pluginindex.ListOf(at), at})
		}
	}
	return all, false
}

// got is a list as it was last got, whole: an agentyard that's updated may
// understand more of it.
type got struct {
	Checked time.Time       `json:"checked"`
	Index   json.RawMessage `json:"index"`
}

func (s *Set) gotFile() string { return filepath.Join(s.home, "plugins.json") }

// got is that of each address.
func (s *Set) got() map[string]got {
	var f struct {
		Lists map[string]got `json:"lists"`
	}
	if b, err := sys.ReadAtomic(s.gotFile()); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	return f.Lists
}

// listOf is a source's list without a look for a newer one.
func (s *Set) listOf(from source) (list []Plugin, broken []string, err error) {
	if from.local() {
		list, _, broken, err = folder(from.at, s.parse)
	} else if g := s.got()[from.at]; g.Index != nil {
		list, broken, err = readIndex(g.Index)
	}
	for i := range list {
		list[i].From = from.repo
	}
	return list, broken, err
}

// known are the lists without a look for newer ones, each plugin once.
func (s *Set) known() (list []Plugin, broken []string, err error) {
	from, _ := s.sources()
	seen := map[string]bool{}
	var errs []error
	for _, x := range from {
		l, b, err := s.listOf(x)
		if err != nil {
			errs = append(errs, x.why(err))
		}
		broken = append(broken, b...)
		for _, p := range l {
			if !seen[p.Name] {
				seen[p.Name] = true
				list = append(list, p)
			}
		}
	}
	return list, broken, errors.Join(errs...)
}

// Plugins lists them. Newer lists are looked for if that was a while ago, or
// now.
func (s *Set) Plugins(ctx context.Context, now bool) Plugins {
	from, fixed := s.sources()
	p := Plugins{From: PluginsRepo, Fixed: fixed}
	if fixed {
		p.From = from[0].at
	}
	failed := s.look(ctx, from, now)
	had := s.got()
	var errs []error
	for i, x := range from {
		l, _, err := s.listOf(x)
		r := pluginindex.Repo{At: cmp.Or(x.repo, PluginsRepo), Has: len(l)}
		if err = cmp.Or(failed[i], x.why(err)); err != nil {
			r.Error = err.Error()
			errs = append(errs, err)
		}
		p.Repos = append(p.Repos, r)
		if at := had[x.at].Checked; !x.local() && (p.Checked.IsZero() || at.Before(p.Checked)) {
			p.Checked = at
		}
	}
	p.List, p.Broken, _ = s.known()
	if err := errors.Join(errs...); err != nil {
		p.Error = err.Error()
	}
	if fixed {
		p.Repos = nil
	} else {
		r, _ := pluginindex.ReposOf(s.home, pluginindex.Connector)
		p.Repos = r.All(PluginsRepo, p.Repos)
	}
	return p
}

// look gets the lists that it's time to get, and says what went wrong with each.
func (s *Set) look(ctx context.Context, from []source, now bool) []error {
	s.fetching.Lock()
	defer s.fetching.Unlock()
	had, errs, lists := s.got(), make([]error, len(from)), make([]got, len(from))
	var wg sync.WaitGroup
	for i, x := range from {
		g := had[x.at]
		if lists[i] = g; x.local() || g.Index != nil && !now && time.Since(g.Checked).Abs() < pluginsFresh {
			continue
		}
		wg.Go(func() {
			b, err := s.download(ctx, x.at, "", pluginindex.Most)
			if err == nil {
				_, _, err = readIndex(b)
			}
			if err != nil {
				errs[i] = fmt.Errorf("the list of connectors couldn't be got: %w", x.why(err))
				return
			}
			lists[i] = got{Checked: time.Now(), Index: b}
		})
	}
	wg.Wait()
	keep := map[string]got{} // and not those of repositories that were left
	for i, x := range from {
		if lists[i].Index != nil {
			keep[x.at] = lists[i]
		}
	}
	b, err := json.Marshal(map[string]any{"lists": keep})
	if err == nil {
		err = sys.WriteAtomic(s.gotFile(), b, 0o600)
	}
	if err != nil {
		for i := range errs {
			errs[i] = cmp.Or(errs[i], err)
		}
	}
	return errs
}

var errFixed = errors.New("agentyard was started with AGENTYARD_PLUGINS, which says where connectors come from: start it without that first")

// AddRepo has plugins come from the repository at too, or from agentyard's own
// again.
func (s *Set) AddRepo(ctx context.Context, at string) error {
	if _, fixed := s.sources(); fixed {
		return errFixed
	}
	return pluginindex.AddRepo(s.home, pluginindex.Connector, PluginsRepo, at, func(at string) error {
		x := source{pluginindex.ListOf(at), at}
		var list []Plugin
		var broken []string
		var err error
		if x.local() {
			list, _, broken, err = folder(x.at, s.parse)
		} else {
			var b []byte
			if b, err = s.download(ctx, x.at, "", pluginindex.Most); err == nil {
				list, broken, err = readIndex(b)
			}
		}
		if err != nil {
			return x.why(err)
		}
		if len(list) == 0 {
			return errors.New(strings.Join(append([]string{pluginindex.Called(at) + " has no connector"}, broken...), "\n"))
		}
		return nil
	})
}

// DropRepo has none come from it any more. What was added from it stays.
func (s *Set) DropRepo(at string) error {
	if _, fixed := s.sources(); fixed {
		return errFixed
	}
	return pluginindex.DropRepo(s.home, pluginindex.Connector, PluginsRepo, at)
}

func (s *Set) download(ctx context.Context, index, at string, most int64) ([]byte, error) {
	return pluginindex.Get(ctx, s.home, s.client, index, at, most)
}

// plugin gets the script of one.
func (s *Set) plugin(ctx context.Context, name string) (string, error) {
	from, _ := s.sources()
	var errs []error
	for _, x := range from {
		if x.local() {
			list, scripts, _, err := folder(x.at, s.parse)
			for _, p := range list {
				if p.Name == name {
					return scripts[p.Files[0].SHA256], nil
				}
			}
			if err != nil {
				errs = append(errs, x.why(err))
			}
			continue
		}
		list, _, err := s.listOf(x)
		if err != nil {
			errs = append(errs, x.why(err))
		}
		for _, p := range list {
			if p.Name != name {
				continue
			}
			if p.Newer {
				return "", errNewer
			}
			f, _ := p.Script()
			b, err := s.download(ctx, x.at, f.At, maxSource)
			if err == nil && hash(string(b)) != f.SHA256 {
				err = errors.New("it isn't what the list says. Look for new ones, and try again")
			}
			if err != nil {
				return "", fmt.Errorf("the connector %s couldn't be got: %v", name, err)
			}
			return string(b), nil
		}
	}
	return "", cmp.Or(errors.Join(errs...), fmt.Errorf("there's no connector %q", name))
}

var errNewer = errors.New("it needs a newer agentyard")

// ReviewPlugin is Review of a plugin, with its text.
func (s *Set) ReviewPlugin(ctx context.Context, name string) (c *Connector, source string, replaces bool, err error) {
	if source, err = s.plugin(ctx, name); err != nil {
		return nil, "", false, err
	}
	if c, replaces, err = s.Review(source); err == nil && c.Name != name {
		err = fmt.Errorf("the connector %s calls itself %s", name, c.Name)
	}
	if err == nil {
		s.mu.Lock()
		s.offered[name] = hash(source)
		s.mu.Unlock()
	}
	return c, source, replaces, err
}

// ---- which of the user's came from it

// Origin is what a script here has to do with the one it came from.
type Origin struct {
	Plugin  bool `json:"plugin,omitempty"`  // it's one of the plugins, which still have it
	Changed bool `json:"changed,omitempty"` // the user changed it since
	Update  bool `json:"update,omitempty"`  // there's a newer one, and the user didn't change theirs
}

func hash(source string) string {
	return pluginindex.Hash([]byte(source))
}

func (s *Set) addedFile() string { return filepath.Join(s.dir(), "added.json") }

// taken is what one was when it was added: whose, and which text.
type taken struct {
	From   string `json:"from"` // the address of the list, or the folder
	SHA256 string `json:"sha256"`
}

// added is that of each that was a plugin, by name.
func (s *Set) added() map[string]taken {
	all := map[string]taken{}
	if b, err := sys.ReadAtomic(s.addedFile()); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	return all
}

// note keeps what name was taken from, or, with nothing, that it's no plugin.
func (s *Set) note(name string, t taken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.added()
	if all[name] == t {
		return nil
	}
	if all[name] = t; t == (taken{}) {
		delete(all, name)
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return sys.WriteAtomic(s.addedFile(), append(b, '\n'), 0o600)
}

// noteAdded notes a text as a plugin's if it's one: as the list has it, or as
// it had it when the user was shown it.
func (s *Set) noteAdded(name, text string) error {
	sum, now := hash(text), s.latest()[name]
	s.mu.Lock()
	is := s.offered[name] == sum
	s.mu.Unlock()
	if !is && now.SHA256 != sum {
		return s.note(name, taken{})
	}
	return s.note(name, taken{From: now.From, SHA256: sum})
}

// latest is each plugin's script now, and the address of the list it's in, by
// name.
func (s *Set) latest() map[string]taken {
	out := map[string]taken{}
	from, _ := s.sources()
	for _, x := range from {
		list, _, _ := s.listOf(x)
		for _, p := range list {
			if _, had := out[p.Name]; had {
				continue
			}
			if f, ok := p.Script(); ok && !p.Newer {
				out[p.Name] = taken{x.at, f.SHA256}
			}
		}
	}
	return out
}

// origins gives the Origin of connectors. One that was added from a repository
// that's no longer the first to have it can be updated to what that has.
func (s *Set) origins() func(name, source string) Origin {
	added := s.added()
	if len(added) == 0 {
		return func(string, string) Origin { return Origin{} }
	}
	latest := s.latest()
	return func(name, source string) (o Origin) {
		was, ok := added[name]
		now := latest[name]
		if !ok || now.SHA256 == "" {
			return o
		}
		o.Plugin = true
		if is := hash(source); is != now.SHA256 {
			o.Changed = is != was.SHA256
			o.Update = !o.Changed
		}
		return o
	}
}

func (s *Set) exists(name string) bool {
	_, err := os.Lstat(s.file(name))
	return !errors.Is(err, fs.ErrNotExist)
}
