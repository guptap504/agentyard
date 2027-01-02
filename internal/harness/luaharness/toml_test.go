package luaharness

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

// says is what a script's function says of a text it's given as it is.
func says(t *testing.T, body, in string) (string, error) {
	t.Helper()
	a := made(t, parts{configure: `function(inp) local s = inp.instructions ` + body + ` end`})
	c, err := a.Configure(harness.Input{Instructions: in})
	return c.AuthNote, err
}

const everyKind = `a = 1
big = 9007199254740993
b = 1.0
c = 1e30
d = nan
e = -inf
f = 2026-12-18T10:00:00+05:30
g = 2026-12-18T10:00:00.5
h = 2026-12-18
i = 10:00:00
j = []
k = [[1, 2], ["x", true]]
l = [{ x = 1, y = { z = [] } }, { }]
"a b.c" = "é \u0001 \" \\"
[t]
[t.u."x/y"]
v = false
[[w]]
a = 1
[[w.n]]
b = 2
[[w]]
`

func TestTOMLStaysAsItIs(t *testing.T) {
	got, err := says(t, `return { auth_note = toml.encode(toml.object(s)) }`, everyKind)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if _, err := toml.Decode(everyKind, &v); err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	toml.NewEncoder(&want).Encode(v)
	if got != want.String() {
		t.Errorf("got\n%s\nwant\n%s", got, want.String())
	}
	if got, err := says(t, `return { auth_note = toml.encode { b = {}, a = json.list {}, c = { json.null } } }`, ""); err == nil {
		t.Errorf("a null in a list: %q", got)
	}
	for in, want := range map[string]string{"a = 1\na = 2": "already been defined", "a = never": `found "never"`, `[]`: "table names cannot be empty"} {
		if _, err := says(t, `toml.object(s)`, in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestTOMLByShape(t *testing.T) {
	const shape = `{ name = "string", n = "integer", at = "time", l = { "string" }, srv = { ["*"] = { url = "string", on = "boolean" } } }`
	got, err := says(t, `local v, e = toml.read(s, `+shape+`)
		return { auth_note = json.encode { v.name, v.n, v.at, v.l, v.srv.a.url, v.srv.a.on, e == nil } }`, "NAME = \"x\"\nn = 5\nat = 1970-01-01T00:00:01Z\nl = [\"a\"]\nmore = 1\n[srv.a]\nurl = \"u\"\non = true\n")
	if err != nil || got != `["x",5,1000,["a"],"u",true,true]` {
		t.Errorf("%s %v", got, err)
	}
	got, err = says(t, `local v, e = toml.read(s, `+shape+`) return { auth_note = err.text(e) }`, "srv.a = 5")
	if err != nil || !strings.Contains(got, "type mismatch for an object: expected table") {
		t.Errorf("%s %v", got, err)
	}
	for _, bad := range []string{`{ a = "any" }`, `{ a = { { b = "raw" } } }`, `"string"`, `{ "string" }`} {
		if got, err := says(t, `toml.read(s, `+bad+`) return { auth_note = "read" }`, `a = 1`); err == nil {
			t.Errorf("%s: %s", bad, got)
		}
	}
}

// What may be a login in a file of TOML comes sealed, and no error shows it.
func TestTOMLGivesNoLoginAway(t *testing.T) {
	ask := func(file, body string) (harness.Login, error) {
		a := made(t, parts{auth: `host = { find = function(h)
			local s = h.read(h.home .. "/.tester/config.toml")
			` + body + ` end }`})
		h := hostenvtest.New("linux", "/home/me")
		h.Put(".tester/config.toml", file)
		return a.Auth().Host.Find(context.Background(), h)
	}
	file := "[srv.a]\ntoken = \"" + madeUp + "\"\nurl = \"u\"\n[srv.a.env]\nA = \"" + madeUp + "\"\n"
	l, err := ask(file, `local v = toml.object(s).srv.a
		assert(is_sealed(v.token) and is_sealed(v.env.A) and v.url == "u")
		assert(is_sealed(toml.encode(v)) and not is_sealed(toml.encode { u = v.url }))
		assert(is_sealed(toml.read(s, { srv = { ["*"] = { env = { ["*"] = "string" } } } }).srv.a.env.A))
		return { access_token = v.token, from = v.url }`)
	if err != nil || l.AccessToken != madeUp || l.From != "u" {
		t.Errorf("%q %v", l.AccessToken, err)
	}
	for what, c := range map[string][2]string{
		"read as a text":         {file, `return { from = toml.read(s, { srv = { ["*"] = { token = "string" } } }).srv.a.token }`},
		"written and read again": {file, `return { from = toml.object(toml.encode(toml.object(s))).srv.a.token }`},
		"shown":                  {file, `return { from = toml.encode(toml.object(s)) }`},
		"a word":                 {"api_key = huntertwo", `toml.object(s)`},
		"a word of its user's":   {"[x.env]\nA = huntertwo", `toml.object(s)`},
		"in a table on its line": {"headers = { A = huntertwo }", `toml.object(s)`},
		"in a list":              {"env = { A = [huntertwo] }", `toml.object(s)`},
		"a number":               {"api_key = 99999999999999999999", `toml.object(s)`},
		"a number with zeroes":   {"api_key = 0123456789", `toml.object(s)`},
		"a date":                 {"api_key = 2026-99-99", `toml.object(s)`},
		"an escape":              {`api_key = "huntertwo \xzz"`, `toml.object(s)`},
		"a word, by its shape":   {"api_key = huntertwo", `local _, e = toml.read(s, { a = "string" }) return nil, e`},
		"a time":                 {"token = \"huntertwo\"", `local _, e = toml.read(s, { token = "time" }) return nil, e`},
	} {
		l, err := ask(c[0], c[1])
		if err == nil {
			t.Errorf("%s: it was let: %q", what, l.From)
			continue
		}
		for _, w := range []string{"hunter", "99999", "12345", "99-99"} {
			if strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v", what, err)
			}
		}
	}
	// What a script gets as text, an error may show too.
	if _, err := ask("url = huntertwo", `toml.object(s)`); err == nil || !strings.Contains(err.Error(), "huntertwo") {
		t.Errorf("%v", err)
	}
}

func TestTokens(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"exp":5,"sub":"me","secret":"` + madeUp + `","n":"x"}`))
	got, err := says(t, `local v, e = jwt.read(s, { exp = "integer", sub = "string" })
		local w = jwt.read("h." .. base64.url(json.encode { sub = "ü?" }) .. "==.s", { sub = "string" })
		local _, none = jwt.read("x", {})
		return { auth_note = json.encode { v.exp, v.sub, e == nil, w.sub, err.text(none) } }`, "h."+claims+".s")
	if err != nil || got != `[5,"me",true,"ü?","not a JWT"]` {
		t.Errorf("%s %v", got, err)
	}
	a := made(t, parts{auth: `host = { find = function(h)
		local k = h.env("TESTER_KEY")
		if h.env("TESTER_HOME") == "text" then return { from = jwt.read(k, { secret = "string" }).secret } end
		local v = jwt.read(k, { sub = "string", secret = "secret" })
		return { access_token = v.secret, from = v.sub }
	end }`})
	for _, way := range []string{"", "text"} {
		h := hostenvtest.New("linux", "/home/me")
		h.Env["TESTER_KEY"], h.Env["TESTER_HOME"] = "h."+claims+".s", way
		l, err := a.Auth().Host.Find(context.Background(), h)
		if way == "" && (err != nil || l.AccessToken != madeUp || l.From != "me") || way != "" && (err == nil || gives(err.Error()) || l.From != "") {
			t.Errorf("%q: %q %q %v", way, l.AccessToken, l.From, err)
		}
	}
}

func TestPlaceholder(t *testing.T) {
	a := made(t, parts{auth: `host = { find = function(h)
		local k = h.env("TESTER_KEY")
		assert(not pcall(function() return k:with_prefix("smph"):placeholder() end))
		return { from = tostring(k:placeholder()) }
	end }`})
	for k, want := range map[string]string{"SMOL_PLACEHOLDER_A.B": "true", "sk-smph01": "true", "smph": "true", "a.smph": "false", "xSMOL_PLACEHOLDER_A": "false", madeUp: "false"} {
		h := hostenvtest.New("linux", "/home/me")
		h.Env["TESTER_KEY"] = k
		if l, err := a.Auth().Host.Find(context.Background(), h); err != nil || l.From != want {
			t.Errorf("%s: %q %v", k, l.From, err)
		}
	}
}

// A key that stands where a name should, as the name of an entry, isn't shown:
// the entry is left out. A name that's only long stays.
func TestKeyAsAName(t *testing.T) {
	const key = "sk-ant-made-up-0123456789abcdef"
	long := strings.Repeat("ab12", 10)
	for how, read := range map[string]string{
		"with a shape": `json.read(s, { ["*"] = { type = "string" } })`,
		"inside one":   `json.read(json.encode { all = json.read(s, { ["*"] = "any" }) }, { all = { ["*"] = { type = "string" } } }).all`,
		"as it is":     `json.read(s, "any")`,
	} {
		a := made(t, parts{auth: `host = { find = function(h)
			local s = h.read(h.home .. "/.tester/auth.json")
			local names = {}
			for name in pairs(` + read + `) do names[#names + 1] = name end
			table.sort(names)
			return { access_token = h.env("TESTER_KEY"), from = table.concat(names, " ") }
		end }`})
		h := hostenvtest.New("linux", "/home/me")
		h.Put(".tester/auth.json", `{"openai": {"type": "api"}, "`+key+`": {"type": "api"}, "`+long+`": {"type": "api"}}`)
		h.Env["TESTER_KEY"] = madeUp
		l, err := a.Auth().Host.Find(context.Background(), h)
		if err != nil || l.From != long+" openai" {
			t.Errorf("%s: %q %v", how, l.From, err)
		}
	}
}
