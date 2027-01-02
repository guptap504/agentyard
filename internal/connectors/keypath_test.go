package connectors

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const botKey = "12345:AA-bb/cc dd%ee"

// bot is a service that wants the key in the address, as Telegram's does.
func bot(hosts, body string) string {
	return fmt.Sprintf(`connector { api = 3, name = "bot", about = "Bot", hosts = { %s }, sign_in = key { path = "/bot{key}" }, setup = "Make a bot." }
tool { name = "go", access = "write", about = "Does it", input = { { name = "x", optional = true } }, run = function(a) %s end }`, hosts, body)
}

func TestKeyInPath(t *testing.T) {
	key := strings.ReplaceAll(botKey, " ", "+")
	var mu sync.Mutex
	var got []string
	seen := func() []string { mu.Lock(); defer mu.Unlock(); l := got; got = nil; return l }
	note := func(r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Method+" "+r.URL.EscapedPath()+" ref="+r.Header.Get("Referer")+" auth="+r.Header.Get("Authorization"))
	}
	other := service(t, func(w http.ResponseWriter, r *http.Request) { note(r); fmt.Fprint(w, "other") })
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		note(r)
		method, ok := strings.CutPrefix(r.URL.Path, "/bot"+key)
		switch {
		case r.URL.Path == "/plain":
			fmt.Fprint(w, "plain")
		case !ok:
			w.WriteHeader(http.StatusNotFound)
		case method == "/fail":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"description":"x","message":"no %s, nor %s"}`, key, r.URL.EscapedPath())
		case method == "/here":
			http.Redirect(w, r, "/plain", http.StatusFound)
		case method == "/there":
			http.Redirect(w, r, other+"/x", http.StatusFound)
		case method == "/take":
			http.Redirect(w, r, other+"/x?k="+url.QueryEscape(key), http.StatusFound)
		case method == "/file":
			http.Redirect(w, r, "ftp://x.example"+r.URL.EscapedPath(), http.StatusFound)
		case method == "/drop":
			panic(http.ErrAbortHandler)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Was", r.URL.EscapedPath())
			_ = json.NewEncoder(w).Encode(map[string]any{"path": method, "raw": r.URL.EscapedPath(), "key": key, "lower": strings.ToLower(url.QueryEscape(key)[len(key)-6:]), "query": r.URL.RawQuery})
		}
	})
	host := func(at string) string { return fmt.Sprintf("%q", strings.TrimPrefix(at, "http://")) }
	try := func(body string) (*Tried, string) {
		t.Helper()
		s := Open(t.TempDir())
		src := bot(host(at)+", "+host(other), fmt.Sprintf("local at = %q ", at)+body)
		if _, _, err := s.Add(src, "bot"); err != nil {
			t.Fatal(err)
		}
		if err := s.SetKey(idOf(s, "bot"), key, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.SetAccess(idOf(s, "bot"), "web", Write); err != nil {
			t.Fatal(err)
		}
		out, err := use(s, "bot", "go", `{}`)
		if err != nil {
			out = "error: " + err.Error()
		}
		seen()
		x := s.Try(t.Context(), "bot", idOf(s, "bot"), src, "go", json.RawMessage(`{}`))
		b, _ := json.Marshal(x)
		for _, k := range []string{key, url.PathEscape(key), url.QueryEscape(key), "AA-bb"} {
			if strings.Contains(out, k) || strings.Contains(string(b), k) {
				t.Errorf("%s: the key is in it:\n%s\n%s", body, out, b)
			}
		}
		return x, out
	}
	path := "/bot" + url.PathEscape(key)

	// On each request, before its own path, which stays as it was written.
	x, out := try(`local r, i = http.post(at .. "/send/" .. url.escape("a/b c"), { query = { q = "1 2" } }) return r.path .. " " .. r.query .. " " .. r.key .. " " .. r.raw .. " " .. i.headers["x-was"]`)
	if want := "/send/a/b c q=1+2 [hidden] /bot[hidden]/send/a%2Fb%20c /bot[hidden]/send/a%2Fb%20c"; out != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
	if l := seen(); len(l) != 1 || l[0] != "POST "+path+"/send/a%2Fb%20c ref= auth=" {
		t.Errorf("%q", l)
	}
	if len(x.Requests) != 1 || x.Requests[0].Address != at+"/bot[hidden]/send/a%2Fb%20c?q=1+2" {
		t.Errorf("%+v", x.Requests)
	}
	// The script itself never has it, whatever the service says.
	for _, body := range []string{
		`local r = http.get(at .. "/me") return #r.key .. r.key:sub(1, 5)`,
		`local ok, e = pcall(http.get, at .. "/fail") return e:gsub("h", "")`,
		`local ok, e = pcall(http.get, at .. "/file") return e:gsub("h", "")`,
		`local ok, e = pcall(http.get, at .. "/drop") return e:gsub("h", "")`,
	} {
		if _, out := try(body); strings.Contains(out, "12345") || strings.Contains(out, "AA-") {
			t.Errorf("%s: %s", body, out)
		}
	}
	// A redirect is followed without it, and doesn't say where it's from.
	if _, out := try(`return http.get(at .. "/here")`); out != "plain" {
		t.Error(out)
	}
	if l := seen(); len(l) != 2 || l[1] != "GET /plain ref= auth=" {
		t.Errorf("%q", l)
	}
	if _, out := try(`return http.get(at .. "/there")`); out != "other" {
		t.Error(out)
	}
	if l := seen(); len(l) != 2 || l[1] != "GET /x ref= auth=" {
		t.Errorf("%q", l)
	}
	if _, out := try(`return http.get(at .. "/take")`); !strings.Contains(out, "gives the key to another host") {
		t.Error(out)
	}
	if l := seen(); len(l) != 1 {
		t.Errorf("%q", l)
	}
	// Nor does a host it doesn't declare get anything.
	if _, out := try(`return http.get("https://evil.example/x")`); !strings.Contains(out, "isn't one of the hosts") {
		t.Error(out)
	}
}

func TestKeyInPathDeclared(t *testing.T) {
	good := bot(`"api.bot.example"`, `return "x"`)
	c, err := Load(t.Context(), good)
	if err != nil || c.Sign.Path != "/bot{key}" || c.Sign.Header != "" || c.Sign.Prefix != "" {
		t.Fatalf("%+v %v", c, err)
	}
	// A script that puts the key elsewhere by now doesn't get it.
	d := *c
	if d.Sign.Path = "/other{key}"; signedFor(c) == signedFor(&d) {
		t.Error("the sign-in goes to another path")
	}
	if _, err := Load(t.Context(), strings.Replace(good, "api = 3", "api = 2", 1)); err == nil || !strings.Contains(err.Error(), "path needs api = 3") {
		t.Error(err)
	}
	for to, want := range map[string]string{
		`path = "/bot{key}", header = "X-Key"`: "leave out header",
		`path = "/bot{key}", prefix = "x"`:     "leave out header",
		`path = "bot{key}"`:                    "is no path",
		`path = "/bot"`:                        "is no path",
		`path = "/{key}/{key}"`:                "is no path",
		`path = "/bot{key}/"`:                  "is no path",
		`path = "/bot{key}?x="`:                "is no path",
		`path = "/b%2F{key}"`:                  "is no path",
	} {
		if _, err := Load(t.Context(), strings.Replace(good, `path = "/bot{key}"`, to, 1)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", to, err)
		}
	}
	if _, err := Load(t.Context(), `connector { api = 3, name = "x", mcp = "https://x.example/mcp", sign_in = key { path = "/{key}" } }`); err == nil || !strings.Contains(err.Error(), "in a header") {
		t.Error(err)
	}
	for _, path := range []string{"/{key}", "/a/b-{key}/v1", "/{key}x"} {
		if _, err := Load(t.Context(), strings.Replace(good, "/bot{key}", path, 1)); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestRehearseKeyInPath(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "bot/bot.lua", bot(`"api.bot.example"`, `return http.post("https://api.bot.example/send", { json = { x = a.x } }).id`))
	for _, at := range []string{"https://api.bot.example/send", "https://api.bot.example/bot[hidden]/send", ""} {
		r, err := Rehearse(t.Context(), filepath.Join(dir, "bot"), "go", json.RawMessage(`{"x":"hi"}`), []Answer{{Address: at, Body: `{"id":"ok"}`}})
		if err != nil {
			t.Fatal(err)
		}
		if r.Problem != nil || r.Output != "ok" || len(r.Sent) != 1 || !r.Sent[0].SignIn || r.Sent[0].Address != "https://api.bot.example/bot[hidden]/send" {
			t.Errorf("%s: %+v %+v", at, r, r.Problem)
		}
	}
	r, err := Rehearse(t.Context(), filepath.Join(dir, "bot"), "go", nil, []Answer{{Address: "https://api.bot.example/other"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r)
	if r.Problem == nil || !strings.Contains(r.Problem.Text, "fits POST https://api.bot.example/bot[hidden]/send") || strings.Contains(string(b), standIn) {
		t.Errorf("%s", b)
	}
}
