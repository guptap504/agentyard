package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/sys"
)

// Access is what an agent may do with a connector.
type Access string

// The choices. None is what every agent has until the user gives it more.
const (
	None  Access = ""      // it doesn't have it
	Read  Access = "read"  // only what changes nothing
	Ask   Access = "ask"   // and the rest, each time the user says yes
	Write Access = "write" // all of it
)

// Set is this machine's plugins, the scripts in <home>/connectors, and the
// connectors the user made of them.
type Set struct {
	home   string
	client *http.Client

	renew    sync.Mutex // held while a sign-in is renewed, before mu
	making   sync.Mutex // held while the list of connectors is changed, before mu
	mu       sync.Mutex
	fetching sync.Mutex            // held while the list of plugins is got
	signing  map[string]*signing   // by the connector's ID
	parsed   map[string]*Connector // by the hash of the source
	offered  map[string]string     // the hash of each plugin the user was shown, by name
}

// Open is the set of an agentyard home.
func Open(home string) *Set {
	return &Set{home: home, client: &http.Client{}, signing: map[string]*signing{}, parsed: map[string]*Connector{}, offered: map[string]string{}}
}

func (s *Set) dir() string { return filepath.Join(s.home, "connectors") }

func errNone(name string) error { return fmt.Errorf("there's no connector %q", name) }

// parse is Load, once for each script.
func (s *Set) parse(source string) (*Connector, error) {
	k := hash(source)
	s.mu.Lock()
	c := s.parsed[k]
	s.mu.Unlock()
	if c != nil {
		return c, nil
	}
	c, err := Load(context.Background(), source)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if len(s.parsed) > 200 {
		clear(s.parsed)
	}
	s.parsed[k] = c
	s.mu.Unlock()
	return c, nil
}

func (s *Set) source(name string) (string, error) {
	if !nameRE.MatchString(name) {
		return "", errNone(name)
	}
	b, err := sys.ReadAtomic(s.file(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", errNone(name)
	}
	return string(b), err
}

func (s *Set) get(name string) (*Connector, error) {
	src, err := s.source(name)
	if err != nil {
		return nil, err
	}
	c, err := s.parse(src)
	if err != nil {
		return nil, fmt.Errorf("the connector %s can't be used: %v", name, err)
	}
	if c.Name != name {
		return nil, fmt.Errorf("the connector in %s.lua calls itself %s", name, c.Name)
	}
	return c, nil
}

func (s *Set) names() []string {
	var out []string
	des, _ := os.ReadDir(s.dir())
	for _, de := range des {
		if n, ok := strings.CutSuffix(de.Name(), ".lua"); ok && nameRE.MatchString(n) {
			out = append(out, n)
		}
	}
	return out
}

// Review reads a script the user might add, and says whether it would replace
// one.
func (s *Set) Review(source string) (c *Connector, replaces bool, err error) {
	if c, err = Load(context.Background(), source); err != nil {
		return nil, false, err
	}
	return c, s.exists(c.Name), nil
}

// Add adds a plugin, or replaces the one of its name for every connector made
// of it; and with a name makes a connector of it, whose ID it gives. One that
// others share is known by its text.
func (s *Set) Add(source, name string) (c *Connector, id string, err error) {
	if c, _, err = s.Review(source); err != nil {
		return nil, "", err
	}
	if name != "" { // before anything is written
		all, err := s.made()
		if err == nil {
			_, err = freeName(all, "", name)
		}
		if err != nil {
			return nil, "", err
		}
	}
	if err := s.changeMade(nil); err != nil {
		return nil, "", err
	}
	if err := s.write(c.Name, source); err != nil {
		return nil, "", err
	}
	if err := s.noteAdded(c.Name, source); err != nil {
		return nil, "", err
	}
	if name != "" {
		id, err = s.Make(c.Name, name)
	}
	return c, id, err
}

// ---- who may use them

func (s *Set) accessFile() string { return filepath.Join(s.dir(), "access.json") }

func (s *Set) access() (map[string]map[string]Access, error) {
	all := map[string]map[string]Access{}
	b, err := sys.ReadAtomic(s.accessFile())
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil {
		return nil, fmt.Errorf("reading who may use connectors: %v", err)
	}
	return all, nil
}

func (s *Set) changeAccess(fn func(map[string]map[string]Access)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.access()
	if err != nil {
		return err
	}
	fn(all)
	maps.DeleteFunc(all, func(_ string, m map[string]Access) bool { return len(m) == 0 })
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		return err
	}
	return sys.WriteAtomic(s.accessFile(), append(b, '\n'), 0o600)
}

// SetAccess is what the user lets an agent do with a connector.
func (s *Set) SetAccess(id, agent string, a Access) error {
	if !slices.Contains([]Access{None, Read, Ask, Write}, a) {
		return fmt.Errorf("%q is no access: read, ask or write", a)
	}
	if _, err := s.find(id); err != nil {
		return err
	}
	return s.changeAccess(func(all map[string]map[string]Access) {
		if a == None {
			delete(all[id], agent)
			return
		}
		if all[id] == nil {
			all[id] = map[string]Access{}
		}
		all[id][agent] = a
	})
}

// Forget takes away what an agent that's gone had: another of its name
// starts at nothing.
func (s *Set) Forget(agent string) error {
	return s.Keep(func(a string) bool { return a != agent })
}

// Keep takes it away from every agent that isn't here. here is asked of those
// on other machines too: web@laptop.
func (s *Set) Keep(here func(agent string) bool) error {
	if err := s.keepTalk(here); err != nil {
		return err
	}
	all, err := s.access()
	if err != nil {
		return err
	}
	for _, m := range all {
		for agent := range m {
			if !here(agent) {
				return s.changeAccess(func(all map[string]map[string]Access) {
					for _, m := range all {
						maps.DeleteFunc(m, func(agent string, _ Access) bool { return !here(agent) })
					}
				})
			}
		}
	}
	return nil
}

// ---- for agents

// Usable is a connector as an agent sees it: only the tools it may use.
type Usable struct {
	Connector string       `json:"connector"`         // the user's name for it
	On        string       `json:"on,omitempty"`      // the machine it's on, if that's another
	Service   string       `json:"service,omitempty"` // what it is, if that's another
	About     string       `json:"about,omitempty"`
	Tools     []UsableTool `json:"tools"`
	Trouble   string       `json:"trouble,omitempty"`
	Note      string       `json:"note,omitempty"`
}

// UsableTool is one of them.
type UsableTool struct {
	Tool  string  `json:"tool"`
	About string  `json:"about"`
	Input []Input `json:"input,omitempty"`
	// Takes is Input in short, of a tool that has to be asked about: Schema
	// is there then.
	Takes  string          `json:"takes,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
	// Asks: the user is asked each time.
	Asks bool `json:"asks_the_user,omitempty"`
}

// For is what agent has.
func (s *Set) For(agent string) ([]Usable, error) {
	infos, err := s.List()
	if err != nil {
		return nil, err
	}
	out := []Usable{}
	for _, i := range infos {
		a := i.Access[agent]
		if a == None || i.Broken != "" {
			continue
		}
		u := Usable{Connector: i.Called, About: i.About, Tools: []UsableTool{}}
		if i.Called != i.Title {
			u.Service = i.Title
		}
		if !i.Signed {
			u.Note = "The user isn't signed in to it now, so it can't be used: they can sign in in agentyard, Connectors."
		} else if a == Read && slices.ContainsFunc(i.Tools, func(t Tool) bool { return t.Write }) {
			u.Note = "You may only read with it. What changes something isn't listed: the user can allow it in agentyard, Connectors."
		}
		u.Trouble = i.Trouble
		for _, t := range i.Tools {
			if t.Write && a == Read {
				continue
			}
			x := UsableTool{Tool: t.Name, About: t.About, Input: t.Input, Asks: t.Write && a == Ask}
			if i.MCP != "" { // all of it is more than an agent can read at once
				x.Input, x.Takes, x.About = nil, t.brief(), clip(oneLine(strings.SplitN(t.About, "\n\n", 2)[0]), 240)
			}
			u.Tools = append(u.Tools, x)
		}
		if i.MCP != "" && len(u.Tools) > 0 {
			u.Note = strings.TrimSpace(u.Note + " This is in short: before you use a tool, get all it takes with connector_list { connector, tool }. In takes, * is what it needs.")
		}
		out = append(out, u)
	}
	return out, nil
}

// Detail is one tool of a connector agent has, with all it takes.
func (s *Set) Detail(agent, connector, tool string) (*UsableTool, error) {
	m, a, err := s.theirs(agent, Call{Connector: connector})
	if err != nil {
		return nil, err
	}
	c, err := s.get(m.Plugin)
	if err != nil {
		return nil, err
	}
	t, err := s.whole(m.ID, c).toolOf(m.Name, tool)
	if err != nil {
		return nil, err
	}
	u := &UsableTool{Tool: t.Name, About: t.About, Input: t.Input, Asks: t.Write && a == Ask}
	if t.schema != nil {
		u.Input, u.Schema = nil, t.schema
	}
	if t.Write && a == Read {
		u.About = "You may only read with this connector, so you can't use this tool. " + u.About
	}
	return u, nil
}

// brief is what a tool takes, by name alone.
func (t Tool) brief() string {
	var out []string
	for _, p := range t.Input {
		if p.Optional {
			out = append(out, p.Name)
		} else {
			out = append(out, p.Name+"*")
		}
	}
	return clip(strings.Join(out, ", "), 400)
}

// toolOf is the tool of that name of the connector who.
func (c *Connector) toolOf(who, name string) (Tool, error) {
	t, ok := c.Tool(name)
	if ok {
		return t, nil
	}
	names := make([]string, len(c.Tools))
	for i, t := range c.Tools {
		names[i] = t.Name
	}
	if len(names) == 0 {
		return t, fmt.Errorf("%s has no tools now: its server gave none", who)
	}
	return t, fmt.Errorf("%s has no tool %q: it has %s", who, name, strings.Join(names, ", "))
}

// Call is one use of a tool, checked and not made yet.
type Call struct {
	Connector string          `json:"connector"`
	Tool      string          `json:"tool"`
	Input     json.RawMessage `json:"input,omitempty"`
	// Script is what it was checked against: what the user said yes to is
	// that one's.
	Script string `json:"script,omitempty"`
	// ID is the connector's that it was checked for.
	ID string `json:"id,omitempty"`
	// On is the machine it lives on, if that's another.
	On string `json:"on,omitempty"`

	Title string `json:"-"` // the connector's, for the user
	About string `json:"-"` // what the tool does, its first line
	Shown string `json:"-"` // its input, for the user
	Write bool   `json:"-"`
	Asks  bool   `json:"-"` // the user has to say yes first

	c    *Connector
	tool Tool
	in   map[string]any
}

// May is whether agent may make a call, now. With a Script it's one the
// user said yes to, which still needs that they'd be asked, or not even that.
func (s *Set) May(agent string, call Call) (Call, error) {
	m, a, err := s.theirs(agent, call)
	if err != nil {
		return call, err
	}
	c, err := s.get(m.Plugin)
	if err != nil {
		return call, err
	}
	t, err := s.whole(m.ID, c).toolOf(m.Name, call.Tool)
	if err != nil {
		return call, err
	}
	if t.Write && a == Read {
		return call, fmt.Errorf("the user lets you only read with %s, and %s changes something. Don't do it another way: tell them, if it's needed. They can allow it in agentyard, Connectors", called(m.Name, c.Title), t.Name)
	}
	in, err := t.arguments(call.Input)
	if err != nil {
		return call, fmt.Errorf("%s: %v", t.Name, err)
	}
	is := c.source
	if t.schema != nil { // and the tool as the server has it
		is += fmt.Sprint("\x00", t.Name, "\x00", t.Write, "\x00", t.About, "\x00", string(t.schema))
	}
	script := hash(is)[:16]
	if call.Script != "" && call.Script != script {
		return call, fmt.Errorf("the connector %s changed after this was asked, so nothing was done: ask again", m.Name)
	}
	call.ID, call.Connector = m.ID, m.Name
	call.Script, call.Title, call.About, call.Shown, call.Write, call.Asks = script, called(m.Name, c.Title), oneLine(strings.SplitN(t.About, "\n", 2)[0]), t.shown(in), t.Write, t.Write && a == Ask
	call.c, call.tool, call.in = c, t, in
	return call, nil
}

// Signed says whether the call's connector can be used now, before the user
// is asked about something that couldn't be done.
func (s *Set) Signed(ctx context.Context, call Call) error {
	_, _, err := s.sign(ctx, call.ID, call.Title, call.c)
	return err
}

// Run makes a call that May gave.
func (s *Set) Run(ctx context.Context, call Call) (string, error) {
	if call.c == nil {
		return "", errors.New("the call wasn't checked")
	}
	auth, secret, err := s.sign(ctx, call.ID, call.Title, call.c)
	if err != nil {
		return "", err
	}
	if call.c.MCP != "" {
		return s.ask(ctx, call.c, call.tool, auth, secret, call.in)
	}
	x, err := newRun(ctx, &caller{c: call.c, tool: call.tool, client: s.client, auth: auth, secret: secret})
	if err != nil {
		return "", err
	}
	return x.call(call.c.source, call.in)
}
