package connectors

// The connectors people share. agentyard gets the list of them (index.go),
// and the script of one when the user looks at it. It's used once they added
// it, which copies the script to theirs; a newer one in the list changes
// nothing until they take it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// PluginsRepo is where people propose them, and pluginsIndex the list its CI
// makes of them.
const (
	PluginsRepo  = "https://github.com/guptap504/agentyard-plugins"
	pluginsIndex = "https://raw.githubusercontent.com/guptap504/agentyard-plugins/published/" + indexFile
)

const (
	pluginsFresh = time.Hour // how long a list does without a look for a newer one
	getFor       = 30 * time.Second
)

// Plugins is what's shared.
type Plugins struct {
	From    string    `json:"from"` // the repository, or where else they're from
	List    []Plugin  `json:"list,omitempty"`
	Broken  []string  `json:"broken,omitempty"` // why some of them can't be used
	Checked time.Time `json:"checked,omitzero"` // when it was last looked at
	Error   string    `json:"error,omitempty"`  // why it couldn't be now: List is what there was
}

// pluginsFrom is the address of the list. AGENTYARD_PLUGINS is another, or a
// folder: one's own clone of the repository, to write plugins in.
func pluginsFrom() (from string, local bool) {
	from = strings.TrimSpace(os.Getenv("AGENTYARD_PLUGINS"))
	if from == "" {
		return pluginsIndex, false
	}
	return from, filepath.IsAbs(from)
}

// got is the list as it was last got, whole: an agentyard that's updated may
// understand more of it.
type got struct {
	From    string          `json:"from"`
	Checked time.Time       `json:"checked"`
	Index   json.RawMessage `json:"index"`
}

func (s *Set) gotFile() string { return filepath.Join(s.home, "plugins.json") }

// got is that of the address in use.
func (s *Set) got() (g got) {
	from, _ := pluginsFrom()
	if b, err := sys.ReadAtomic(s.gotFile()); err != nil || json.Unmarshal(b, &g) != nil || g.From != from {
		return got{}
	}
	return g
}

// known is the list without a look for a newer one.
func (s *Set) known() (list []Plugin, broken []string, err error) {
	if from, local := pluginsFrom(); local {
		list, _, broken, err = folder(from, s.parse)
		return list, broken, err
	}
	g := s.got()
	if g.Index == nil {
		return nil, nil, nil
	}
	return readIndex(g.Index)
}

// Plugins lists them. A newer list is looked for if that was a while ago, or
// now.
func (s *Set) Plugins(ctx context.Context, now bool) Plugins {
	from, local := pluginsFrom()
	p := Plugins{From: from}
	if from == pluginsIndex {
		p.From = PluginsRepo
	}
	var err error
	if !local {
		err = s.look(ctx, from, now)
		p.Checked = s.got().Checked
	}
	list, broken, e := s.known()
	if err == nil {
		err = e
	}
	p.List, p.Broken = list, broken
	if err != nil {
		p.Error = err.Error()
	}
	return p
}

// look gets the list, if it's time to.
func (s *Set) look(ctx context.Context, from string, now bool) error {
	s.fetching.Lock()
	defer s.fetching.Unlock()
	if g := s.got(); g.Index != nil && !now && time.Since(g.Checked).Abs() < pluginsFresh {
		return nil
	}
	b, err := s.download(ctx, from, "", maxIndex)
	if err == nil {
		_, _, err = readIndex(b)
	}
	if err != nil {
		return fmt.Errorf("the list of connectors couldn't be got: %v", err)
	}
	if b, err = json.Marshal(got{From: from, Checked: time.Now(), Index: b}); err != nil {
		return err
	}
	return sys.WriteAtomic(s.gotFile(), b, 0o600)
}

// download gets what's at an address, which may be told from that of the
// index. It's https, but for a server on this computer that has both.
func (s *Set) download(ctx context.Context, index, at string, most int64) ([]byte, error) {
	base, err := url.Parse(index)
	if err != nil || !secure(base) {
		return nil, fmt.Errorf("%q is no https:// address", index)
	}
	u, err := base.Parse(at)
	if err != nil || !secure(u) || u.Scheme != "https" && u.Host != base.Host {
		return nil, fmt.Errorf("%q is no https:// address", at)
	}
	ctx, cancel := context.WithTimeout(ctx, getFor)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agentyard")
	res, err := s.client.Do(req)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return nil, fmt.Errorf("%s didn't answer in time", u.Host)
	case err != nil:
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", u.Host, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	if err == nil && int64(len(b)) > most {
		err = fmt.Errorf("what %s has is over %d KB", u.Host, most>>10)
	}
	return b, err
}

// plugin gets the script of one.
func (s *Set) plugin(ctx context.Context, name string) (string, error) {
	from, local := pluginsFrom()
	if local {
		list, scripts, _, err := folder(from, s.parse)
		for _, p := range list {
			if p.Name == name {
				return scripts[p.Files[0].SHA256], nil
			}
		}
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("there's no connector %q", name)
	}
	list, _, err := s.known()
	if err != nil {
		return "", err
	}
	for _, p := range list {
		if p.Name != name {
			continue
		}
		if p.Newer {
			return "", errNewer
		}
		f, _ := p.script()
		b, err := s.download(ctx, from, f.At, maxSource)
		if err == nil && hash(string(b)) != f.SHA256 {
			err = errors.New("it isn't what the list says. Look for new ones, and try again")
		}
		if err != nil {
			return "", fmt.Errorf("the connector %s couldn't be got: %v", name, err)
		}
		return string(b), nil
	}
	return "", fmt.Errorf("there's no connector %q", name)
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
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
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
func (s *Set) noteAdded(name, source string) error {
	sum := hash(source)
	s.mu.Lock()
	is := s.offered[name] == sum
	s.mu.Unlock()
	if !is {
		is = s.latest()[name] == sum
	}
	if !is {
		return s.note(name, taken{})
	}
	from, _ := pluginsFrom()
	return s.note(name, taken{From: from, SHA256: sum})
}

// latest is the hash of each plugin's script now, by name.
func (s *Set) latest() map[string]string {
	out := map[string]string{}
	list, _, _ := s.known()
	for _, p := range list {
		if f, ok := p.script(); ok && !p.Newer {
			out[p.Name] = f.SHA256
		}
	}
	return out
}

// origins gives the Origin of connectors.
func (s *Set) origins() func(name, source string) Origin {
	added := s.added()
	if len(added) == 0 {
		return func(string, string) Origin { return Origin{} }
	}
	from, _ := pluginsFrom()
	latest := s.latest()
	return func(name, source string) (o Origin) {
		was, now := added[name], latest[name]
		if was.From != from || now == "" {
			return o
		}
		o.Plugin = true
		if is := hash(source); is != now {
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
