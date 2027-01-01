// Package connectors is what agents use services with that aren't on this
// computer: mail, issues, a calendar. A connector is a Lua script that
// declares its tools and the hosts it calls. agentyard runs it, outside the
// agents' sandboxes, and adds the user's sign-in to its requests, so neither
// an agent nor the script ever has it.
//
// A script can do nothing but call its hosts (lua.go). What each agent may do
// with a connector is the user's choice (Set.SetAccess), and starts at
// nothing.
//
// docs/connectors.md is how to write one.
package connectors

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/plaintext"
)

// Connector is what a script declares. A connector the user has is made of
// one: see made.go.
type Connector struct {
	API   int      `json:"api"` // what it needs of agentyard: see API
	Name  string   `json:"name"`
	Title string   `json:"title"`
	About string   `json:"about,omitempty"`
	Hosts []string `json:"hosts"` // the only ones it can call
	// MCP is the address of an MCP server: then the tools are what it says it
	// has, for a connector that's signed in (mcp.go), and the script has none.
	MCP   string `json:"mcp,omitempty"`
	Sign  Sign   `json:"sign_in"`
	Tools []Tool `json:"tools"`
	// Setup is Markdown for the user: what they do before it can be used,
	// such as where a key is made. Agents don't get it.
	Setup string `json:"setup,omitempty"`
	// Chat is the service the user can write to their agents from, with the
	// bot this signs in as: ChatOwn, with the script's chat { … }
	// (chatbot.go).
	Chat   string      `json:"chat,omitempty"`
	Second *ChatSecond `json:"second,omitempty"`

	chatHas []string
	source  string
}

// Sign is how a service knows the user.
type Sign struct {
	Kind string `json:"kind"` // SignNone, SignKey or SignOAuth

	// A key goes in this header, after Prefix; or, of a service that wants it
	// in the address, in Path, which comes before the path of each request.
	Header string `json:"header,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Path   string `json:"path,omitempty"` // such as /bot{key}

	// OAuth: the user's own app at the service, and what it asks for.
	Authorize string            `json:"authorize,omitempty"`
	Token     string            `json:"token,omitempty"`
	Scopes    []string          `json:"scopes,omitempty"`
	Params    map[string]string `json:"params,omitempty"`
	// Register is where agentyard makes itself an app of its own as the user
	// signs in, so they needn't.
	Register string `json:"register,omitempty"`
	// Google: the app's id and secret may come from the file it gives, and
	// what the user left unticked is known.
	Google bool `json:"google,omitempty"`
}

// put puts the user's key on a request.
func (s Sign) put(r *http.Request, key string) {
	if s.Path == "" {
		r.Header.Set(s.Header, s.Prefix+key)
		return
	}
	path, raw := r.URL.Path, r.URL.EscapedPath()
	r.URL.Path = strings.Replace(s.Path, keyMark, key, 1) + path
	r.URL.RawPath = strings.Replace(s.Path, keyMark, url.PathEscape(key), 1) + raw
}

// keyMark is where the key goes in Sign.Path.
const keyMark = "{key}"

// The kinds of sign-in.
const (
	SignNone  = "none"
	SignKey   = "key"
	SignOAuth = "oauth"
)

// Tool is one thing a connector does.
type Tool struct {
	Name  string `json:"name"`
	About string `json:"about"`
	// Write: it changes something at the service. A script that doesn't say
	// is taken to.
	Write bool `json:"write"`
	// Posts: it only reads, but has to POST for it. Other tools that only
	// read can't.
	Posts bool    `json:"posts,omitempty"`
	Input []Input `json:"input,omitempty"`

	schema json.RawMessage // what it takes, of an MCP server's
}

// Input is a value a tool takes.
type Input struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // string, integer, number, boolean or list (of strings); json of an MCP server's, for all else
	About    string `json:"about,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

const (
	maxSource = 256 << 10
	maxTools  = 40
	maxSetup  = 20 << 10
)

var (
	nameRE   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	headerRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,60}$`)
	pathRE   = regexp.MustCompile(`^/[A-Za-z0-9/._~-]{0,60}\{key\}([A-Za-z0-9/._~-]{0,60}[A-Za-z0-9._~-])?$`)
	hostRE   = regexp.MustCompile(`^(\*\.)?[a-z0-9-]+(\.[a-z0-9-]+)*(:[0-9]{1,5})?$`)
	types    = []string{"string", "integer", "number", "boolean", "list"}
)

// Load reads a script. It runs it, for what it declares, with nothing it
// could call.
func Load(ctx context.Context, source string) (*Connector, error) {
	if len(source) > maxSource {
		return nil, fmt.Errorf("the script is over %d KB", maxSource>>10)
	}
	r, err := newRun(ctx, nil)
	if err != nil {
		return nil, err
	}
	if err := r.load(source); err != nil {
		return nil, err
	}
	c := r.declared
	if c == nil {
		return nil, errors.New("the script declares no connector: it needs a connector { name = …, hosts = { … } }")
	}
	c.source = source
	if err := c.check(); err != nil {
		return nil, err
	}
	return c, nil
}

var errName = errors.New("a plugin's name is lower case letters, digits and _, up to 31, such as github")

func (c *Connector) check() error {
	if !nameRE.MatchString(c.Name) {
		return errName
	}
	c.Title = cmp.Or(oneLine(c.Title), c.Name)
	c.About = oneLine(c.About)
	if c.Setup = strings.TrimSpace(c.Setup); len(c.Setup) > maxSetup {
		return fmt.Errorf("setup is over %d KB", maxSetup>>10)
	}
	if c.MCP != "" {
		u, err := url.Parse(c.MCP)
		switch {
		case err != nil || !secure(u) || u.User != nil:
			return fmt.Errorf("mcp: %q is no https:// address", c.MCP)
		case c.API < 2:
			return errors.New("an MCP server needs api = 2")
		case len(c.Hosts) > 0:
			return errors.New("an MCP server is all it calls: leave out hosts")
		case len(c.Tools) > 0:
			return errors.New("an MCP server says which tools it has: leave out tool { … }")
		}
		c.Hosts = []string{strings.ToLower(u.Host)}
	}
	if len(c.Hosts) == 0 {
		return errors.New("a connector names the hosts it calls: hosts = { \"api.example.com\" }")
	}
	for _, h := range c.Hosts {
		if !hostRE.MatchString(h) || strings.Count(h, ".") < 1 && !loopback(h) || strings.HasPrefix(h, "*.") && strings.Count(h, ".") < 2 {
			return fmt.Errorf("%q is no host: give a name such as api.example.com, or *.example.com, without https://", h)
		}
	}
	switch s := c.Sign; s.Kind {
	case SignNone:
	case SignKey:
		if s.Path != "" {
			switch {
			case c.API < 3:
				return errors.New("sign_in: path needs api = 3")
			case s.Header != "" || s.Prefix != "":
				return errors.New("sign_in: a key goes in the path or in a header: leave out header and prefix")
			case c.MCP != "":
				return errors.New("sign_in: an MCP server takes its key in a header, not in the path")
			case !pathRE.MatchString(s.Path):
				return fmt.Errorf("sign_in: %q is no path: it starts with /, has {key} once and doesn't end with /, such as /bot{key}", s.Path)
			}
			break
		}
		if !headerRE.MatchString(s.Header) {
			return fmt.Errorf("sign_in: %q is no header", s.Header)
		}
	case SignOAuth:
		if s.Register != "" && c.API < 2 {
			return errors.New("sign_in: register needs api = 2")
		}
		for _, at := range []string{s.Authorize, s.Token, cmp.Or(s.Register, s.Token)} {
			if u, err := url.Parse(at); err != nil || !secure(u) {
				return fmt.Errorf("sign_in: %q is no https:// address", at)
			}
		}
	}
	if err := c.checkChat(); err != nil {
		return err
	}
	if len(c.Tools) == 0 && c.MCP == "" {
		return errors.New("a connector has at least one tool { … }")
	}
	if len(c.Tools) > maxTools {
		return fmt.Errorf("a connector has at most %d tools", maxTools)
	}
	seen := map[string]bool{}
	for i := range c.Tools {
		t := &c.Tools[i]
		if !nameRE.MatchString(t.Name) {
			return fmt.Errorf("tool %q: a tool's name is lower case letters, digits and _", t.Name)
		}
		if seen[t.Name] {
			return fmt.Errorf("there are two tools named %s", t.Name)
		}
		seen[t.Name] = true
		if t.About = strings.TrimSpace(t.About); t.About == "" {
			return fmt.Errorf("tool %s: about says what it does, which is all an agent knows of it", t.Name)
		}
		in := map[string]bool{}
		for j := range t.Input {
			p := &t.Input[j]
			p.Type = cmp.Or(p.Type, "string")
			switch {
			case !nameRE.MatchString(p.Name):
				return fmt.Errorf("tool %s: input %q: a name is lower case letters, digits and _", t.Name, p.Name)
			case in[p.Name]:
				return fmt.Errorf("tool %s: there are two inputs named %s", t.Name, p.Name)
			case !slices.Contains(types, p.Type):
				return fmt.Errorf("tool %s: input %s: %q is no type: %s", t.Name, p.Name, p.Type, strings.Join(types, ", "))
			}
			in[p.Name] = true
		}
	}
	return nil
}

// Tool is the one of that name.
func (c *Connector) Tool(name string) (Tool, bool) {
	i := slices.IndexFunc(c.Tools, func(t Tool) bool { return t.Name == name })
	if i < 0 {
		return Tool{}, false
	}
	return c.Tools[i], true
}

// allows says whether it may call u.
func (c *Connector) allows(u *url.URL) error {
	if u.User != nil {
		return errors.New("an address with a user name in it isn't called")
	}
	if !secure(u) {
		return fmt.Errorf("%s isn't https", u.Redacted())
	}
	host := strings.ToLower(u.Host)
	host = strings.TrimSuffix(host, ":443")
	for _, h := range c.Hosts {
		if h == host {
			return nil
		}
		if rest, ok := strings.CutPrefix(h, "*"); ok && strings.HasSuffix(host, rest) && len(host) > len(rest) {
			return nil
		}
	}
	return fmt.Errorf("%s isn't one of the hosts it declares (%s)", u.Host, strings.Join(c.Hosts, ", "))
}

// secure is https, or this computer itself.
func secure(u *url.URL) bool {
	return u.Host != "" && (u.Scheme == "https" || u.Scheme == "http" && loopback(u.Host))
}

func loopback(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	return name == "localhost" || name == "127.0.0.1"
}

// arguments checks what an agent gave a tool.
func (t Tool) arguments(raw json.RawMessage) (map[string]any, error) {
	in := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		d := json.NewDecoder(strings.NewReader(string(raw)))
		d.UseNumber()
		if err := d.Decode(&in); err != nil {
			return nil, fmt.Errorf("input must be an object with %s", t.takes())
		}
	}
	for name := range in {
		if t.schema == nil && !slices.ContainsFunc(t.Input, func(p Input) bool { return p.Name == name }) {
			return nil, fmt.Errorf("it takes no %q: %s", name, t.takes())
		}
	}
	for _, p := range t.Input {
		v, ok := in[p.Name]
		if v == nil {
			if ok && t.schema == nil {
				delete(in, p.Name)
			}
			if !p.Optional {
				return nil, fmt.Errorf("%s is missing: it takes %s", p.Name, t.takes())
			}
			continue
		}
		fits := false
		switch p.Type {
		case "json":
			fits = true
		case "string":
			_, fits = v.(string)
		case "boolean":
			_, fits = v.(bool)
		case "integer", "number":
			n, isNum := v.(json.Number)
			if !isNum {
				break
			}
			f, err := n.Float64()
			if fits = err == nil; p.Type == "integer" {
				i, err := strconv.ParseInt(n.String(), 10, 64)
				if err != nil && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
					i, err = int64(f), nil // 3.0
				}
				fits, in[p.Name] = err == nil, i
				break
			}
			in[p.Name] = f
		case "list":
			var l []any
			if l, fits = v.([]any); fits {
				fits = !slices.ContainsFunc(l, func(x any) bool { _, ok := x.(string); return !ok })
			}
		}
		if !fits {
			return nil, fmt.Errorf("%s must be %s", p.Name, map[string]string{"string": "a string", "boolean": "true or false", "integer": "a whole number", "number": "a number", "list": "a list of strings"}[p.Type])
		}
	}
	return in, nil
}

func (t Tool) takes() string {
	if len(t.Input) == 0 {
		return "nothing"
	}
	out := make([]string, len(t.Input))
	for i, p := range t.Input {
		if out[i] = p.Name + " (" + p.Type; p.Optional {
			out[i] += ", optional"
		}
		out[i] += ")"
	}
	return strings.Join(out, ", ")
}

// shown is a tool's input as the user reads it before they allow it: all of
// it, in the script's order, each line of a longer text set in, so that no
// text can pass for another value.
func (t Tool) shown(in map[string]any) string {
	var b strings.Builder
	names := make([]string, 0, len(t.Input))
	for _, p := range t.Input {
		names = append(names, p.Name)
	}
	for _, name := range sortedKeys(in) { // what an MCP server's schema doesn't have, it may still take
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, name := range names {
		v, ok := in[name]
		if !ok {
			continue
		}
		text := fmt.Sprint(v)
		if t.schema != nil {
			if _, plain := v.(string); !plain {
				v = asJSON(v)
			}
		}
		switch v := v.(type) {
		case []any:
			lines := make([]string, len(v))
			for i, x := range v {
				lines[i] = "- " + strings.ReplaceAll(strings.ReplaceAll(fmt.Sprint(x), "\r", "\n"), "\n", "\n  ")
			}
			text = "\n" + strings.Join(lines, "\n")
		case string:
			if text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(v); strings.Contains(text, "\n") {
				text = "\n" + text
			}
		}
		fmt.Fprintf(&b, "%s: %s\n", oneLine(name), strings.ReplaceAll(text, "\n", "\n    "))
	}
	return strings.TrimRight(b.String(), "\n")
}

func asJSON(v any) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSpace(b.String())
}

func oneLine(s string) string { return strings.Join(strings.Fields(plaintext.Visible(s)), " ") }

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
