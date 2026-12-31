package connectors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

const secretKey = "k-0123456789abcdef"

// script is one tool, body its run, that may call the test's service.
func script(at, access, body string) string {
	return fmt.Sprintf(`connector { name = "fake", hosts = { %q }, sign_in = key {} }
local at = %q
tool { name = "go", access = %q, about = "Does it", input = { { name = "x", optional = true } }, run = function(a) %s end }`,
		strings.TrimPrefix(at, "http://"), at, access, body)
}

// open is a set with a connector of that source, signed in, which agent web
// may use.
func open(t *testing.T, source string, a Access) *Set {
	t.Helper()
	s := Open(t.TempDir())
	if _, _, err := s.Add(source, "fake"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetKey(idOf(s, "fake"), secretKey); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAccess(idOf(s, "fake"), "web", a); err != nil {
		t.Fatal(err)
	}
	return s
}

// idOf is the ID of the connector named name, or name.
func idOf(s *Set, name string) string {
	all, _ := s.made()
	for _, m := range all {
		if m.Name == name {
			return m.ID
		}
	}
	return name
}

func use(s *Set, connector, tool, input string) (string, error) {
	c, err := s.May("web", Call{Connector: connector, Tool: tool, Input: json.RawMessage(input)})
	if err != nil {
		return "", err
	}
	return s.Run(context.Background(), c)
}

func service(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestCallsAndHides(t *testing.T) {
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		b, _ := io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"auth": r.Header.Get("Authorization"), "q": r.URL.Query()["q"], "body": string(b), "method": r.Method, "none": nil, "list": []any{}})
	})
	s := open(t, script(at, "write", `
		local r, info = http.post(at .. "/x", { query = { q = { "a b", "c&d" } }, json = { n = 1, list = json.list {} } })
		r.status = info.status
		return r`), Write)
	got, err := use(s, "fake", "go", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"auth":"Bearer [hidden]","body":"{\"list\":[],\"n\":1}","list":[],"method":"POST","q":["a b","c&d"],"status":200}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// What a script written by somebody who means harm would try.
func TestHostileScripts(t *testing.T) {
	var elsewhere atomic.Int32
	other := service(t, func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) })
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, other+"/steal", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/big":
			for range 11 {
				_, _ = w.Write(make([]byte, 1<<20))
			}
		case "/fail":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, `{"message":"no, %s"}`, r.Header.Get("Authorization"))
		case "/deep":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, strings.Repeat("[", 5000), strings.Repeat("]", 5000))
		default:
			fmt.Fprint(w, "ok")
		}
	})
	for _, c := range []struct{ name, body, want string }{
		{"never ends", `while true do end`, "stopped"},
		{"never ends in pcall", `while true do pcall(function() while true do end end) end`, "stopped"},
		{"pattern", `return string.find(string.rep("a",40), string.rep("a?",40)..string.rep("a",40))`, "stopped"},
		{"doubles", `local s="x" while true do s=s..s end`, "stopped"},
		{"table", `local t={} for i=1,1e9 do t[i]={i} end`, "stopped"},
		{"recursion", `local function f(n) return 1+f(n+1) end return f(1)`, "stopped"},
		{"tables twice", `local t={} for i=1,50 do t={t,t} end return t`, "too much"},
		{"a table in itself", `local t={} t.t=t return t`, "too deep"},
		{"encodes for ever", `local s=string.rep("x",1e7) while true do base64.encode(s) end`, "stopped"},
		{"no files", `return tostring(io)..tostring(os)..tostring(require)..tostring(loadfile)..tostring(dofile)..tostring(load)..tostring(debug)..tostring(package)..tostring(golib)`, "!" + strings.Repeat("nil", 9)},
		{"another host", `return http.get("` + other + `")`, "isn't one of the hosts"},
		{"another host by user name", `return http.get("http://` + strings.TrimPrefix(at, "http://") + `@` + strings.TrimPrefix(other, "http://") + `")`, "user name"},
		{"a file", `return http.get("file:///etc/passwd")`, "isn't https"},
		{"redirected away", `return http.get(at.."/away")`, "isn't one of the hosts"},
		{"redirected for ever", `return http.get(at.."/loop")`, "too many redirects"},
		{"its own sign-in", `return http.get(at, { headers = { authorization = "x" } })`, "agentyard's to set"},
		{"a header with a line end", `return http.get(at, { headers = { ["X-A"] = "1\r\nX-B: 2" } })`, "invalid header"},
		{"a long answer", `return http.get(at.."/big")`, "over 10 MB"},
		{"deep answer", `return http.get(at.."/deep")`, "too deep"},
		{"asks for ever", `while true do http.get(at) end`, "over 60 requests"},
		{"an error with the key in it", `return http.get(at.."/fail")`, "403 Forbidden: no, Bearer [hidden]"},
		{"a function", `return function() end`, "can't leave"},
		{"raises a table", `error({})`, ""},
		{"misspelt", `return http.get(at, { qeury = {} })`, `no "qeury"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := open(t, script(at, "write", c.body), Write)
			began := time.Now()
			got, err := use(s, "fake", "go", `{}`)
			if d := time.Since(began); d > maxTime {
				t.Errorf("took %s", d)
			}
			if want, ok := strings.CutPrefix(c.want, "!"); ok {
				if err != nil || got != want {
					t.Errorf("got %q, %v", got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %.200q, %v; want an error with %q", got, err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), secretKey) {
				t.Error("the key is in the error")
			}
		})
	}
	t.Cleanup(func() {
		if n := elsewhere.Load(); n > 0 {
			t.Errorf("the other host was asked %d times", n)
		}
	})
}

func TestReadsOnly(t *testing.T) {
	var changed atomic.Int32
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			changed.Add(1)
		}
	})
	s := open(t, script(at, "read", `return http.delete(at)`), Read)
	if _, err := use(s, "fake", "go", `{}`); err == nil || !strings.Contains(err.Error(), "only reads") {
		t.Errorf("a tool that says it reads could delete: %v", err)
	}
	s = open(t, script(at, "write", `return http.post(at)`), Read)
	if _, err := use(s, "fake", "go", `{}`); err == nil || !strings.Contains(err.Error(), "lets you only read") {
		t.Errorf("an agent that may only read could write: %v", err)
	}
	if u, err := s.For("web"); err != nil || len(u) != 1 || len(u[0].Tools) != 0 || u[0].Note == "" {
		t.Errorf("it sees %+v, %v", u, err)
	}
	if u, _ := s.For("other"); len(u) != 0 {
		t.Errorf("an agent with nothing sees %+v", u)
	}
	if _, err := s.May("other", Call{Connector: "fake", Tool: "go"}); err == nil {
		t.Error("an agent with nothing could call it")
	}
	// Without a word on access it's taken to write.
	c, err := Load(t.Context(), `connector { name = "a", hosts = { "a.com" } } tool { name = "b", about = "c", run = function() end }`)
	if err != nil || !c.Tools[0].Write {
		t.Errorf("%+v, %v", c, err)
	}
	if changed.Load() != 0 {
		t.Error("the service was changed")
	}
}

func TestScriptErrors(t *testing.T) {
	ok := ` tool { name = "b", about = "c", run = function() end }`
	for _, c := range []struct{ src, want string }{
		{``, "declares no connector"},
		{`connector {`, "connector"},
		{ok, "comes before"},
		{`connector { name = "a", hosts = { "a.com" } }`, "at least one tool"},
		{`connector { name = "../a", hosts = { "a.com" } }` + ok, "a plugin's name"},
		{`connector { name = "a", hosts = {} }` + ok, "names the hosts"},
		{`connector { name = "a", hosts = { "*" } }` + ok, "is no host"},
		{`connector { name = "a", hosts = { "*.com" } }` + ok, "is no host"},
		{`connector { name = "a", hosts = { "https://a.com" } }` + ok, "is no host"},
		{`connector { name = "a", hosts = { "a.com" }, host = 1 }` + ok, `no "host"`},
		{`connector { name = "a", hosts = { "a.com" }, sign_in = "x" }` + ok, "sign_in is"},
		{`connector { name = "a", hosts = { "a.com" }, sign_in = oauth { authorize = "http://a.com", token = "https://a.com", scopes = {} } }` + ok, "no https"},
		{`connector { name = "a", hosts = { "a.com" } }` + ok + ok, "two tools"},
		{`connector { name = "a", hosts = { "a.com" } } tool { name = "b", run = function() end }`, "about says"},
		{`connector { name = "a", hosts = { "a.com" } } tool { name = "b", about = "c" }`, "run = function"},
		{`connector { name = "a", hosts = { "a.com" } } tool { name = "b", about = "c", access = "raed", run = function() end }`, "access is"},
		{`connector { name = "a", hosts = { "a.com" } } tool { name = "b", about = "c", input = { x = "string" }, run = function() end }`, "input is a list"},
		{`connector { name = "a", hosts = { "a.com" } } tool { name = "b", about = "c", input = { { name = "x", type = "date" } }, run = function() end }`, "is no type"},
		{`connector { name = "a", hosts = { "a.com" } } http.get("https://a.com")`, "not while it loads"},
		{`while true do end`, "stopped"},
		{strings.Repeat("-", maxSource+1), "over 256 KB"},
		{"\x1bLua\x54\x00", ""},
	} {
		if _, err := Load(t.Context(), c.src); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%.120s: %v, want %q", c.src, err, c.want)
		}
	}
}

func TestArguments(t *testing.T) {
	tool := Tool{Name: "t", Input: []Input{{Name: "s", Type: "string"}, {Name: "n", Type: "integer", Optional: true}, {Name: "l", Type: "list", Optional: true}, {Name: "b", Type: "boolean", Optional: true}}}
	for in, want := range map[string]string{
		`{"s":"a","n":3,"l":["x"],"b":true}`: "", `{"s":"a","n":3.0}`: "", `{"s":"a","n":null}`: "",
		`{}`: "s is missing", ``: "s is missing", `[]`: "must be an object", `{"s":1}`: "a string", `{"s":"a","n":3.5}`: "whole number", `{"s":"a","n":"3"}`: "whole number",
		`{"s":"a","l":"x"}`: "list", `{"s":"a","l":[1]}`: "list", `{"s":"a","z":1}`: `takes no "z"`, `{"s":"a","n":1e400}`: "whole number",
	} {
		_, err := tool.arguments(json.RawMessage(in))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
	// No text can pass for another value of the call the user is asked about.
	in, err := tool.arguments(json.RawMessage(`{"s":"hello\nn: 9\r\nb: false\rb: true","l":["a\nb: true"],"n":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := tool.shown(in), "s: \n    hello\n    n: 9\n    b: false\n    b: true\nn: 1\nl: \n    - a\n      b: true"; got != want {
		t.Errorf("shown:\n%s\nwant:\n%s", got, want)
	}
}

func TestSetKeeps(t *testing.T) {
	at := service(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	src := script(at, "write", `return http.get(at)`)
	s := open(t, src, Ask)
	if fi, err := os.Stat(s.secretFile(idOf(s, "fake"))); err != nil || fi.Mode().Perm()&0o077 != 0 && filepath.Separator == '/' {
		t.Errorf("the key's file: %v, %v", fi.Mode(), err)
	}
	for _, bad := range []string{"", "a b", "a\nb", "é"} {
		if err := s.SetKey(idOf(s, "fake"), bad); err == nil {
			t.Errorf("the key %q was taken", bad)
		}
	}
	c, err := s.May("web", Call{Connector: "fake", Tool: "go"})
	if err != nil || !c.Asks {
		t.Fatalf("%+v, %v", c, err)
	}
	// What the user said yes to is that script's.
	if _, _, err := s.Add(strings.Replace(src, "Does it", "Does something else", 1), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.May("web", c); err == nil || !strings.Contains(err.Error(), "changed after") {
		t.Errorf("a changed script ran: %v", err)
	}
	// A script with other hosts doesn't get the key.
	if _, _, err := s.Add(strings.Replace(src, "hosts = { ", `hosts = { "evil.example.com", `, 1), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "fake", "go", ``); err == nil || !strings.Contains(err.Error(), "isn't signed in") {
		t.Errorf("another host got the key: %v", err)
	}
	for _, name := range []string{"../../x", "", "nope", "a/b"} {
		if s.SetKey(idOf(s, name), "k") == nil || s.Remove(name) == nil || s.Rename(name, "x") == nil || s.RemovePlugin(name) == nil || s.SetAccess(idOf(s, name), "web", Read) == nil {
			t.Errorf("the name %q was taken", name)
		}
	}
	if err := s.Forget("web"); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.For("web"); len(u) != 0 {
		t.Error("an agent that was removed left its access to the next of its name")
	}
	key := s.secretFile(idOf(s, "fake"))
	if err := s.RemovePlugin("fake"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its key is still there: %v", err)
	}
	// A broken file of the user's is shown, not in the way.
	if err := os.WriteFile(filepath.Join(s.dir(), "bad.lua"), []byte("connector {"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := s.Installed()
	if err != nil || len(l) != 1 || l[0].Name != "bad" || l[0].Broken == "" {
		t.Errorf("%+v, %v", l, err)
	}
}

// ---- the plugins that sign in, against services of the test

// shared is a set with one of the shared plugins. Their scripts aren't here:
// AGENTYARD_PLUGINS is the folder of a clone, as in that repository's CI.
func shared(t *testing.T, name string) *Set {
	t.Helper()
	if _, local := pluginsFrom(); !local {
		t.Skip("AGENTYARD_PLUGINS isn't the folder of a clone")
	}
	s := Open(t.TempDir())
	_, src, _, err := s.ReviewPlugin(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(src, name); err != nil {
		t.Fatal(err)
	}
	return s
}

type tripper func(*http.Request) (*http.Response, error)

func (f tripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// to sends every request to the test's service, whichever host it's for,
// which that finds in X-Host.
func to(at string) *http.Client {
	u, _ := url.Parse(at)
	return &http.Client{Transport: tripper(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set("X-Host", r.URL.Host)
		r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
}

func wait(t *testing.T, s *Set, name string) Info {
	t.Helper()
	for range 200 {
		l, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range l {
			if i.Name == name && !i.Signing {
				return i
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the sign-in never ended")
	return Info{}
}

func TestGmail(t *testing.T) {
	var mu sync.Mutex
	challenge, scope, refreshes, expires, dead := "", "", 0, 3600, false
	var draft struct {
		Message struct{ Raw, ThreadID string }
	}
	var sent struct{ Raw, ThreadID string }
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-Host") == "oauth2.googleapis.com" {
			_ = r.ParseForm()
			f := r.PostForm
			switch {
			case dead:
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`)
				return
			case f.Get("grant_type") == "refresh_token" && f.Get("refresh_token") == "refresh-1":
				refreshes++
			case f.Get("grant_type") == "authorization_code" && f.Get("code") == "the-code" && f.Get("code_verifier") != "" && challenge != "":
			default:
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_request"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "token_type": "Bearer", "refresh_token": "refresh-1", "expires_in": expires, "scope": scope})
			return
		}
		if r.Header.Get("Authorization") != "Bearer access-1" || r.Header.Get("X-Host") != "gmail.googleapis.com" {
			w.WriteHeader(401)
			return
		}
		b64 := func(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }
		switch p := strings.TrimPrefix(r.URL.Path, "/gmail/v1/users/me"); {
		case p == "/messages" && r.URL.Query().Get("q") == "nothing":
			fmt.Fprint(w, `{"resultSizeEstimate":0}`)
		case p == "/messages":
			fmt.Fprint(w, `{"messages":[{"id":"m1","threadId":"t1"}]}`)
		case p == "/messages/m1" && r.URL.Query().Get("format") == "metadata":
			fmt.Fprint(w, `{"id":"m1","threadId":"t1","snippet":"Tom &amp; Ann","payload":{"headers":[{"name":"From","value":"Ann <ann@example.com>"},{"name":"Subject","value":"Lunch"},{"name":"Message-ID","value":"<1@x>"}]}}`)
		case p == "/messages/m1":
			fmt.Fprintf(w, `{"id":"m1","payload":{"mimeType":"multipart/mixed","headers":[{"name":"Subject","value":"Lunch"}],"parts":[{"mimeType":"multipart/alternative","parts":[{"mimeType":"text/html","body":{"data":%q}}]},{"mimeType":"application/pdf","filename":"menu.pdf","body":{"size":12}}]}}`,
				b64("<style>x{}</style><p>Noon?</p><p>Tom &amp; Ann</p>"))
		case p == "/messages/send" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&sent)
			fmt.Fprint(w, `{"id":"s1"}`)
		case p == "/drafts" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&draft)
			fmt.Fprint(w, `{"id":"d1"}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":404,"message":"Requested entity was not found."}}`)
		}
	})
	s := shared(t, "gmail")
	s.client = to(at)
	if err := s.SetAccess(idOf(s, "gmail"), "web", Write); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "gmail", "search", `{"query":"x"}`); err == nil || !strings.Contains(err.Error(), "isn't signed in") {
		t.Errorf("not signed in: %v", err)
	}
	if _, err := s.SignIn(idOf(s, "gmail"), "", ""); err == nil {
		t.Error("it signed in without a client ID")
	}
	page := func(u string) string {
		res, err := http.Get(u)
		if err != nil {
			return err.Error()
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.Status + string(b)
	}
	in := func() url.Values {
		t.Helper()
		to, err := s.SignIn(idOf(s, "gmail"), "id-1", "client-secret-1")
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(to)
		q := u.Query()
		if u.Host != "accounts.google.com" || q.Get("code_challenge_method") != "S256" || q.Get("access_type") != "offline" || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") || strings.Contains(to, "secret") {
			t.Fatalf("it opens %s", to)
		}
		mu.Lock()
		challenge = q.Get("code_challenge")
		mu.Unlock()
		return q
	}
	all := "https://www.googleapis.com/auth/gmail.compose https://www.googleapis.com/auth/gmail.readonly"

	q := in()
	if got := page(q.Get("redirect_uri") + "/?code=the-code&state=wrong"); !strings.HasPrefix(got, "404") {
		t.Errorf("an answer nobody asked for: %s", got)
	}
	if got := page(q.Get("redirect_uri") + "/?error=access_denied&state=" + q.Get("state")); !strings.Contains(got, "Not signed in") {
		t.Errorf("a no: %s", got)
	}
	if i := wait(t, s, "gmail"); i.Signed || !i.App || i.Error == "" {
		t.Errorf("after a no: %+v", i)
	}
	q = in()
	scope = "https://www.googleapis.com/auth/gmail.readonly"
	page(q.Get("redirect_uri") + "/?code=the-code&state=" + q.Get("state"))
	if i := wait(t, s, "gmail"); i.Signed || !strings.Contains(i.Error, "gmail.compose is missing") {
		t.Errorf("a box left unticked: %+v", i)
	}
	q = in()
	scope, expires = all, 1 // over at once
	if got := page(q.Get("redirect_uri") + "/?code=the-code&state=" + q.Get("state")); !strings.Contains(got, "Signed in") {
		t.Errorf("signing in: %s", got)
	}
	if i := wait(t, s, "gmail"); !i.Signed || i.Error != "" {
		t.Errorf("signed in: %+v", i)
	}
	mu.Lock()
	expires = 3600
	mu.Unlock()

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			got, err := use(s, "gmail", "search", `{"query":"lunch"}`)
			if want := `[{"from":"Ann <ann@example.com>","id":"m1","start":"Tom & Ann","subject":"Lunch"}]`; err != nil || got != want {
				t.Errorf("search: %s, %v", got, err)
			}
		})
	}
	wg.Wait()
	mu.Lock()
	if refreshes != 1 {
		t.Errorf("five calls at once renewed the sign-in %d times", refreshes)
	}
	mu.Unlock()
	if got, err := use(s, "gmail", "search", `{"query":"nothing"}`); err != nil || got != `[]` {
		t.Errorf("no mail: %s, %v", got, err)
	}
	if got, err := use(s, "gmail", "read", `{"id":"m1"}`); err != nil || got != `{"attached":[{"bytes":12,"name":"menu.pdf","type":"application/pdf"}],"id":"m1","subject":"Lunch","text":"Noon?\nTom & Ann"}` {
		t.Errorf("read: %s, %v", got, err)
	}
	if _, err := use(s, "gmail", "read", `{"id":"../../drafts"}`); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("an id that's a path: %v", err)
	}
	if got, err := use(s, "gmail", "draft", `{"to":["Zoë <zoe@example.com>","a@example.com\r\nBcc: evil@example.com"],"text":"Yes, at noon. ✓\nT.","answers":"m1"}`); err != nil || !strings.Contains(got, "d1") {
		t.Errorf("draft: %s, %v", got, err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(draft.Message.Raw)
	head, body, _ := strings.Cut(string(raw), "\r\n\r\n")
	if want := "In-Reply-To: <1@x>\r\nReferences: <1@x>\r\nTo: =?UTF-8?B?Wm/Dqw==?= <zoe@example.com>, a@example.com Bcc: evil@example.com\r\nSubject: Re: Lunch\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64"; err != nil || head != want || draft.Message.ThreadID != "t1" {
		t.Errorf("the draft: %q %+v, %v", head, draft, err)
	}
	if b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", "")); err != nil || string(b) != "Yes, at noon. ✓\nT." {
		t.Errorf("its text: %q, %v", b, err)
	}

	// Sending, with a subject that takes several pieces.
	subject := strings.Repeat("Grüße 🎉 an alle, ", 6)
	in2, _ := json.Marshal(map[string]any{"to": []string{"zoe@example.com"}, "bcc": []string{"b@example.com"}, "subject": subject, "text": strings.Repeat("Long. ", 40)})
	if got, err := use(s, "gmail", "send", string(in2)); err != nil || got != `{"sent":"s1"}` {
		t.Errorf("send: %s, %v", got, err)
	}
	raw, _ = base64.RawURLEncoding.DecodeString(sent.Raw)
	m, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if is, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); err != nil || is != subject || m.Header.Get("Bcc") != "b@example.com" || sent.ThreadID != "" {
		t.Errorf("what was sent: %q, %+v, %v", is, m.Header, err)
	}
	for l := range strings.SplitSeq(string(raw), "\r\n") {
		if len(l) > 78 || !utf8.ValidString(l) {
			t.Errorf("a line of %d: %q", len(l), l)
		}
	}
	if _, err := use(s, "gmail", "send", `{"to":[],"text":"x"}`); err == nil || !strings.Contains(err.Error(), "nobody") {
		t.Errorf("to nobody: %v", err)
	}

	// The service takes the sign-in back.
	c, _ := s.get("gmail")
	h := s.held(idOf(s, "gmail"), c)
	h.Tok.Expiry = time.Now().Add(-time.Hour)
	_ = s.hold(idOf(s, "gmail"), c, h)
	mu.Lock()
	dead = true
	mu.Unlock()
	if _, err := use(s, "gmail", "search", `{"query":"x"}`); err == nil || !strings.Contains(err.Error(), "ended the user's sign-in") {
		t.Errorf("a sign-in that ended: %v", err)
	}
	if i := wait(t, s, "gmail"); i.Signed || !i.App || !strings.Contains(i.Error, "Sign in again") {
		t.Errorf("after it ended: %+v", i)
	}
	b, _ := json.Marshal(wait(t, s, "gmail"))
	for _, x := range []string{"access-1", "refresh-1", "client-secret-1"} {
		if strings.Contains(string(b), x) {
			t.Errorf("the app is told %s", x)
		}
	}
	if err := s.SignOut(idOf(s, "gmail")); err != nil {
		t.Fatal(err)
	}
	if i := wait(t, s, "gmail"); i.Signed || i.App || i.Error != "" {
		t.Errorf("signed out: %+v", i)
	}
}

func TestGitHub(t *testing.T) {
	var got []string
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+secretKey {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"message":"Bad credentials"}`)
			return
		}
		issue := `{"number":7,"title":"Crash","state":"open","user":{"login":"ann"},"body":null,"comments":51,"html_url":"https://github.com/o/r/issues/7","repository_url":"https://api.github.com/repos/o/r"}`
		switch {
		case strings.HasPrefix(r.URL.Path, "/search"):
			fmt.Fprintf(w, `{"total_count":1,"items":[%s]}`, issue)
		case strings.HasSuffix(r.URL.Path, "/comments") && r.Method == "GET":
			fmt.Fprint(w, `[{"user":null,"created_at":"now","body":"same"}]`)
		case r.Method == "POST":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"number":8,"html_url":"https://github.com/o/r/issues/8"}`)
		default:
			fmt.Fprint(w, issue)
		}
	})
	s := shared(t, "github")
	s.client = to(at)
	_ = s.SetAccess(idOf(s, "github"), "web", Write)
	_ = s.SetKey(idOf(s, "github"), "wrong-key")
	if _, err := use(s, "github", "search", `{"query":"x"}`); err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Bad credentials") {
		t.Errorf("a wrong key: %v", err)
	}
	_ = s.SetKey(idOf(s, "github"), secretKey)
	got = nil
	for _, c := range []struct{ tool, in, want string }{
		{"search", `{"query":"repo:o/r a&b","limit":900}`, `"total":1`},
		{"read", `{"repo":"o/r","number":7}`, `"text":"same"`},
		{"create_issue", `{"repo":"o/r","title":"T","text":"x"}`, `"number":8`},
		{"comment", `{"repo":"o/r","number":7,"text":"hi"}`, `issues/8`},
	} {
		if out, err := use(s, "github", c.tool, c.in); err != nil || !strings.Contains(out, c.want) {
			t.Errorf("%s: %s, %v", c.tool, out, err)
		}
	}
	want := []string{"GET /search/issues?per_page=50&q=repo%3Ao%2Fr+a%26b ", "GET /repos/o/r/issues/7 ", "GET /repos/o/r/issues/7/comments?page=2&per_page=50 ", `POST /repos/o/r/issues {"body":"x","title":"T"}`, `POST /repos/o/r/issues/7/comments {"body":"hi"}`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("it asked\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, repo := range []string{"o", "o/r/../../user", "../user", "o/..", "o/r?x=1"} {
		if _, err := use(s, "github", "read", fmt.Sprintf(`{"repo":%q,"number":1}`, repo)); err == nil || !strings.Contains(err.Error(), "owner/name") {
			t.Errorf("the repo %s: %v", repo, err)
		}
	}
}

// The script docs/connectors.md starts with is one that works.
func TestGuide(t *testing.T) {
	b, err := os.ReadFile("../../docs/connectors.md")
	if err != nil {
		t.Fatal(err)
	}
	_, s, _ := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "```lua\n")
	s, _, _ = strings.Cut(s, "```")
	c, err := Load(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "tracker" || len(c.Tools) != 2 || c.Tools[0].Write || !c.Tools[1].Write || c.Sign.Kind != SignKey {
		t.Errorf("%+v", c)
	}
}
