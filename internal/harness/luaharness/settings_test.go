package luaharness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

func TestWhatASettingStandsFor(t *testing.T) {
	a := made(t, parts{auth: `host = { find = function(h)
		local v = json.read(h.read(h.home .. "/.tester/auth.json"), { key = "secret" })
		local s, e = try(h.value, v.key, "$!")
		if e then return nil, err.new("its command failed: " .. err.text(e)) end
		return { access_token = s, from = v.key:variable() }
	end }`})
	for key, want := range map[string]string{
		"": "", "plain": "plain", "$A": "one", "${A}": "one", "x${A}y$A-$A1.": "xoney" + "one-.", "$$A": "$A", "$!x": "!x", "$": "$", "a$": "a$", "$1": "$1", "${A": "${A",
		"$NONE": "", "${}": "", "!print it": "printed\n", "$A!": "one!", " !print it": " !print it", "é$A✓": "éone✓", "${A}${B}": "one two",
	} {
		h := hostenvtest.New("linux", "/home/me")
		h.Env["A"], h.Env["B"], h.Helpers["print it"] = "one", " two", "printed"
		b, _ := json.Marshal(map[string]string{"key": key})
		h.Put(".tester/auth.json", string(b))
		l, err := a.Auth().Host.Find(context.Background(), h)
		if err != nil || l.AccessToken != want {
			t.Errorf("%q: %q, not %q: %v", key, l.AccessToken, want, err)
		}
		if is := map[string]string{"${A}": "A"}[key]; l.From != is {
			t.Errorf("%q is the variable %q, not %q", key, l.From, is)
		}
	}
	h := hostenvtest.New("linux", "/home/me")
	h.Put(".tester/auth.json", `{"key":"!no such"}`)
	if _, err := a.Auth().Host.Find(context.Background(), h); err == nil || !strings.Contains(err.Error(), "its command failed: exit status 1") {
		t.Errorf("a command that fails: %v", err)
	}
}

func TestALoginIsRenewed(t *testing.T) {
	find := func(renew string) ([]string, harness.Login, error) {
		a := made(t, parts{auth: `host = { ` + renew + ` find = function(h) return { from = tostring(h.renew()) } end }`})
		h := hostenvtest.New("linux", "/home/me")
		h.Helpers["tester renew --min 45m"] = madeUp
		l, err := a.Auth().Host.Find(context.Background(), h)
		return h.Asked, l, err
	}
	if asked, l, err := find(`renew = { "tester", "renew", "--min", "45m" },`); err != nil || l.From != "true" || len(asked) != 1 {
		t.Errorf("%q %q %v", asked, l.From, err)
	}
	if _, l, err := find(`renew = { "tester", "other" },`); err != nil || l.From != "false" {
		t.Errorf("one that fails: %q %v", l.From, err)
	}
	for _, renew := range []string{"", `renew = {},`, `renew = { "a;b" },`, `renew = { "$(x)" },`, `renew = { "a b" },`} {
		if asked, _, err := find(renew); err == nil || len(asked) > 0 {
			t.Errorf("%s: it ran %q", renew, asked)
		}
	}
}

// aHome is a home of files in memory.
type aHome map[string]string

func (d aHome) Read(rel string) ([]byte, bool, error) { s, ok := d[rel]; return []byte(s), ok, nil }
func (d aHome) Write(rel string, b []byte) error      { d[rel] = string(b); return nil }
func (d aHome) Remove(rel string) error               { delete(d, rel); return nil }
func (d aHome) Rename(string, string) error           { return errors.New("no") }
func (d aHome) MkdirAll(string) error                 { return nil }

// An entry of a file with several logins stays as it is, and may go in a file
// that's named after it, but in no other.
func TestEntriesStayAsTheyAre(t *testing.T) {
	const entry = `{"type":"oauth","access":"` + madeUp + `","n":1.50,"a":{"z":1,"b":[]}}`
	render := func(body string) (aHome, error) {
		a := made(t, parts{render: `function(home, list, inp)
			local function entries(rel) return json.read(home.read(rel), { ["*"] = "raw" }) end
			local function raws(t) local out = {} for k, v in pairs(t) do out[k] = json.raw(v) end return out end
			local all = raws(entries("auth.json"))
			` + body + ` end`})
		d := aHome{"auth.json": `{"b":` + entry + `,"a":5}`, "auth.json.old": `{"c":` + entry + `}`, "auth.jsonx": "{}", "other.json": "{}"}
		return d, a.Render(d, nil, harness.RenderInput{})
	}
	in := "{\n    \"type\": \"oauth\",\n    \"access\": \"" + madeUp + "\",\n    \"n\": 1.50,\n    \"a\": {\n      \"z\": 1,\n      \"b\": []\n    }\n  }"
	d, err := render(`all.mine = json.raw('{"z":1,"a":2}') home.write_json("auth.json", all)
		local old = raws(entries("auth.json.old")) old.b = all.b home.write_json("auth.json.old", old)`)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"a\": 5,\n  \"b\": " + in + ",\n  \"mine\": {\n    \"z\": 1,\n    \"a\": 2\n  }\n}\n"; d["auth.json"] != want {
		t.Errorf("%s\nnot\n%s", d["auth.json"], want)
	}
	if want := "{\n  \"b\": " + in + ",\n  \"c\": " + in + "\n}\n"; d["auth.json.old"] != want {
		t.Errorf("%s\nnot\n%s", d["auth.json.old"], want)
	}
	for _, body := range []string{
		`home.write_json("other.json", all)`, `home.write_json("auth.jsonx", all)`, `home.write("auth", home.read("auth.json"))`,
		`home.write_json("auth.json", raws(entries("auth.json.old")))`, `local o = raws(entries("auth.json.old")) o.b = all.b home.write_json("auth.json", o)`,
		`error(json.encode(all))`, `json.raw("{")`, `json.raw(json.encode { x = all.b })`,
	} {
		if d, err := render(body); err == nil || gives(err.Error()) || strings.Contains(d["other.json"]+d["auth.jsonx"]+d["auth"], madeUp) {
			t.Errorf("%s: it was let: %v", body, err)
		}
	}
}
