package connectors

// A script is a plugin; a connector is one the user made of it, under a name
// of theirs, with a sign-in of its own and its own agents. So one Gmail
// plugin is a connector for each mailbox.

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/plaintext"
	"github.com/guptap504/agentyard/internal/sys"
)

// made is a connector the user made.
type made struct {
	// ID is what its sign-in and its agents are kept by: it stays when the
	// name doesn't, and no later connector has it.
	ID     string `json:"id"`
	Plugin string `json:"plugin"`
	Name   string `json:"name"`
}

// idRE: the plugin's name alone is an ID of a connector from before one
// plugin could be several.
var idRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}(-[0-9a-f]{12})?$`)

func newID(plugin string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return plugin + "-" + hex.EncodeToString(b)
}

const maxName = 60

func (s *Set) madeFile() string { return filepath.Join(s.dir(), "connectors.json") }

// made is the user's connectors. With no file yet, each script is one of its
// own name, as it was up to agentyard 0.12.0.
func (s *Set) made() ([]made, error) {
	var all []made
	b, err := sys.ReadAtomic(s.madeFile())
	if errors.Is(err, fs.ErrNotExist) {
		for _, p := range s.names() {
			name := p
			if c, err := s.get(p); err == nil {
				if t, err := freeName(all, "", c.Title); err == nil {
					name = t
				}
			}
			all = append(all, made{ID: p, Plugin: p, Name: name})
		}
		return all, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil {
		return nil, fmt.Errorf("reading your connectors: %v", err)
	}
	for _, m := range all {
		if !idRE.MatchString(m.ID) || !nameRE.MatchString(m.Plugin) {
			return nil, fmt.Errorf("reading your connectors: %s has one that isn't right: %q", s.madeFile(), m.ID)
		}
	}
	return all, nil
}

// changeMade writes what fn makes of them. fn nil writes them as they are, so
// that a script added after is no connector by itself.
func (s *Set) changeMade(fn func([]made) ([]made, error)) error {
	s.making.Lock()
	defer s.making.Unlock()
	all, err := s.made()
	if err != nil {
		return err
	}
	if fn != nil {
		if all, err = fn(all); err != nil {
			return err
		}
	}
	if all == nil {
		all = []made{}
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		return err
	}
	return sys.WriteAtomic(s.madeFile(), append(b, '\n'), 0o600)
}

var errGone = errors.New("that connector isn't there any more")

func (s *Set) find(id string) (made, error) {
	all, err := s.made()
	if err != nil {
		return made{}, err
	}
	if i := slices.IndexFunc(all, func(m made) bool { return m.ID == id }); i >= 0 {
		return all[i], nil
	}
	return made{}, errGone
}

// freeName is a name as it's kept, if the connector id ("" for a new one) may
// have it: agents and the user tell connectors apart by it.
func freeName(all []made, id, name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	switch {
	case name == "":
		return "", errors.New("give the connector a name")
	case utf8.RuneCountInString(name) > maxName:
		return "", fmt.Errorf("a connector's name is at most %d characters", maxName)
	case !utf8.ValidString(name) || plaintext.Visible(name) != name:
		return "", errors.New("a connector's name can't have characters that don't show")
	}
	for _, m := range all {
		if m.ID != id && strings.EqualFold(m.Name, name) {
			return "", fmt.Errorf("you have a connector named %s already: give this one another name", m.Name)
		}
	}
	return name, nil
}

// Make makes a connector of a plugin that's here, and gives its ID.
func (s *Set) Make(plugin, name string) (id string, err error) {
	if _, err := s.source(plugin); err != nil {
		return "", err
	}
	err = s.changeMade(func(all []made) ([]made, error) {
		name, err := freeName(all, "", name)
		if err != nil {
			return nil, err
		}
		id = newID(plugin)
		return append(all, made{ID: id, Plugin: plugin, Name: name}), nil
	})
	return id, err
}

// Rename gives one another name. Its sign-in and its agents stay.
func (s *Set) Rename(id, name string) error {
	return s.changeMade(func(all []made) ([]made, error) {
		name, err := freeName(all, id, name)
		if err != nil {
			return nil, err
		}
		for i := range all {
			if all[i].ID == id {
				all[i].Name = name
				return all, nil
			}
		}
		return nil, errGone
	})
}

// Remove removes one, its sign-in and who had it. Its plugin stays.
func (s *Set) Remove(id string) error {
	if err := s.SignOut(id); err != nil {
		return err
	}
	if err := s.changeAccess(func(all map[string]map[string]Access) { delete(all, id) }); err != nil {
		return err
	}
	if err := s.forgetTalk(id); err != nil {
		return err
	}
	err := s.changeMade(func(all []made) ([]made, error) {
		return slices.DeleteFunc(all, func(m made) bool { return m.ID == id }), nil
	})
	return cmp.Or(err, s.forgetList(id))
}

// RemovePlugin removes a script, and every connector made of it.
func (s *Set) RemovePlugin(name string) error {
	if _, err := s.source(name); err != nil {
		return err
	}
	all, err := s.made()
	if err != nil {
		return err
	}
	for _, m := range all {
		if m.Plugin == name {
			if err := s.Remove(m.ID); err != nil {
				return err
			}
		}
	}
	if err := sys.Remove(s.file(name)); err != nil {
		return err
	}
	return s.note(name, taken{})
}

// called is what the user reads for a connector: its name, and what service
// that is if the name doesn't say.
func called(name, title string) string {
	if name == "" || strings.Contains(strings.ToLower(name), strings.ToLower(title)) {
		return cmp.Or(name, title)
	}
	return name + " (" + title + ")"
}

// Info is a connector as the user sees it. Name and Title are its plugin's.
type Info struct {
	ID     string `json:"id"`
	Called string `json:"called"`
	Connector
	Broken  string            `json:"broken,omitempty"`  // why it can't be used; then of the plugin only Name is known
	Signed  bool              `json:"signed,omitempty"`  // or it needs no sign-in
	App     bool              `json:"app,omitempty"`     // the client ID is known from the last time
	Signing bool              `json:"signing,omitempty"` // it waits for the user's browser
	Error   string            `json:"error,omitempty"`   // why the last sign-in failed, or ended
	Access  map[string]Access `json:"access,omitempty"`  // by agent
	// Talk is how the user writes to agents with it, of one whose plugin has
	// Chat.
	Talk *TalkInfo `json:"talk,omitempty"`
	// Of an MCP server: when its tools were last asked for, and why that
	// failed. Then Tools are those from before.
	Looked  time.Time `json:"looked,omitzero"`
	Trouble string    `json:"trouble,omitempty"`
}

// List is all of them, by name.
func (s *Set) List() ([]Info, error) {
	access, err := s.access()
	if err != nil {
		return nil, err
	}
	all, err := s.made()
	if err != nil {
		return nil, err
	}
	out := []Info{}
	for _, m := range all {
		i := Info{ID: m.ID, Called: m.Name, Access: access[m.ID]}
		c, err := s.get(m.Plugin)
		if err != nil {
			i.Name, i.Title, i.Broken = m.Plugin, m.Plugin, err.Error()
			out = append(out, i)
			continue
		}
		s.mu.Lock()
		h := s.held(m.ID, c)
		i.Signed, i.App = c.Sign.Kind == SignNone || h.in(), h.ClientID != ""
		if h.Ended {
			i.Error = c.Title + " ended the sign-in. Sign in again."
		}
		if at := s.signing[m.ID]; at != nil {
			if i.Signing = at.busy; at.err != "" && !i.Signed {
				i.Error = at.err
			}
		}
		s.mu.Unlock()
		// After its sign-in: that's over once the tools are written.
		i.Connector = *s.whole(m.ID, c)
		if c.Chat != "" {
			t, err := s.Talk(m.ID)
			if err != nil {
				return nil, err
			}
			i.Talk = &TalkInfo{Talk: t}
			switch {
			case c.Chat != ChatOwn:
				i.Talk.Trouble = "This plugin is from before plugins brought their own chat. Update it to go on."
			case c.Second != nil && h.Key != "" && h.Second == "":
				i.Talk.Lacks = c.Second.Title
			}
		}
		if c.MCP != "" {
			l := s.listed(m.ID, c)
			i.Looked, i.Trouble = l.Checked, l.Error
		}
		out = append(out, i)
	}
	slices.SortStableFunc(out, func(a, b Info) int {
		return cmp.Compare(strings.ToLower(a.Called), strings.ToLower(b.Called))
	})
	return out, nil
}

// Installed is a plugin that's here: one added, or one the user wrote.
type Installed struct {
	Connector
	Origin
	Broken string   `json:"broken,omitempty"` // why it can't be used; then only Name is known
	Used   []string `json:"used,omitempty"`   // the names of the connectors made of it
}

// Installed is all of them.
func (s *Set) Installed() ([]Installed, error) {
	all, err := s.made()
	if err != nil {
		return nil, err
	}
	out, origin := []Installed{}, s.origins()
	for _, name := range s.names() {
		var i Installed
		if src, err := s.source(name); err == nil {
			i.Origin = origin(name, src)
		}
		if c, err := s.get(name); err == nil {
			i.Connector = *c
		} else {
			i.Name, i.Title, i.Broken = name, name, err.Error()
		}
		for _, m := range all {
			if m.Plugin == name {
				i.Used = append(i.Used, m.Name)
			}
		}
		out = append(out, i)
	}
	return out, nil
}

// theirs is the connector an agent means, and what it may do with it. A call
// the user said yes to means the one they saw, whatever it's named by now.
func (s *Set) theirs(agent string, call Call) (made, Access, error) {
	access, err := s.access()
	if err != nil {
		return made{}, None, err
	}
	all, err := s.made()
	if err != nil {
		return made{}, None, err
	}
	var found made
	for _, m := range all {
		switch {
		case access[m.ID][agent] == None:
		case call.ID != "":
			if m.ID == call.ID {
				return m, access[m.ID][agent], nil
			}
		case strings.EqualFold(m.Name, strings.TrimSpace(call.Connector)):
			return m, access[m.ID][agent], nil
		case m.ID == call.Connector: // its name up to 0.12.0
			found = m
		}
	}
	if found.ID == "" {
		return found, None, fmt.Errorf("you have no connector %q: connector_list shows those the user gave you", call.Connector)
	}
	return found, access[found.ID][agent], nil
}
