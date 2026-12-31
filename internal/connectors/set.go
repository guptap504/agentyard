package connectors

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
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

//go:embed builtin/*.lua
var builtin embed.FS

// Access is what an agent may do with a connector.
type Access string

// The choices. None is what every agent has until the user gives it more.
const (
	None  Access = ""      // it doesn't have it
	Read  Access = "read"  // only what changes nothing
	Ask   Access = "ask"   // and the rest, each time the user says yes
	Write Access = "write" // all of it
)

// Set is this machine's connectors: agentyard's own, and the user's in
// <home>/connectors.
type Set struct {
	home   string
	client *http.Client

	renew   sync.Mutex // held while a sign-in is renewed, before mu
	mu      sync.Mutex
	signing map[string]*signing
	parsed  map[string]*Connector // by the hash of the source
}

// Open is the set of an agentyard home.
func Open(home string) *Set {
	return &Set{home: home, client: &http.Client{}, signing: map[string]*signing{}, parsed: map[string]*Connector{}}
}

// Info is a connector as the user sees it.
type Info struct {
	Connector
	Own     bool              `json:"own,omitempty"`     // the user added it
	Broken  string            `json:"broken,omitempty"`  // why it can't be used; then only Name is known
	Signed  bool              `json:"signed,omitempty"`  // or it needs no sign-in
	App     bool              `json:"app,omitempty"`     // the client ID is known from the last time
	Signing bool              `json:"signing,omitempty"` // it waits for the user's browser
	Error   string            `json:"error,omitempty"`   // why the last sign-in failed, or ended
	Access  map[string]Access `json:"access,omitempty"`  // by agent
}

func (s *Set) dir() string { return filepath.Join(s.home, "connectors") }

func errNone(name string) error { return fmt.Errorf("there's no connector %q", name) }

// parse is Load, once for each script.
func (s *Set) parse(source string) (*Connector, error) {
	sum := sha256.Sum256([]byte(source))
	k := hex.EncodeToString(sum[:])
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

// source is a connector's script. The user can't have one of the name of
// agentyard's, so that a file can't take its place, and its sign-in.
func (s *Set) source(name string) (src string, own bool, err error) {
	if !nameRE.MatchString(name) {
		return "", false, errNone(name)
	}
	if b, err := builtin.ReadFile("builtin/" + name + ".lua"); err == nil {
		return string(b), false, nil
	}
	b, err := sys.ReadAtomic(filepath.Join(s.dir(), name+".lua"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", true, errNone(name)
	}
	return string(b), true, err
}

func (s *Set) get(name string) (*Connector, error) {
	src, _, err := s.source(name)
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
	add := func(des []fs.DirEntry) {
		for _, de := range des {
			if n, ok := strings.CutSuffix(de.Name(), ".lua"); ok && nameRE.MatchString(n) && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	des, _ := builtin.ReadDir("builtin")
	add(des)
	des, _ = os.ReadDir(s.dir())
	add(des)
	slices.Sort(out)
	return out
}

// List is all of them.
func (s *Set) List() ([]Info, error) {
	all, err := s.access()
	if err != nil {
		return nil, err
	}
	out := []Info{}
	for _, name := range s.names() {
		i := Info{Access: all[name]}
		_, i.Own, _ = s.source(name)
		c, err := s.get(name)
		if err != nil {
			i.Name, i.Title, i.Broken = name, name, err.Error()
			out = append(out, i)
			continue
		}
		i.Connector = *c
		s.mu.Lock()
		h := s.held(c)
		i.Signed, i.App = c.Sign.Kind == SignNone || h.in(), h.ClientID != ""
		if h.Ended {
			i.Error = c.Title + " ended the sign-in. Sign in again."
		}
		if at := s.signing[name]; at != nil {
			if i.Signing = at.busy; at.err != "" && !i.Signed {
				i.Error = at.err
			}
		}
		s.mu.Unlock()
		out = append(out, i)
	}
	return out, nil
}

// Review reads a script the user might add, and says which it would replace.
func (s *Set) Review(source string) (c *Connector, replaces bool, err error) {
	if c, err = Load(context.Background(), source); err != nil {
		return nil, false, err
	}
	if _, err := builtin.ReadFile("builtin/" + c.Name + ".lua"); err == nil {
		return nil, false, fmt.Errorf("agentyard has a connector named %s already: give this one another name", c.Name)
	}
	_, err = os.Stat(filepath.Join(s.dir(), c.Name+".lua"))
	return c, err == nil, nil
}

// Add adds the user's own, or replaces the one of its name.
func (s *Set) Add(source string) (*Connector, error) {
	c, _, err := s.Review(source)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		return nil, err
	}
	return c, sys.WriteAtomic(filepath.Join(s.dir(), c.Name+".lua"), []byte(source), 0o600)
}

// Remove removes one of the user's own, its sign-in and who had it.
func (s *Set) Remove(name string) error {
	if _, own, err := s.source(name); err != nil {
		return err
	} else if !own {
		return errors.New("agentyard comes with this one: sign out of it, and no agent can use it")
	}
	if err := s.SignOut(name); err != nil {
		return err
	}
	if err := s.changeAccess(func(all map[string]map[string]Access) { delete(all, name) }); err != nil {
		return err
	}
	return os.Remove(filepath.Join(s.dir(), name+".lua"))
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
func (s *Set) SetAccess(name, agent string, a Access) error {
	if !slices.Contains([]Access{None, Read, Ask, Write}, a) {
		return fmt.Errorf("%q is no access: read, ask or write", a)
	}
	if _, _, err := s.source(name); err != nil {
		return err
	}
	return s.changeAccess(func(all map[string]map[string]Access) {
		if a == None {
			delete(all[name], agent)
			return
		}
		if all[name] == nil {
			all[name] = map[string]Access{}
		}
		all[name][agent] = a
	})
}

// Forget takes away what an agent that's gone had: another of its name
// starts at nothing.
func (s *Set) Forget(agent string) error {
	return s.Keep(func(a string) bool { return a != agent })
}

// Keep takes it away from every agent that isn't here.
func (s *Set) Keep(here func(agent string) bool) error {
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
	Connector string       `json:"connector"`
	About     string       `json:"about,omitempty"`
	Tools     []UsableTool `json:"tools"`
	Note      string       `json:"note,omitempty"`
}

// UsableTool is one of them.
type UsableTool struct {
	Tool  string  `json:"tool"`
	About string  `json:"about"`
	Input []Input `json:"input,omitempty"`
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
		u := Usable{Connector: i.Name, About: i.About, Tools: []UsableTool{}}
		if !i.Signed {
			u.Note = "The user isn't signed in to it now, so it can't be used: they can sign in in agentyard, Connectors."
		} else if a == Read && slices.ContainsFunc(i.Tools, func(t Tool) bool { return t.Write }) {
			u.Note = "You may only read with it. What changes something isn't listed: the user can allow it in agentyard, Connectors."
		}
		for _, t := range i.Tools {
			if !t.Write || a != Read {
				u.Tools = append(u.Tools, UsableTool{Tool: t.Name, About: t.About, Input: t.Input, Asks: t.Write && a == Ask})
			}
		}
		out = append(out, u)
	}
	return out, nil
}

// Call is one use of a tool, checked and not made yet.
type Call struct {
	Connector string          `json:"connector"`
	Tool      string          `json:"tool"`
	Input     json.RawMessage `json:"input,omitempty"`
	// Script is what it was checked against: what the user said yes to is
	// that one's.
	Script string `json:"script,omitempty"`

	Title string `json:"-"` // the connector's
	About string `json:"-"` // what the tool does, its first line
	Shown string `json:"-"` // its input, for the user
	Write bool   `json:"-"`
	Asks  bool   `json:"-"` // the user has to say yes first

	c    *Connector
	tool Tool
	in   map[string]any
}

// Check is whether agent may make a call, now. With a Script it's one the
// user said yes to, which still needs that they'd be asked, or not even that.
func (s *Set) Check(agent string, call Call) (Call, error) {
	all, err := s.access()
	if err != nil {
		return call, err
	}
	a := all[call.Connector][agent]
	if a == None {
		return call, fmt.Errorf("you have no connector %q: connector_list shows those the user gave you", call.Connector)
	}
	c, err := s.get(call.Connector)
	if err != nil {
		return call, err
	}
	t, ok := c.Tool(call.Tool)
	if !ok {
		names := make([]string, len(c.Tools))
		for i, t := range c.Tools {
			names[i] = t.Name
		}
		return call, fmt.Errorf("%s has no tool %q: it has %s", c.Name, call.Tool, strings.Join(names, ", "))
	}
	if t.Write && a == Read {
		return call, fmt.Errorf("the user lets you only read with %s, and %s changes something. Don't do it another way: tell them, if it's needed. They can allow it in agentyard, Connectors", c.Title, t.Name)
	}
	in, err := t.arguments(call.Input)
	if err != nil {
		return call, fmt.Errorf("%s: %v", t.Name, err)
	}
	sum := sha256.Sum256([]byte(c.source))
	script := hex.EncodeToString(sum[:8])
	if call.Script != "" && call.Script != script {
		return call, fmt.Errorf("the connector %s changed after this was asked, so nothing was done: ask again", c.Name)
	}
	call.Script, call.Title, call.About, call.Shown, call.Write, call.Asks = script, c.Title, oneLine(strings.SplitN(t.About, "\n", 2)[0]), t.shown(in), t.Write, t.Write && a == Ask
	call.c, call.tool, call.in = c, t, in
	return call, nil
}

// Signed says whether the call's connector can be used now, before the user
// is asked about something that couldn't be done.
func (s *Set) Signed(ctx context.Context, call Call) error {
	_, _, err := s.sign(ctx, call.c)
	return err
}

// Run makes a call that Check gave.
func (s *Set) Run(ctx context.Context, call Call) (string, error) {
	if call.c == nil {
		return "", errors.New("the call wasn't checked")
	}
	auth, secret, err := s.sign(ctx, call.c)
	if err != nil {
		return "", err
	}
	x, err := newRun(ctx, &caller{c: call.c, tool: call.tool, client: s.client, auth: auth, secret: secret})
	if err != nil {
		return "", err
	}
	return x.call(call.c.source, call.in)
}
