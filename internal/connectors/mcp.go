package connectors

// A plugin may be an MCP server on the web instead of a script's own tools:
// mcp = "https://…". The server says which tools it has. agentyard asks it
// once the user is signed in, keeps the list, and makes the calls, so an MCP
// server is used as every other connector is: one sign-in, which no agent
// has, and what each agent may do.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/guptap504/agentyard/internal/plaintext"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/sys"
)

const (
	maxServerTools = 300
	maxAbout       = 4000
	maxSchema      = 40_000
	listFor        = 20 * time.Second
	listFresh      = time.Hour // how long a server's list of tools does for an agent
)

// toolRE is what MCP lets a tool be named.
var toolRE = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,128}$`)

// listed is a server's tools as it last said, for one connector: another
// login may have others.
type listed struct {
	Server  string       `json:"server"`
	Checked time.Time    `json:"checked"`
	Tools   []listedTool `json:"tools,omitempty"`
	Error   string       `json:"error,omitempty"` // why they couldn't be got the last time
}

type listedTool struct {
	Name   string          `json:"name"`
	About  string          `json:"about"`
	Write  bool            `json:"write,omitempty"`
	Schema json.RawMessage `json:"schema,omitempty"`
}

func (s *Set) listFile(id string) string { return filepath.Join(s.dir(), "tools-"+id+".json") }

func (s *Set) listed(id string, c *Connector) (l listed) {
	if b, err := sys.ReadAtomic(s.listFile(id)); err != nil || json.Unmarshal(b, &l) != nil || l.Server != c.MCP {
		return listed{}
	}
	return l
}

func (s *Set) forgetList(id string) error {
	if err := sys.Remove(s.listFile(id)); err != nil {
		return err
	}
	return nil
}

// whole is a plugin with the tools the connector id has: a script's are its
// own.
func (s *Set) whole(id string, c *Connector) *Connector {
	if c.MCP == "" {
		return c
	}
	all := *c
	all.Tools = nil
	for _, t := range s.listed(id, c).Tools {
		all.Tools = append(all.Tools, Tool{Name: t.Name, About: t.About, Write: t.Write, Input: inputs(t.Schema), schema: t.Schema})
	}
	return &all
}

// inputs is what a schema says a tool takes, as far as agentyard shows it.
// The server checks the rest.
func inputs(schema json.RawMessage) []Input {
	var x struct {
		Properties map[string]struct {
			Type        any    `json:"type"`
			Description string `json:"description"`
			Items       struct {
				Type any `json:"type"`
			} `json:"items"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	_ = json.Unmarshal(schema, &x)
	var out []Input
	for _, name := range sortedKeys(x.Properties) {
		p := x.Properties[name]
		in := Input{Name: name, Type: "json", About: oneLine(p.Description), Optional: !slices.Contains(x.Required, name)}
		switch p.Type {
		case "string", "integer", "number", "boolean":
			in.Type = p.Type.(string)
		case "array":
			if p.Items.Type == "string" {
				in.Type = "list"
			}
		}
		out = append(out, in)
	}
	slices.SortStableFunc(out, func(a, b Input) int { // what it needs comes first
		return cmp.Compare(btoi(a.Optional), btoi(b.Optional))
	})
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- talking to one

// wired sends the requests of one connector: with its sign-in, to its server
// alone, and no longer an answer than a script may have.
type wired struct {
	to     *http.Client
	server *url.URL
	auth   func(*http.Request) error

	mu     sync.Mutex
	status int // of its last refusal
}

func (w *wired) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != w.server.Host || r.URL.Scheme != w.server.Scheme {
		return nil, fmt.Errorf("it sent agentyard on to %s, which isn't the server you added", r.URL.Host)
	}
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", "agentyard")
	if w.auth != nil {
		if err := w.auth(r); err != nil {
			return nil, err
		}
	}
	res, err := cmp.Or[http.RoundTripper](w.to.Transport, http.DefaultTransport).RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 400 && res.StatusCode != http.StatusMethodNotAllowed && r.Method == http.MethodPost {
		w.mu.Lock()
		w.status = res.StatusCode
		w.mu.Unlock()
	}
	res.Body = &capped{ReadCloser: res.Body, left: maxAnswer}
	return res, nil
}

func (w *wired) refused() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

type capped struct {
	io.ReadCloser
	left int
}

func (c *capped) Read(b []byte) (int, error) {
	if c.left <= 0 {
		return 0, fmt.Errorf("the answer is over %d MB", maxAnswer>>20)
	}
	n, err := c.ReadCloser.Read(b[:min(len(b), c.left)])
	c.left -= n
	return n, err
}

// session is one conversation with a server. do is made in it.
func (s *Set) session(ctx context.Context, c *Connector, auth func(*http.Request) error, do func(*mcp.ClientSession) error) error {
	at, err := url.Parse(c.MCP)
	if err != nil {
		return err
	}
	w := &wired{to: s.client, server: at, auth: auth}
	client := mcp.NewClient(&mcp.Implementation{Name: "agentyard", Version: "1"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: c.MCP, HTTPClient: &http.Client{Transport: w}, MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err == nil {
		err = do(cs)
		_ = cs.Close()
	}
	switch code := w.refused(); {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("%s didn't answer in time", at.Host)
	case ctx.Err() != nil:
		return ctx.Err()
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return &refusal{host: at.Host, code: code}
	case code != 0:
		return fmt.Errorf("%s answered %d %s", at.Host, code, http.StatusText(code))
	}
	return errors.New(clip(oneLine(err.Error()), 600))
}

// refusal is a server that doesn't take the sign-in, or that there's none.
type refusal struct {
	host string
	code int
}

func (r *refusal) Error() string {
	if r.code == http.StatusForbidden {
		return r.host + " answered 403 Forbidden: this sign-in may not do that. The user can sign in again, in agentyard, Connectors, or ask whoever runs it"
	}
	return r.host + " answered 401 Unauthorized: it doesn't take the sign-in. The user can sign in again, in agentyard, Connectors"
}

// tools asks a server which it has.
func (s *Set) tools(ctx context.Context, c *Connector, auth func(*http.Request) error) (out []listedTool, err error) {
	ctx, cancel := context.WithTimeout(ctx, listFor)
	defer cancel()
	err = s.session(ctx, c, auth, func(cs *mcp.ClientSession) error {
		seen := map[string]bool{}
		for t, err := range cs.Tools(ctx, nil) {
			if err != nil {
				return err
			}
			if !toolRE.MatchString(t.Name) || seen[t.Name] {
				continue
			}
			seen[t.Name] = true
			about := strings.TrimSpace(plaintext.Visible(t.Description))
			if a := t.Annotations; about == "" && a != nil {
				about = oneLine(a.Title)
			}
			schema, err := json.Marshal(t.InputSchema)
			if err != nil {
				return err
			}
			out = append(out, listedTool{Name: t.Name, About: clip(cmp.Or(about, oneLine(t.Title), t.Name), maxAbout), Schema: small(schema),
				// One that doesn't say is taken to change something.
				Write: t.Annotations == nil || !t.Annotations.ReadOnlyHint})
			if len(out) == maxServerTools {
				break
			}
		}
		return nil
	})
	return out, err
}

// small is a schema without its descriptions if it's very long: those of some
// servers are longer than all else an agent reads.
func small(schema json.RawMessage) json.RawMessage {
	if len(schema) <= maxSchema {
		return schema
	}
	var x any
	if json.Unmarshal(schema, &x) != nil {
		return nil
	}
	var strip func(v any, names bool)
	strip = func(v any, names bool) {
		switch v := v.(type) {
		case map[string]any:
			if _, text := v["description"].(string); text && !names {
				delete(v, "description")
			}
			for k, x := range v {
				strip(x, !names && (k == "properties" || k == "$defs" || k == "definitions"))
			}
		case []any:
			for _, x := range v {
				strip(x, false)
			}
		}
	}
	strip(x, false)
	b, err := json.Marshal(x)
	if err != nil || len(b) > 2*maxSchema {
		return json.RawMessage(`{"type":"object","description":"Its schema is too long to show here."}`)
	}
	return b
}

// Refresh gets a connector's tools from its server. One whose tools are its
// script's has nothing to get.
func (s *Set) Refresh(ctx context.Context, id string) error {
	m, c, err := s.with(id)
	if err != nil || c.MCP == "" {
		return err
	}
	s.mu.Lock()
	in := c.Sign.Kind == SignNone || s.held(id, c).in()
	s.mu.Unlock()
	var auth func(*http.Request) error
	if in {
		auth, _, err = s.sign(ctx, id, called(m.Name, c.Title), c)
	}
	l := listed{Server: c.MCP, Checked: time.Now()}
	if err == nil {
		l.Tools, err = s.tools(ctx, c, auth)
	}
	var no *refusal
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case !in && errors.As(err, &no):
		err = nil // they're for those who are signed in
	case err != nil:
		l.Error, l.Tools = err.Error(), s.listed(id, c).Tools
	case len(l.Tools) == 0 && in:
		l.Error = "it has no tools for this sign-in"
	}
	b, e := json.Marshal(l)
	if e == nil {
		if _, gone := s.find(id); gone != nil {
			return gone // removed meanwhile
		}
		e = sys.WriteAtomic(s.listFile(id), b, 0o600)
	}
	return cmp.Or(err, e)
}

// RefreshAll is Refresh of each connector of a plugin. How it went is in the
// list.
func (s *Set) RefreshAll(ctx context.Context, plugin string) {
	all, _ := s.made()
	var wg sync.WaitGroup
	for _, m := range all {
		if m.Plugin == plugin {
			wg.Go(func() { _ = s.Refresh(ctx, m.ID) })
		}
	}
	wg.Wait()
}

// Freshen gets the tools of the servers agent has anew if they're old, before
// it reads what it has.
func (s *Set) Freshen(ctx context.Context, agent string) {
	access, err := s.access()
	if err != nil {
		return
	}
	all, _ := s.made()
	ctx, cancel := context.WithTimeout(ctx, listFor/2)
	defer cancel()
	var wg sync.WaitGroup
	for _, m := range all {
		if access[m.ID][agent] == None {
			continue
		}
		if c, err := s.get(m.Plugin); err == nil && c.MCP != "" && time.Since(s.listed(m.ID, c).Checked).Abs() > listFresh {
			wg.Go(func() { _ = s.Refresh(ctx, m.ID) })
		}
	}
	wg.Wait()
}

// ask calls a tool of a server.
func (s *Set) ask(ctx context.Context, c *Connector, t Tool, auth func(*http.Request) error, secret []string, in map[string]any) (out string, err error) {
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	x := &run{secret: secret}
	err = s.session(ctx, c, auth, func(cs *mcp.ClientSession) error {
		if in == nil {
			in = map[string]any{}
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: t.Name, Arguments: in})
		if err != nil {
			return err
		}
		if out = said(res); res.IsError {
			return errors.New(cmp.Or(out, "it failed, and doesn't say why"))
		}
		return nil
	})
	if err != nil {
		return "", errors.New(x.hide(err.Error()))
	}
	return x.answer(cmp.Or(out, "Done.")), nil
}

// said is an answer as text. What isn't text is only named.
func said(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			parts = append(parts, "[a picture, "+c.MIMEType+", which connectors can't pass on]")
		case *mcp.AudioContent:
			parts = append(parts, "[sound, "+c.MIMEType+", which connectors can't pass on]")
		case *mcp.ResourceLink:
			parts = append(parts, strings.TrimSpace(c.Name+" "+c.URI))
		case *mcp.EmbeddedResource:
			if r := c.Resource; r != nil && r.Text != "" {
				parts = append(parts, r.Text)
			} else if r != nil {
				parts = append(parts, "[a file, "+r.URI+", which connectors can't pass on]")
			}
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		if e.Encode(res.StructuredContent) == nil {
			return strings.TrimSpace(b.String())
		}
	}
	return strings.Join(parts, "\n")
}

// ---- adding one by its address

// How a server the user adds is signed in to, if they say.
const ServerKey = "key" // with a key or token of theirs

// Server writes the plugin for the MCP server at an address: it finds out how
// it's signed in to. how "" leaves that to the server.
func (s *Set) Server(ctx context.Context, at, how string) (source string, err error) {
	at = strings.TrimSpace(at)
	if !strings.Contains(at, "://") {
		at = "https://" + at
	}
	u, err := url.Parse(at)
	switch {
	case err != nil || u.Host == "":
		return "", errors.New("give the server's whole address, such as https://mcp.example.com/mcp")
	case u.User != nil:
		return "", errors.New("leave the name and password out of the address: agentyard asks for a key by itself")
	case !secure(u):
		return "", errors.New("it has to be an https:// address, or one on this computer")
	}
	u.Fragment, u.Host = "", strings.ToLower(u.Host)
	at = u.String()
	ctx, cancel := context.WithTimeout(ctx, 2*listFor)
	defer cancel()

	c := &Connector{MCP: at, Sign: Sign{Kind: SignNone}}
	title := ""
	if how == ServerKey {
		c.Sign = Sign{Kind: SignKey}
	} else if c.Sign, err = s.howToSign(ctx, at); err != nil {
		return "", err
	}
	if c.Sign.Kind == SignNone { // so it can be tried right now
		err := s.session(ctx, c, nil, func(cs *mcp.ClientSession) error {
			if r := cs.InitializeResult(); r != nil && r.ServerInfo != nil {
				title = oneLine(r.ServerInfo.Title)
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	name := s.serverName(u)
	return serverScript(name, cmp.Or(clip(title, 60), strings.ToUpper(name[:1])+strings.ReplaceAll(name[1:], "_", " ")), c), nil
}

// howToSign asks a server how it's signed in to, as MCP's authorization says.
func (s *Set) howToSign(ctx context.Context, at string) (sg Sign, err error) {
	host := func() string { u, _ := url.Parse(at); return u.Host }()
	hello := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"agentyard","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, at, strings.NewReader(hello))
	if err != nil {
		return sg, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", "agentyard")
	res, err := (&http.Client{Transport: s.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return sg, fmt.Errorf("%s couldn't be reached: %s", host, oauthSays(err))
	}
	res.Body.Close()
	refused := res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden
	if !refused && res.StatusCode != http.StatusOK {
		return sg, fmt.Errorf("there's no MCP server at that address: %s answered %s", host, res.Status)
	}
	var meta, scope string
	challenges, _ := oauthex.ParseWWWAuthenticate(res.Header.Values("WWW-Authenticate"))
	for _, c := range challenges {
		if c.Scheme == "bearer" {
			meta, scope = cmp.Or(meta, c.Params["resource_metadata"]), cmp.Or(scope, c.Params["scope"])
		}
	}
	// One that answers all may still want a sign-in for its tools, as Google's
	// do.
	about := s.resource(ctx, meta, at)
	if about == nil {
		if !refused {
			return Sign{Kind: SignNone}, nil
		}
		u, _ := url.Parse(at)
		u.Path, u.RawPath, u.RawQuery = "", "", ""
		about = &oauthex.ProtectedResourceMetadata{AuthorizationServers: []string{u.String()}} // as MCP had it first
	}
	for _, by := range about.AuthorizationServers {
		m, err := auth.GetAuthServerMetadata(ctx, by, s.client)
		if err != nil || m == nil {
			continue
		}
		sg = Sign{Kind: SignOAuth, Authorize: m.AuthorizationEndpoint, Token: m.TokenEndpoint, Register: m.RegistrationEndpoint, Scopes: about.ScopesSupported}
		if scope != "" {
			sg.Scopes = strings.Fields(scope)
		}
		if a, err := url.Parse(sg.Authorize); err == nil && a.Host == "accounts.google.com" && len(sg.Scopes) > 0 {
			sg.Google = true
			return sg, nil
		}
		if len(sg.Scopes) > 0 && slices.Contains(m.ScopesSupported, "offline_access") && !slices.Contains(sg.Scopes, "offline_access") {
			sg.Scopes = append(slices.Clone(sg.Scopes), "offline_access")
		}
		if about.Resource != "" {
			sg.Params = map[string]string{"resource": about.Resource}
		}
		return sg, nil
	}
	return Sign{Kind: SignKey}, nil // it wants something, and doesn't say what
}

// resource is what a server says about who may use it, nil if nothing.
func (s *Set) resource(ctx context.Context, meta, at string) *oauthex.ProtectedResourceMetadata {
	u, _ := url.Parse(at)
	root := u.Scheme + "://" + u.Host
	well := root + "/.well-known/oauth-protected-resource"
	try := []struct{ from, of string }{{meta, at}, {meta, root}, {meta, root + "/"}}
	if u.Path != "" && u.Path != "/" {
		try = append(try, struct{ from, of string }{well + u.EscapedPath(), at})
	}
	for _, of := range []string{at, root, root + "/"} {
		try = append(try, struct{ from, of string }{well, of})
	}
	for _, t := range try {
		if t.from == "" {
			continue
		}
		if m, err := oauthex.GetProtectedResourceMetadata(ctx, t.from, t.of, s.client); err == nil && m != nil && len(m.AuthorizationServers) > 0 {
			return m
		}
	}
	return nil
}

// serverName is a plugin's name for a server that isn't taken: linear for
// mcp.linear.app.
func (s *Set) serverName(u *url.URL) string {
	host := u.Hostname()
	name := "local"
	if !pluginindex.Loopback(u.Host) {
		l := strings.Split(host, ".")
		n := max(len(l)-2, 0)
		switch name = l[n]; {
		case len(l) > 2 && !slices.Contains([]string{"mcp", "api", "www", "server"}, l[0]):
			name = l[0] // gmailmcp.googleapis.com
		case n > 0 && len(name) <= 3:
			name = l[n-1] // mcp.example.co.uk
		}
	}
	name = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(name, "_"), "_")
	if t := strings.Trim(strings.TrimSuffix(strings.TrimPrefix(name, "mcp"), "mcp"), "_"); t != "" {
		name = t
	}
	if name == "" || name[0] < 'a' {
		name = "server_" + name
	}
	name = strings.TrimRight(name[:min(len(name), 26)], "_")
	is := func(n string) bool { // it's this one, which the user adds again
		c, err := s.get(n)
		return err == nil && c.MCP == u.String()
	}
	out := name
	for n := 2; s.exists(out) && !is(out); n++ {
		out = fmt.Sprintf("%s_%d", name, n)
	}
	return out
}

// serverScript is the plugin's text.
func serverScript(name, title string, c *Connector) string {
	var b strings.Builder
	fmt.Fprintf(&b, "-- An MCP server on the web. Its tools are what it says it has.\n-- https://github.com/guptap504/agentyard/blob/main/docs/connectors.md\n\nconnector {\n  api = 2,\n  name = %s,\n  title = %s,\n  mcp = %s,\n", luaText(name), luaText(title), luaText(c.MCP))
	list := func(l []string, in string) string {
		var b strings.Builder
		for _, x := range l {
			b.WriteString("\n" + in + "  " + luaText(x) + ",")
		}
		return b.String() + "\n" + in
	}
	switch sg := c.Sign; {
	case sg.Kind == SignKey:
		b.WriteString("  -- It goes in the header Authorization, after \"Bearer \". For another:\n  -- key { header = \"X-Api-Key\" }\n  sign_in = key {},\n")
	case sg.Google:
		fmt.Fprintf(&b, "  -- What it asks Google for: take out what you don't need.\n  sign_in = google {%s},\n", list(sg.Scopes, "  "))
	case sg.Kind == SignOAuth:
		fmt.Fprintf(&b, "  sign_in = oauth {\n    authorize = %s,\n    token = %s,\n", luaText(sg.Authorize), luaText(sg.Token))
		if sg.Register != "" {
			fmt.Fprintf(&b, "    register = %s,\n", luaText(sg.Register))
		}
		if len(sg.Scopes) > 0 {
			fmt.Fprintf(&b, "    scopes = {%s},\n", list(sg.Scopes, "    "))
		}
		if r := sg.Params["resource"]; r != "" {
			fmt.Fprintf(&b, "    params = { resource = %s },\n", luaText(r))
		}
		b.WriteString("  },\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// luaText is a text as Lua reads it.
func luaText(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := range len(s) {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < ' ' || c == 0x7f:
			fmt.Fprintf(&b, "\\%03d", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
