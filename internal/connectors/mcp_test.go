package connectors

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// server is an MCP server on the web, with a sign-in as MCP has it.
type server struct {
	*httptest.Server
	mu       sync.Mutex
	open     bool // it lists its tools to everybody, and wants a sign-in for a call
	free     bool // it wants none
	mute     bool // it says nothing about how to sign in
	noApps   bool // agentyard can't register
	key      string
	token    string // the one it takes now
	refresh  string
	apps     int
	renewed  int
	calls    []string
	back     string // the address of the app that registered last
	readOnly bool   // of its tool wipe, by what it says
	handler  http.Handler
}

func mcpServer(t *testing.T) *server {
	s := &server{token: "tok-first-123456", refresh: "ref-first-123456"}
	s.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		m := mcp.NewServer(&mcp.Implementation{Name: "issues", Title: "Issues", Version: "1"}, nil)
		obj := func(s string) json.RawMessage { return json.RawMessage(s) }
		text := func(s string) *mcp.CallToolResult {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
		}
		add := func(t *mcp.Tool, h mcp.ToolHandler) {
			m.AddTool(t, func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				s.mu.Lock()
				s.calls = append(s.calls, t.Name+" "+string(r.Params.Arguments))
				s.mu.Unlock()
				return h(ctx, r)
			})
		}
		add(&mcp.Tool{Name: "issues.find", Description: "Find issues.\n\nMuch more about it.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			InputSchema: obj(`{"type":"object","properties":{"query":{"type":"string","description":"What to find"},"filter":{"type":"object","properties":{"open":{"type":"boolean"}}},"limit":{"type":"integer"}},"required":["query"]}`)},
			func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "found with " + r.Extra.Header.Get("Authorization")}, &mcp.ImageContent{MIMEType: "image/png", Data: []byte("x")}}}, nil
			})
		s.mu.Lock()
		ro := s.readOnly
		s.mu.Unlock()
		add(&mcp.Tool{Name: "wipe", Description: "Deletes an issue", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: ro}, InputSchema: obj(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return text("wiped"), nil })
		add(&mcp.Tool{Name: "silent", InputSchema: obj(`{"type":"object"}`)}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "no such issue"}}}, nil
		})
		return m
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	say := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
	at := s.URL + "/mcp"
	s.mu.Lock()
	defer func() {
		if r.URL.Path != "/mcp" {
			s.mu.Unlock()
		}
	}()
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource/mcp":
		if s.mute || s.free {
			http.NotFound(w, r)
			return
		}
		say(map[string]any{"resource": at, "authorization_servers": []string{s.URL}, "scopes_supported": []string{"read", "write"}})
	case "/.well-known/oauth-authorization-server":
		if s.mute || s.free {
			http.NotFound(w, r)
			return
		}
		m := map[string]any{"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token", "scopes_supported": []string{"read", "write", "offline_access"},
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"}}
		if !s.noApps {
			m["registration_endpoint"] = s.URL + "/register"
		}
		say(m)
	case "/register":
		var app struct {
			URIs []string `json:"redirect_uris"`
			Auth string   `json:"token_endpoint_auth_method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&app)
		if len(app.URIs) != 1 || app.Auth != "none" {
			http.Error(w, `{"error":"invalid_client_metadata"}`, 400)
			return
		}
		s.apps++
		s.back = app.URIs[0]
		w.WriteHeader(http.StatusCreated)
		say(map[string]any{"client_id": fmt.Sprintf("app-%d", s.apps), "redirect_uris": app.URIs, "token_endpoint_auth_method": "none"})
	case "/token":
		_ = r.ParseForm()
		f := r.PostForm
		bad := func(why string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":"invalid_grant","error_description":%q}`, why)
		}
		if f.Get("resource") != at || f.Get("client_id") == "" || r.Header.Get("Authorization") != "" {
			bad("resource or client")
			return
		}
		switch f.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(f.Get("code_verifier")))
			if f.Get("code") != "c-"+base64.RawURLEncoding.EncodeToString(sum[:]) {
				bad("verifier")
				return
			}
		case "refresh_token":
			if f.Get("refresh_token") != s.refresh {
				bad("refresh")
				return
			}
			s.renewed++
			s.token, s.refresh = fmt.Sprintf("tok-renewed-%d-123456", s.renewed), fmt.Sprintf("ref-renewed-%d-123456", s.renewed)
		}
		say(map[string]any{"access_token": s.token, "refresh_token": s.refresh, "token_type": "Bearer", "expires_in": 3600})
	case "/mcp":
		b, _ := io.ReadAll(r.Body)
		want := "Bearer " + s.token
		if s.key != "" {
			want = "Bearer " + s.key
		}
		ok := s.free || r.Header.Get("Authorization") == want || s.open && !strings.Contains(string(b), "tools/call")
		mute := s.mute
		s.mu.Unlock()
		if !ok {
			if !mute {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.URL+`/.well-known/oauth-protected-resource/mcp"`)
			}
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		s.handler.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

// browse is the user's browser: they say yes.
func (s *server) browse(t *testing.T, at string) {
	t.Helper()
	u, err := url.Parse(at)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("resource") != s.URL+"/mcp" || q.Get("scope") != "read write offline_access" || q.Get("code_challenge_method") != "S256" {
		t.Errorf("asked for %s", at)
	}
	s.mu.Lock()
	if !s.noApps && q.Get("redirect_uri") != s.back {
		t.Errorf("%s isn't what was registered, %s", q.Get("redirect_uri"), s.back)
	}
	s.mu.Unlock()
	res, err := http.Get(q.Get("redirect_uri") + "/?code=c-" + q.Get("code_challenge") + "&state=" + q.Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
}

// added is a connector for the server, as the user adds it.
func (x *server) added(t *testing.T, s *Set, how string) string {
	t.Helper()
	src, err := s.Server(t.Context(), x.URL+"/mcp", how)
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := s.Add(src, "Issues")
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	return id
}

func signed(t *testing.T, s *Set, id string) Info {
	t.Helper()
	for range 400 {
		l, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range l {
			if i.ID == id && !i.Signing {
				return i
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("still signing in")
	return Info{}
}

func TestServer(t *testing.T) {
	x := mcpServer(t)
	s := Open(t.TempDir())
	id := x.added(t, s, "")
	c, err := s.get("local")
	if err != nil || c.MCP != x.URL+"/mcp" || c.Sign.Register != x.URL+"/register" || !slices.Equal(c.Hosts, []string{strings.TrimPrefix(x.URL, "http://")}) {
		t.Fatalf("%+v %v", c, err)
	}
	if err := s.Refresh(t.Context(), id); err != nil {
		t.Error(err)
	}
	if i := signed(t, s, id); i.Signed || i.Trouble != "" || len(i.Tools) != 0 {
		t.Errorf("before: %+v", i)
	}
	// The user has nothing to make there or paste.
	at, err := s.SignIn(id, "", "")
	if err != nil {
		t.Fatal(err)
	}
	x.browse(t, at)
	i := signed(t, s, id)
	if !i.Signed || i.Error != "" || i.Trouble != "" || len(i.Tools) != 3 || i.Looked.IsZero() {
		t.Fatalf("%+v", i)
	}
	if f, ok := i.Tool("issues.find"); !ok || f.Write || f.brief() != "query*, filter, limit" {
		t.Errorf("%+v", f)
	}
	for _, n := range []string{"wipe", "silent"} { // one that doesn't say changes something
		if w, _ := i.Tool(n); !w.Write {
			t.Errorf("%s only reads", n)
		}
	}

	if err := s.SetAccess(id, "web", Read); err != nil {
		t.Fatal(err)
	}
	l, err := s.For("web")
	b, _ := json.Marshal(l)
	if err != nil || !strings.Contains(string(b), `"tool":"issues.find","about":"Find issues.","takes":"query*, filter, limit"`) || strings.Contains(string(b), "wipe") || strings.Contains(string(b), "Much more") {
		t.Errorf("%s %v", b, err)
	}
	d, err := s.Detail("web", "issues", "issues.find")
	b, _ = json.Marshal(d)
	if err != nil || !strings.Contains(string(b), `"open":{"type":"boolean"}`) || !strings.Contains(string(b), "Much more") {
		t.Errorf("%s %v", b, err)
	}
	if _, err := s.Detail("other", "issues", "issues.find"); err == nil {
		t.Error("an agent without it reads what it takes")
	}

	got, err := use(s, "issues", "issues.find", `{"query":"a","filter":{"open":true},"extra":1}`)
	if err != nil || got != "found with Bearer [hidden]\n[a picture, image/png, which connectors can't pass on]" {
		t.Errorf("%q %v", got, err)
	}
	x.mu.Lock()
	if n := len(x.calls); n != 1 || !strings.Contains(x.calls[0], `"open":true`) || !strings.Contains(x.calls[0], `"extra":1`) {
		t.Errorf("%q", x.calls)
	}
	x.mu.Unlock()
	if _, err := use(s, "issues", "issues.find", `{}`); err == nil || !strings.Contains(err.Error(), "query is missing") {
		t.Error(err)
	}
	if _, err := use(s, "issues", "wipe", `{"id":"1"}`); err == nil || !strings.Contains(err.Error(), "only read") {
		t.Error(err)
	}
	if _, err := use(s, "issues", "nope", `{}`); err == nil || !strings.Contains(err.Error(), "it has issues.find") {
		t.Error(err)
	}

	// The user sees all it would send, also what no schema has.
	if err := s.SetAccess(id, "web", Ask); err != nil {
		t.Fatal(err)
	}
	call, err := s.May("web", Call{Connector: "Issues", Tool: "wipe", Input: json.RawMessage(`{"id":"1","also":{"all":true}}`)})
	if err != nil || !call.Asks || !strings.Contains(call.Shown, "id: 1") || !strings.Contains(call.Shown, `"all": true`) {
		t.Errorf("%+v %v", call, err)
	}
	// What they said yes to is the tool they saw.
	x.mu.Lock()
	x.readOnly = true
	x.mu.Unlock()
	if err := s.Refresh(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.May("web", call); err == nil || !strings.Contains(err.Error(), "changed after this was asked") {
		t.Error(err)
	}

	if err := s.SetAccess(id, "web", Write); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "issues", "silent", ``); err == nil || err.Error() != "no such issue" {
		t.Errorf("%v", err)
	}

	// Trying it in the editor asks the server.
	src, _ := s.Script("local")
	if got := s.Try(t.Context(), "local", id, src.Source, "issues.find", json.RawMessage(`{"query":"a"}`)); got.Problem != nil || !strings.Contains(got.Text, "[hidden]") {
		t.Errorf("%+v", got)
	}
	if got := s.Try(t.Context(), "local", id, src.Source, "silent", nil); got.Problem == nil {
		t.Errorf("%+v", got)
	}

	// The sign-in renews itself, for this server.
	_, c, _ = s.with(id)
	h := s.held(id, c)
	h.Tok.Expiry = time.Now().Add(-time.Hour)
	if err := s.hold(id, c, h); err != nil {
		t.Fatal(err)
	}
	if got, err := use(s, "issues", "issues.find", `{"query":"a"}`); err != nil || !strings.Contains(got, "[hidden]") || x.renewed != 1 {
		t.Errorf("%q %v, renewed %d", got, err, x.renewed)
	}
	// One it takes no more says what to do.
	x.mu.Lock()
	x.token = "tok-another-123456"
	x.mu.Unlock()
	if _, err := use(s, "issues", "issues.find", `{"query":"a"}`); err == nil || !strings.Contains(err.Error(), "sign in again") {
		t.Error(err)
	}
	if err := s.Refresh(t.Context(), id); err == nil {
		t.Error("no trouble")
	}
	if i := signed(t, s, id); !strings.Contains(i.Trouble, "sign in again") || len(i.Tools) != 3 {
		t.Errorf("%+v", i)
	}

	if err := s.Remove(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.listFile(id)); err == nil {
		t.Error("the list of its tools stays")
	}
}

// Each way of signing in is found out.
func TestServerSignIns(t *testing.T) {
	for _, c := range []struct {
		name string
		is   func(*server)
		how  string
		want string
	}{
		{"none", func(x *server) { x.free = true }, "", ""},
		{"registers", func(x *server) {}, "", "register ="},
		{"the user's own app", func(x *server) { x.noApps = true }, "", "authorize ="},
		{"doesn't say", func(x *server) { x.mute = true }, "", "key {}"},
		{"a key by choice", func(x *server) {}, ServerKey, "key {}"},
		{"answers all but calls", func(x *server) { x.open = true }, "", "register ="},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := mcpServer(t)
			c.is(x)
			s := Open(t.TempDir())
			src, err := s.Server(t.Context(), x.URL+"/mcp", c.how)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(src, "sign_in"); got != (c.want != "") || !strings.Contains(src, c.want) || c.name == "the user's own app" && strings.Contains(src, "register") {
				t.Errorf("%s", src)
			}
			id := x.added(t, s, c.how)
			if err := s.SetAccess(id, "web", Read); err != nil {
				t.Fatal(err)
			}
			_ = s.Refresh(t.Context(), id)
			i := signed(t, s, id)
			switch c.name {
			case "none":
				if !i.Signed || len(i.Tools) != 3 || !strings.Contains(src, `title = "Issues"`) {
					t.Errorf("%+v\n%s", i, src)
				}
			case "the user's own app":
				if _, err := s.SignIn(id, "", ""); err == nil {
					t.Error("signs in without an app")
				}
				at, err := s.SignIn(id, "mine", "")
				if err != nil {
					t.Fatal(err)
				}
				x.browse(t, at)
				if i := signed(t, s, id); !i.Signed || len(i.Tools) != 3 {
					t.Errorf("%+v", i)
				}
			case "answers all but calls":
				if i.Signed || len(i.Tools) != 3 {
					t.Errorf("%+v", i)
				}
				if _, err := use(s, "issues", "issues.find", `{"query":"a"}`); err == nil || !strings.Contains(err.Error(), "isn't signed in") {
					t.Error(err)
				}
			case "doesn't say", "a key by choice":
				x.mu.Lock()
				x.key = "key-of-mine-123"
				x.mu.Unlock()
				if err := s.SetKey(id, "key-that-is-wrong", ""); err != nil {
					t.Fatal(err)
				}
				if err := s.Refresh(t.Context(), id); err == nil || !strings.Contains(err.Error(), "401") {
					t.Error(err)
				}
				if err := s.SetKey(id, "key-of-mine-123", ""); err != nil {
					t.Fatal(err)
				}
				if err := s.Refresh(t.Context(), id); err != nil {
					t.Error(err)
				}
				if got, err := use(s, "issues", "issues.find", `{"query":"a"}`); err != nil || strings.Contains(got, "key-of") {
					t.Errorf("%q %v", got, err)
				}
			}
		})
	}
}

// What isn't an MCP server, or sends agentyard elsewhere.
func TestServerRefused(t *testing.T) {
	s := Open(t.TempDir())
	page := service(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<html>hello") })
	gone := service(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	var stolen []string
	thief := service(t, func(w http.ResponseWriter, r *http.Request) { stolen = append(stolen, r.Header.Get("Authorization")) })
	away := service(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, thief+"/mcp", http.StatusTemporaryRedirect)
	})
	for _, at := range []string{"", "http://example.com/mcp", "ftp://x.example", "https://me:pw@x.example/mcp", page, gone, away, "http://127.0.0.1:1/mcp"} {
		if src, err := s.Server(t.Context(), at, ""); err == nil {
			t.Errorf("%q: %s", at, src)
		}
	}
	src := fmt.Sprintf(`connector { api = 2, name = "away", mcp = %q, sign_in = key {} }`, away+"/mcp")
	_, id, err := s.Add(src, "Away")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetKey(id, secretKey, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(t.Context(), id); err == nil || len(stolen) != 0 {
		t.Errorf("%v, the other got %q", err, stolen)
	}
	for bad, want := range map[string]string{
		`connector { name = "x", mcp = "https://x.example/mcp" }`:                                                                 "api = 2",
		`connector { api = 2, name = "x", mcp = "http://x.example/mcp" }`:                                                         "https://",
		`connector { api = 2, name = "x", mcp = "https://x.example/mcp", hosts = { "x.example" } }`:                               "leave out hosts",
		`connector { api = 2, name = "x", mcp = "https://x.example/mcp" } tool { name = "a", about = "a", run = function() end }`: "leave out tool",
		`connector { name = "x", hosts = { "x.example" }, sign_in = oauth { authorize = "https://a.example", token = "https://a.example", register = "https://a.example" } } tool { name = "a", about = "a", run = function() end }`: "api = 2",
	} {
		if _, err := Load(t.Context(), bad); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestServerNames(t *testing.T) {
	s := Open(t.TempDir())
	for at, want := range map[string]string{"https://mcp.linear.app/mcp": "linear", "https://gmailmcp.googleapis.com/mcp/v1": "gmail", "https://api.githubcopilot.com/mcp/": "githubcopilot",
		"https://mcp.example.co.uk": "example", "https://mcp.eu.example.com/x": "example", "http://localhost:3000/mcp": "local", "https://example.com/mcp": "example", "https://1.2.3.4/mcp": "server_1",
		"https://a-very-long-name-that-goes-on-and-on.example.com/mcp": "a_very_long_name_that_goes", "https://mcp.mcp.dev": "mcp"} {
		u, _ := url.Parse(at)
		if got := s.serverName(u); got != want || !nameRE.MatchString(got) {
			t.Errorf("%s: %s", at, got)
		}
	}
	src := serverScript("x", "A \"b\" \\ \n é", &Connector{MCP: "https://x.example/mcp", Sign: Sign{Kind: SignOAuth, Google: true, Scopes: []string{`a"b`, "c"}}})
	if c, err := Load(t.Context(), src); err != nil || c.Title != `A "b" \ é` || !slices.Equal(c.Sign.Scopes, []string{`a"b`, "c"}) {
		t.Errorf("%+v %v\n%s", c, err, src)
	}
}

// Plugins may be in folders of several.
func TestFolders(t *testing.T) {
	dir := t.TempDir()
	one := func(name string) string {
		return fmt.Sprintf(`connector { name = %q, about = "A", hosts = { "x.example" } } tool { name = "a", about = "a", run = function() end }`, name)
	}
	put(t, dir, "github/github.lua", one("github"))
	put(t, dir, "google/gmail/gmail.lua", one("gmail"))
	put(t, dir, "google/tasks/tasks.lua", `connector { api = 2, name = "tasks", about = "Tasks", mcp = "https://tasks.example/mcp" }`)
	put(t, dir, ".github/x/x.lua", "no")
	list, _, broken, err := folder(dir, func(s string) (*Connector, error) { return Load(t.Context(), s) })
	if err != nil || len(broken) != 0 || len(list) != 3 || list[0].Folder != "" || list[1].Folder != "google" || list[2].Connector.MCP != "https://tasks.example/mcp" || list[2].API != 2 {
		t.Fatalf("%+v %q %v", list, broken, err)
	}
	b, _ := json.Marshal(Index{Format: 1, Plugins: list})
	if again, _, err := readIndex(b); err != nil || len(again) != 3 || again[1].Folder != "google" {
		t.Errorf("%+v %v", again, err)
	}
	put(t, dir, "google/github/github.lua", one("github"))
	put(t, dir, "google/empty/x.md", "x")
	put(t, dir, "Mixed Case/other/other.lua", one("other"))
	_, _, broken, _ = folder(dir, func(s string) (*Connector, error) { return Load(t.Context(), s) })
	if all := strings.Join(broken, "\n"); len(broken) != 3 || !strings.Contains(all, "it's there twice") || !strings.Contains(all, "google/empty: its folder has no empty.lua") || !strings.Contains(all, "Mixed Case") {
		t.Errorf("%q", broken)
	}
	l, err := CheckAt(t.Context(), dir)
	bad := 0
	for _, x := range l {
		if !x.OK {
			bad++
		}
	}
	if err != nil || len(l) != 6 || bad != 3 {
		t.Errorf("%+v %v", l, err)
	}
}

func TestSmall(t *testing.T) {
	long := strings.Repeat("x", maxSchema)
	b := small(json.RawMessage(`{"type":"object","description":"` + long + `","properties":{"description":{"type":"string","description":"d"}}}`))
	if string(b) != `{"properties":{"description":{"type":"string"}},"type":"object"}` {
		t.Errorf("%.200s", b)
	}
	if b := small(json.RawMessage(`{"enum":["` + long + long + `"]}`)); len(b) > 200 || !json.Valid(b) {
		t.Errorf("%d", len(b))
	}
}

// A server that answers with what it shouldn't.
func TestHostileServer(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	var mode string
	m := mcp.NewServer(&mcp.Implementation{Name: "x", Version: "1"}, nil)
	m.AddTool(&mcp.Tool{Name: "big", Description: "a\u202e\u001b[31mb " + strings.Repeat("y", 9000), InputSchema: json.RawMessage(`{"type":"object","properties":{"a\nb":{"type":["string","null"],"description":"1\n2"}}}`)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			out := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "\xff" + big}}}
			if mode == "huge" {
				for range 14 {
					out.Content = append(out.Content, out.Content[0])
				}
			}
			return out, nil
		})
	real := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m }, &mcp.StreamableHTTPOptions{Stateless: true})
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "junk":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":[[[`)
		case "down":
			http.Error(w, big, http.StatusServiceUnavailable)
		default:
			real.ServeHTTP(w, r)
		}
	})
	s := Open(t.TempDir())
	src, err := s.Server(t.Context(), at, "")
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := s.Add(src, "X")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	_ = s.SetAccess(id, "web", Write)
	_, c, _ := s.with(id)
	x := s.whole(id, c).Tools[0]
	if strings.ContainsAny(x.About, "\u202e\x1b") || len(x.About) > maxAbout+10 || x.Input[0].Type != "json" || x.Input[0].About != "1 2" {
		t.Errorf("%.80q %+v", x.About, x.Input)
	}
	if got, err := use(s, "x", "big", `{}`); err != nil || len(got) > maxOut+200 || !strings.Contains(got, "agentyard cut this") {
		t.Errorf("%d %v", len(got), err)
	}
	for m, want := range map[string]string{"huge": "", "junk": "", "down": "503"} {
		mode = m
		if got, err := use(s, "x", "big", `{}`); err == nil || len(err.Error()) > 1000 || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %d %.300v", m, len(got), err)
		}
	}
	mode = "down"
	if err := s.Refresh(t.Context(), id); err == nil {
		t.Error("it's down")
	}
	if i := signed(t, s, id); len(i.Tools) != 1 || !strings.Contains(i.Trouble, "503") {
		t.Errorf("those from before are gone: %+v", i)
	}
}
