package luaharness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

type trip func(*http.Request) (*http.Response, error)

func (t trip) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func res(status int, body string, headers ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Add(headers[i], headers[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1}
}

// echo is a service that answers with the request, and notes it.
func echo(seen *[]string) *http.Client {
	var mu sync.Mutex
	return &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		b := ""
		if r.Body != nil {
			got, _ := io.ReadAll(r.Body)
			b = string(got)
		}
		if seen != nil {
			*seen = append(*seen, fmt.Sprintf("%s %s %s %q", r.Method, r.URL, r.Header.Get("Authorization"), b))
		}
		return res(200, fmt.Sprint(r.URL, r.Header, b), "X-Echo", r.Header.Get("Authorization")), nil
	})}
}

// answering is a harness that answers as body says, and what it asks.
func answering(t *testing.T, body string) *harness.Answer {
	t.Helper()
	a := made(t, parts{auth: `answers = { { host = "api.example.com", path = "/me", serve = function(r, key) ` + body + ` end } }`})
	if err := a.Load(); err != nil {
		t.Fatal(err)
	}
	return &a.Auth().Answers[0]
}

func TestServe(t *testing.T) {
	var seen []string
	client := echo(&seen)
	ask := func(body, method, target, auth string) *httptest.ResponseRecorder {
		seen = nil
		r := httptest.NewRequest(method, target, strings.NewReader("hi"))
		r.Header.Set("Authorization", auth)
		r.Header.Set("Proxy-Authorization", "Basic x")
		w := httptest.NewRecorder()
		answering(t, body).Serve(w, r, []byte(madeUp), client)
		return w
	}
	const pass = `return { pass = { url = "https://api.example.com" .. r.path .. "?" .. r.query, headers = { Authorization = key:with_prefix(r.scheme .. " ") } } }`
	w := ask(pass, "POST", "https://x/me/a%2Fb?c=d", "token placeholder")
	if want := `POST https://api.example.com/me/a%2Fb?c=d token ` + madeUp + ` "hi"`; w.Code != 200 || len(seen) != 1 || seen[0] != want || strings.Contains(w.Body.String(), "Proxy-Authorization") {
		t.Errorf("%d %q", w.Code, seen)
	}
	// An answer of its own.
	if w = ask(`return { status = 405, text = "only " .. r.method }`, "GET", "https://x/me", ""); w.Code != 405 || w.Body.String() != "only GET\n" || len(seen) != 0 {
		t.Errorf("%d %q", w.Code, w.Body)
	}
	if w = ask(`return { status = 200, type = "application/json", text = "{}" }`, "GET", "https://x/me", ""); w.Code != 200 || w.Body.String() != "{}" || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("%d %q", w.Code, w.Body)
	}
	// One made of what the service says, asked the way the daemon asks.
	if w = ask(`local a = http.get("https://api.example.com/plan", { headers = { ["X-Key"] = key } }) return { status = a.status, text = tostring(a.body) }`, "GET", "https://x/me", ""); w.Code != 200 || w.Body.String() != "[hidden]\n" || len(seen) != 1 {
		t.Errorf("%d %q %q", w.Code, w.Body, seen)
	}

	var said []string
	defer SetReport(SetReport(func(_, fn string, err error) { said = append(said, fn+": "+err.Error()) }))
	for what, body := range map[string]string{
		"another host":            `return { pass = { url = "https://evil.example.com/", headers = { Authorization = key } } }`,
		"a host like it":          `return { pass = { url = "https://api.example.com.evil.com/", headers = { Authorization = key } } }`,
		"another port":            `return { pass = { url = "https://api.example.com:8443/", headers = { Authorization = key } } }`,
		"a name before the host":  `return { pass = { url = "https://api.example.com@evil.example.com/", headers = { Authorization = key } } }`,
		"in the open":             `return { pass = { url = "http://api.example.com/", headers = { Authorization = key } } }`,
		"the login in an address": `return { pass = { url = key:with_prefix("https://api.example.com/") } }`,
		"the login in a text":     `return { status = 200, text = key }`,
		"the login in its kind":   `return { status = 200, type = key, text = "x" }`,
		"joined to a text":        `return { status = 200, text = "x" .. key }`,
		"raised":                  `error(key)`,
		"said as a failure":       `return { pass = { url = "https://api.example.com/", failed = key } }`,
		"a header of the line":    `return { pass = { url = "https://api.example.com/", headers = { ["proxy-authorization"] = key } } }`,
		"the login to another":    `http.get("https://evil.example.com/", { headers = { A = key } })`,
		"the login in a query":    `http.get("https://api.example.com/", { query = { a = key } })`,
		"the login in a body":     `http.post("https://api.example.com/", { json = { a = key } })`,
		"what came back":          `return { status = 200, text = http.get("https://api.example.com/", { headers = { A = key } }).body }`,
		"no status":               `return { text = "x" }`,
		"nothing":                 ``,
		"a mistake":               `return { stauts = 200 }`,
		"too many":                `for i = 1, 11 do http.get("https://api.example.com/") end`,
	} {
		said = nil
		w := ask(body, "GET", "https://x/me", "Bearer placeholder")
		if w.Code != http.StatusBadGateway || len(said) != 1 {
			t.Errorf("%s: %d, %q", what, w.Code, said)
		}
		if gives(fmt.Sprint(w.Body, w.Header(), said)) {
			t.Errorf("%s: it got out: %s %v %q", what, w.Body, w.Header(), said)
		}
		for _, s := range seen {
			if !strings.Contains(s, " https://api.example.com/") {
				t.Errorf("%s: %s", what, s)
			}
		}
	}
}

// A redirect is followed to where the script may ask, and a login goes along
// only to the same host.
func TestRedirects(t *testing.T) {
	var seen []string
	to := ""
	client := &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.URL.String()+" "+r.Header.Get("X-Key"))
		if len(seen) > 1 && to != "https://api.example.com/loop" {
			return res(200, "there"), nil
		}
		return res(302, "moved", "Location", to), nil
	})}
	src := made(t, parts{auth: `answers = { { host = "api.example.com", path = "/me", serve = function(r, key)
		return { pass = { url = "https://api.example.com/me", headers = { ["X-Key"] = key }, failed = "no way" } } end } }`})
	text, _ := fs.ReadFile(src.files, "tester.lua")
	a := New("tester", fstest.MapFS{"tester.lua": {Data: []byte(strings.Replace(string(text), `hosts = { "api.example.com" }`, `hosts = { "api.example.com", "files.example.com" }`, 1))}})
	for _, c := range []struct {
		to   string
		code int
		seen []string
	}{
		{"/other", 200, []string{"https://api.example.com/me " + madeUp, "https://api.example.com/other " + madeUp}},
		{"https://files.example.com/x", 200, []string{"https://api.example.com/me " + madeUp, "https://files.example.com/x "}},
		{"https://evil.example.com/x", 302, []string{"https://api.example.com/me " + madeUp}},
		{"http://api.example.com/x", 302, []string{"https://api.example.com/me " + madeUp}},
	} {
		seen, to = nil, c.to
		w := httptest.NewRecorder()
		a.Auth().Answers[0].Serve(w, httptest.NewRequest("GET", "https://x/me", nil), []byte(madeUp), client)
		if w.Code != c.code || !slices.Equal(seen, c.seen) {
			t.Errorf("%s: %d %q", c.to, w.Code, seen)
		}
	}
	seen, to = nil, "https://api.example.com/loop"
	w := httptest.NewRecorder()
	a.Auth().Answers[0].Serve(w, httptest.NewRequest("GET", "https://x/me", nil), []byte(madeUp), client)
	if w.Code != 502 || w.Body.String() != "no way\n" {
		t.Errorf("without an end: %d %q", w.Code, w.Body)
	}
}

func TestLookup(t *testing.T) {
	lookup := func(body string, client *http.Client, functions string) (harness.LoginMeta, error) {
		a := made(t, parts{auth: `host = { lookup = ` + body + ` }`, functions: functions})
		a.Client = client
		if err := a.Load(); err != nil {
			t.Fatal(err)
		}
		return a.Auth().Host.Lookup(context.Background(), madeUp)
	}
	var seen []string
	plan := &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.Header.Get("Authorization"))
		return res(200, `{"plan":"pro","token":"`+madeUp+`"} and more`), nil
	})}
	const ask = `function(key)
		assert(is_sealed(key))
		local r = http.get("https://api.example.com/me", { headers = { Authorization = key:with_prefix("Bearer ") } })
		local v = json.first(r.body, { plan = "string", token = "secret" })
		assert(is_sealed(v.token))
		return { subscription_type = v.plan }
	end`
	m, err := lookup(ask, plan, "")
	if err != nil || m.SubscriptionType != "pro" || len(seen) != 1 || seen[0] != "Bearer "+madeUp {
		t.Errorf("%+v %v %q", m, err, seen)
	}
	// By name, it has the login sealed all the same.
	if m, err = lookup(`later("ask")`, plan, "ask = "+ask); err != nil || m.SubscriptionType != "pro" {
		t.Errorf("by name: %+v %v", m, err)
	}
	for what, body := range map[string]string{
		"the login as what's shown": `function(key) return { subscription_type = key } end`,
		"what came back":            `function(key) return { subscription_type = http.get("https://api.example.com/me", { headers = { A = key } }).body } end`,
		"its token, as a text":      `function(key) return { subscription_type = json.first(http.get("https://api.example.com/me").body, { token = "string" }).token } end`,
		"raised":                    `function(key) error("x" .. key) end`,
		"to another host":           `function(key) http.get("https://evil.example.com/me", { headers = { A = key } }) end`,
	} {
		if m, err := lookup(body, plan, ""); err == nil || gives(err.Error()) || gives(fmt.Sprint(m)) {
			t.Errorf("%s: %+v %v", what, m, err)
		}
	}
	// What goes wrong on the way is said without the address.
	bad := &http.Client{Transport: trip(func(*http.Request) (*http.Response, error) { return nil, errors.New("no network") })}
	if _, err := lookup(`function(key) http.get("https://api.example.com/me?a=b") end`, bad, ""); err == nil || err.Error() != "api.example.com: no network" {
		t.Errorf("%v", err)
	}
}

// http is for what's about a login: a hook or a start asks no service.
func TestHTTPOnlyWithALogin(t *testing.T) {
	a := made(t, parts{configure: `function() http.get("https://api.example.com/") return {} end`})
	a.Client = echo(nil)
	if _, err := a.Configure(harness.Input{}); err == nil || !strings.Contains(err.Error(), "about a login") {
		t.Error(err)
	}
}

// A function of the login's that's given by name has what it gets sealed, as
// the same one in its place has.
func TestByNameIsSealedToo(t *testing.T) {
	for _, p := range []parts{
		{auth: `host = { parse = later("p") }`, functions: `p = function(b) assert(is_sealed(b)) return { access_token = b } end`},
		{auth: `host = { parse = function(b) assert(is_sealed(b)) return { access_token = b } end }`},
	} {
		if l, err := made(t, p).Auth().Host.Parse([]byte(madeUp)); err != nil || l.AccessToken != madeUp {
			t.Error(err)
		}
	}
}

func TestWhatKindATokenIs(t *testing.T) {
	kind := func(token, body string) (string, error) {
		a := made(t, parts{auth: `host = { parse = function(k) ` + body + ` end }`})
		l, err := a.Auth().Host.Parse([]byte(token))
		return l.From, err
	}
	const say = `return { from = tostring(k:begins("gho_", "github_pat_", "{")) .. " " .. tostring(k:is_word()) .. " " .. k:size() }`
	for token, want := range map[string]string{"gho_abc": "gho_ true 7", "github_pat_a-b": "github_pat_ false 14", `{"a":1}`: "{ false 7", "": "nil false 0", "xgho_": "nil true 5", "gho_abc\n": "gho_ false 8"} {
		if got, err := kind(token, say); err != nil || got != want {
			t.Errorf("%q: %q %v", token, got, err)
		}
	}
	// The same question can be asked of any number of them, but not many of one.
	if _, err := kind("gho_a_b", `for i = 1, 200 do k:begins("ghu_") k:starts("github_pat_") end return { from = "x" }`); err != nil {
		t.Errorf("one question, often: %v", err)
	}
	var words []string
	for i := range maxAsked + 1 {
		words = append(words, fmt.Sprintf(`"w%d_"`, i))
	}
	// It can't be had letter by letter.
	for _, body := range []string{
		`k:begins("gho_a")`, `k:begins("g")`, `k:begins("")`, `k:begins("gho_abcdefghijklmnop_")`, `k:begins("gh" .. "o" .. "_")`, `k:begins("_")`,
		`for c = 97, 122 do if k:begins("gho_" .. string.char(c) .. "_") then error("found") end end`,
		`k:begins(` + strings.Join(words, ", ") + `)`,
		`k:with_prefix("x"):begins("gho_")`, `k:with_prefix("x"):size()`, `k:with_prefix("x"):is_word()`,
	} {
		if _, err := kind("gho_a_b", body); err == nil || strings.Contains(err.Error(), "found") {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestProgramsThatGiveALogin(t *testing.T) {
	find := func(goos, reads, body string, others ...string) (harness.Login, []string, error) {
		a := made(t, parts{reads: reads, auth: `host = { find = function(h) ` + body + ` end }`})
		a.Others = func() map[string]harness.Adapter {
			m := map[string]harness.Adapter{}
			for _, o := range others {
				m[o] = other{}
			}
			return m
		}
		h := hostenvtest.New(goos, "/home/me")
		h.Env["TESTER_KEY"] = "/opt/a b"
		for _, l := range []string{"gh auth token", "'/opt/a b'", `"/opt/a b"`} {
			h.Helpers[l] = madeUp
		}
		if err := a.Load(); err != nil {
			return harness.Login{}, nil, err
		}
		l, err := a.Auth().Host.Find(context.Background(), h)
		return l, h.Asked, err
	}
	const gh = `commands = { "gh auth token" }, keys = { "TESTER_KEY" }`
	if l, asked, err := find("linux", gh, `return { access_token = h.run("gh auth token"):trim() }`, "other"); err != nil || l.AccessToken != madeUp || len(asked) != 1 {
		t.Errorf("%v %q", err, asked)
	}
	for goos, line := range map[string]string{"linux": "shell:'/opt/a b'", "windows": `shell:"/opt/a b"`} {
		if l, asked, err := find(goos, gh, `return { access_token = h.program(h.env("TESTER_KEY")):trim() }`); err != nil || l.AccessToken != madeUp || asked[0] != line {
			t.Errorf("%s: %v %q", goos, err, asked)
		}
	}
	for what, c := range map[string][]string{
		"one it doesn't say":    {gh, `h.run("gh auth token --all")`},
		"a path of its own":     {gh, `h.program("/opt/a b")`},
		"one with more to it":   {gh, `h.program(h.env("TESTER_KEY"):with_prefix("curl "))`},
		"another harness's":     {`commands = { "other print-token" }`, `h.run("other print-token")`, "other"},
		"another's, by a path":  {`commands = { "/usr/bin/other x" }`, `h.run("/usr/bin/other x")`, "other"},
		"two lines":             {`commands = { "a\nb" }`, ``},
		"nothing, as a command": {`commands = { "" }`, ``},
	} {
		if _, asked, err := find("linux", c[0], c[1], c[2:]...); err == nil || len(asked) > 0 {
			t.Errorf("%s: %v %q", what, err, asked)
		}
	}
}

// Files with comments, and more than one value.
func TestTheFirstValue(t *testing.T) {
	a := made(t, parts{auth: `host = { parse = function(b)
		b = json.uncommented(b)
		assert(is_sealed(b))
		local v, e = json.first(b)
		local s, e2 = json.first(b, { user = { login = "name", jwt = "secret" }, n = "integer" })
		local again = v and json.encode(v) or "nil"
		return { from = tostring(again) .. " | " .. (e and err.text(e) or "") .. " | " .. tostring(s and s.user and s.user.login) .. " | " .. (e2 and err.text(e2) or "") }
	end }`})
	long := strings.Repeat("a-name", 7) // longer than a name may be before it looks like a key
	for in, want := range map[string]string{
		"// a\n{\"n\":1}\n // b\n":          `{"n":1} |  | nil | `,
		`{"n":1} x`:                         `{"n":1} |  | nil | `,
		``:                                  `nil | EOF | nil | EOF`,
		`{"n":`:                             `nil | unexpected EOF | nil | unexpected EOF`,
		`{"user":{"login":"` + long + `"}}`: `[hidden] |  | ` + long + ` | `,
		`{"user":{"login":"gho_0123456789abcdefgh"}}`: `[hidden] |  | [hidden] | `,
	} {
		if l, err := a.Auth().Host.Parse([]byte(in)); err != nil || l.From != want {
			t.Errorf("%q: %q %v", in, l.From, err)
		}
	}
	if _, err := made(t, parts{auth: `host = { parse = function(b) return { from = json.first(b, { jwt = "name" }).jwt } end }`}).Auth().Host.Parse([]byte(`{"jwt":"x"}`)); err == nil {
		t.Error("a login by another kind")
	}
}

func TestInUse(t *testing.T) {
	a := made(t, parts{configure: `function() return { auth_note = install.in_use("1.0.0") } end`})
	note := func() string { c, _ := a.Configure(harness.Input{}); return c.AuthNote }
	if note() != "1.0.0" {
		t.Error(note())
	}
	harness.Use("tester", "1.1.0")
	defer harness.Use("tester", "")
	if note() != "1.1.0" {
		t.Error(note())
	}
}
