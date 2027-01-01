package connectors

// Writing a connector in the app: its text, what's wrong with it as it's
// typed, and trying its tools before any agent has them.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/sys"
)

// Script is a connector's text.
type Script struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Origin
}

// Problem is what's wrong with a script. Line and Col count from 1, 0 where
// it isn't known.
type Problem struct {
	Line int    `json:"line,omitempty"`
	Col  int    `json:"col,omitempty"`
	Text string `json:"text"`
}

// Tried is how a tool did.
type Tried struct {
	Text     string    `json:"text,omitempty"` // what an agent would get
	Problem  *Problem  `json:"problem,omitempty"`
	Printed  []string  `json:"printed,omitempty"`
	Requests []Request `json:"requests,omitempty"`
}

// Request is one a script made, without the sign-in.
type Request struct {
	Method  string `json:"method"`
	Address string `json:"address"`
	Status  int    `json:"status,omitempty"`
	Millis  int64  `json:"millis"`
	Answer  string `json:"answer,omitempty"` // its beginning
	Error   string `json:"error,omitempty"`
}

const (
	maxPrinted  = 200
	maxPrint    = 2000 // of one line
	maxAnswered = 6000 // of an answer that's shown
)

func (s *Set) file(name string) string { return filepath.Join(s.dir(), name+".lua") }

// Script is a connector's text as it's now.
func (s *Set) Script(name string) (*Script, error) {
	src, err := s.source(name)
	if err != nil {
		return nil, err
	}
	return &Script{Source: src, Path: s.file(name), Origin: s.origins()(name, src)}, nil
}

// Save writes a connector's text, which agents have from then on. A text with
// a mistake is kept too: it's work, and List says that it can't be used.
func (s *Set) Save(name, source string) (*Script, error) {
	if _, err := s.source(name); err != nil {
		return nil, err
	}
	switch c, err := Load(context.Background(), source); {
	case len(source) > maxSource:
		return nil, err
	case !utf8.ValidString(source):
		return nil, errors.New("it isn't text (UTF-8)")
	case err == nil && c.Name != name:
		return nil, errRenamed(name, c.Name)
	}
	if err := s.write(name, source); err != nil {
		return nil, err
	}
	return s.Script(name)
}

func (s *Set) write(name, source string) error {
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		return err
	}
	return sys.WriteAtomic(s.file(name), []byte(source), 0o600)
}

func errRenamed(name, now string) error {
	return fmt.Errorf("a connector keeps its name, %s: make a new one to have it named %s", name, now)
}

// New makes a plugin to start from, and a connector of it.
func (s *Set) New(name string) error {
	if name = strings.TrimSpace(name); !nameRE.MatchString(name) {
		return errName
	}
	if s.exists(name) {
		return fmt.Errorf("there's a connector named %s already", name)
	}
	if err := s.changeMade(nil); err != nil {
		return err
	}
	if err := s.write(name, strings.ReplaceAll(template, "NAME", name)); err != nil {
		return err
	}
	_, err := s.Make(name, name)
	return err
}

// template works as it is, against a service that anyone may call.
const template = `-- A connector: tools that agents can use, and the hosts they call.
-- How to write one: https://github.com/guptap504/agentyard/blob/main/docs/connectors.md

connector {
  name = "NAME",
  title = "NAME",
  about = "What agents can use it for",
  hosts = { "api.github.com" },
  -- If the service needs a key, the user gives it in agentyard:
  -- sign_in = key {},

  -- What the user does first, in Markdown. They see it as they set it up.
  setup = [[
Nothing to set up: anyone may call this service.
]],
}

tool {
  name = "hello",
  access = "read", -- "write" for a tool that changes something
  about = "Say what the tool does: it's all an agent knows of it",
  input = {
    { name = "who", about = "A name on GitHub, such as octocat" },
  },
  run = function(input)
    local user = http.get("https://api.github.com/users/" .. url.escape(input.who))
    print("got", user.login) -- shows only when you try it here
    return { name = user.name, since = user.created_at }
  end,
}
`

// of makes sure that a text of the plugin name gets the sign-in of a
// connector of that plugin alone.
func (s *Set) of(name, id string) error {
	if id == "" {
		return nil
	}
	m, err := s.find(id)
	if err == nil && m.Plugin != name {
		err = fmt.Errorf("that account is of %s, not %s", m.Plugin, name)
	}
	return err
}

func (s *Set) nameOf(id string) string {
	m, _ := s.find(id)
	return m.Name
}

// Check is what a text that isn't saved declares, or what's wrong with it,
// and whether the connector id of it is signed in for it as it is.
func (s *Set) Check(name, id, source string) (c *Connector, signed bool, p *Problem) {
	c, err := s.parse(source)
	if err == nil && c.Name != name {
		err = errRenamed(name, c.Name)
	}
	if err == nil {
		err = s.of(name, id)
	}
	if err != nil {
		return nil, false, problem(err)
	}
	c = s.whole(id, c)
	s.mu.Lock()
	defer s.mu.Unlock()
	return c, c.Sign.Kind == SignNone || s.held(id, c).in(), nil
}

// Try runs a tool of a text that isn't saved, for the user, with the sign-in
// of the connector id: what it changes at the service is changed.
func (s *Set) Try(ctx context.Context, name, id, source, tool string, input json.RawMessage) *Tried {
	c, _, p := s.Check(name, id, source)
	if p != nil {
		return &Tried{Problem: p}
	}
	fail := func(err error) *Tried { return &Tried{Problem: problem(err)} }
	t, ok := c.Tool(tool)
	if !ok {
		return fail(fmt.Errorf("the script has no tool %s", tool))
	}
	in, err := t.arguments(input)
	if err != nil {
		return fail(err)
	}
	auth, secret, err := s.sign(ctx, id, called(s.nameOf(id), c.Title), c)
	if err != nil {
		return fail(err)
	}
	out := &Tried{}
	if c.MCP != "" {
		if out.Text, err = s.ask(ctx, c, t, auth, secret, in); err != nil {
			out.Problem = problem(err)
		}
		return out
	}
	x, err := newRun(ctx, &caller{c: c, tool: t, client: s.client, auth: auth, secret: secret, tried: out})
	if err != nil {
		return fail(err)
	}
	if out.Text, err = x.call(source, in); err != nil {
		out.Problem = problem(err)
	}
	return out
}

// place is how the interpreter begins an error: the script, the line, and
// the column if it's one of the script's text.
var place = regexp.MustCompile(`^connector:(\d+)(?::(\d+))?: `)

func problem(err error) *Problem {
	p := &Problem{Text: err.Error()}
	if m := place.FindStringSubmatch(p.Text); m != nil {
		p.Line, _ = strconv.Atoi(m[1])
		p.Col, _ = strconv.Atoi(cmp.Or(m[2], "0"))
		p.Text = p.Text[len(m[0]):]
	}
	return p
}
