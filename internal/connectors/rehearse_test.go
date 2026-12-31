package connectors

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const notes = `connector { name = "notes", title = "Notes", about = "Notes", hosts = { "api.notes.example", "*.files.example" }, sign_in = key { header = "X-Key" }, setup = "Make a key." }
tool { name = "list", access = "read", about = "List", input = { { name = "of", optional = true } }, run = function(a)
  local all, page = {}, nil
  repeat
    local x = http.get("https://api.notes.example/notes/" .. url.escape(a.of or "me"), { query = { page = page } })
    for _, n in ipairs(x.notes) do all[#all + 1] = n.text end
    page = x.next
  until not page
  print("found", #all)
  return json.list(all)
end }
tool { name = "file", access = "read", about = "File", run = function() return http.get("https://api.notes.example/file") end }
tool { name = "add", access = "write", about = "Add", input = { { name = "text" } }, run = function(a)
  local n = http.post("https://api.notes.example/notes", { json = { text = a.text }, headers = { ["If-Match"] = "1" } })
  return "added " .. n.id
end }`

func TestRehearse(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "notes/notes.lua", notes)
	at := filepath.Join(dir, "notes")
	run := func(tool, input string, answers ...Answer) *Rehearsal {
		t.Helper()
		r, err := Rehearse(t.Context(), at, tool, json.RawMessage(input), answers)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// With no answers, it shows what it would ask.
	r := run("list", `{"of":"a/b"}`)
	if r.Problem == nil || !strings.Contains(r.Problem.Text, "answers has none that fits GET https://api.notes.example/notes/a%2Fb") || len(r.Sent) != 1 || r.Sent[0].Status != 0 || !r.Sent[0].SignIn || r.Changes {
		t.Errorf("%+v %+v", r, r.Problem)
	}
	// In order; what's in an address has to fit, and the last goes on.
	r = run("list", `{}`,
		Answer{Address: "https://api.notes.example/notes/me?page=2", Body: `{"notes":[{"text":"c"}]}`},
		Answer{Address: "https://api.notes.example/notes/me", Body: `{"notes":[{"text":"a"},{"text":"b"}],"next":2}`},
		Answer{Address: "https://api.notes.example/notes/a/b"}, Answer{Method: "DELETE"})
	if r.Problem != nil || r.Output != `["a","b","c"]` || len(r.Sent) != 2 || r.Sent[1].Address != "https://api.notes.example/notes/me?page=2" || !reflect.DeepEqual(r.Printed, []string{"found  3"}) ||
		!reflect.DeepEqual(r.Unused, []string{"any https://api.notes.example/notes/a/b", "DELETE address"}) {
		t.Errorf("%+v %+v", r, r.Problem)
	}
	if r = run("list", `{"of":"a/b"}`, Answer{Address: "https://api.notes.example/notes/a/b", Body: `{"notes":[]}`}); r.Problem == nil {
		t.Error("a / in a name passes for one between two")
	}
	if r = run("list", `{"of":"a b"}`, Answer{Address: "https://api.notes.example/notes/a%20b", Body: `{"notes":[]}`}); r.Problem != nil || r.Output != "[]" {
		t.Errorf("%+v", r.Problem)
	}
	// What a change sends.
	r = run("add", `{"text":"hi"}`, Answer{Method: "post", Status: 201, Body: `{"id":7}`})
	if r.Output != "added 7" || !r.Changes || r.Sent[0].Body != `{"text":"hi"}` || r.Sent[0].Status != 201 || !reflect.DeepEqual(r.Sent[0].Headers, map[string]string{"Content-Type": "application/json", "If-Match": "1"}) {
		t.Errorf("%+v", r)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), standIn) {
		t.Errorf("%s", b)
	}
	// The service's own errors, and the limits agentyard has, are the same.
	r = run("add", `{"text":"hi"}`, Answer{Status: 422, Body: `{"message":"too short"}`})
	if r.Problem == nil || r.Problem.Text != "api.notes.example answered 422 Unprocessable Entity: too short" || r.Problem.Line == 0 {
		t.Errorf("%+v", r.Problem)
	}
	if r = run("add", `{}`); r.Problem == nil || !strings.Contains(r.Problem.Text, "text is missing") || len(r.Sent) != 0 {
		t.Errorf("%+v", r.Problem)
	}
	if r = run("file", ``, Answer{Status: 302, Headers: map[string]string{"Location": "https://a.files.example/x"}}, Answer{Address: "https://a.files.example/x", Body: "text"}); r.Output != "text" || len(r.Sent) != 2 {
		t.Errorf("%+v %+v", r, r.Problem)
	}
	if r = run("file", ``, Answer{Status: 302, Headers: map[string]string{"Location": "https://evil.example/x"}}, Answer{Body: "text"}); r.Problem == nil || !strings.Contains(r.Problem.Text, "isn't one of the hosts") || len(r.Sent) != 1 {
		t.Errorf("%+v %+v", r, r.Problem)
	}
	for _, bad := range []Answer{{Address: "/notes"}, {Status: 100}, {Status: 7}} {
		if bad.Check() == nil {
			t.Errorf("%+v passes", bad)
		}
	}
	if _, err := Rehearse(t.Context(), at, "nope", nil, nil); err == nil || !strings.Contains(err.Error(), "it has list, file, add") {
		t.Error(err)
	}
	if _, err := Rehearse(t.Context(), dir, "list", nil, nil); err == nil || !strings.Contains(err.Error(), "isn't a plugin") {
		t.Error(err)
	}
}

func TestCheckAt(t *testing.T) {
	dir := t.TempDir()
	check := func(path string) []Checked {
		t.Helper()
		l, err := CheckAt(t.Context(), filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	for _, path := range []string{"", "nothing", "README.md"} {
		put(t, dir, "README.md", "x")
		if l, err := CheckAt(t.Context(), filepath.Join(dir, path)); err == nil {
			t.Errorf("%q: %+v", path, l)
		}
	}
	put(t, dir, "notes/notes.lua", notes)
	put(t, dir, "draft.lua", strings.Replace(notes, `"notes"`, `"draft"`, 1))
	put(t, dir, "bad/bad.lua", strings.Replace(notes, "run = function(a)", "run = = function(a)", 1))
	put(t, dir, "docs/x.md", "x")
	put(t, dir, ".github/x.yml", "x")
	l := check("")
	if len(l) != 3 || l[0].OK || l[0].Plugin != "bad" || l[0].Problem.Line != 2 || l[1].OK || l[1].Plugin != "docs" || !l[2].OK || l[2].Count != 3 || l[2].Connector != nil {
		t.Errorf("%+v", l)
	}
	for path, name := range map[string]string{"notes": "notes", "notes/notes.lua": "notes", "draft.lua": "draft"} {
		if l := check(path); len(l) != 1 || !l[0].OK || l[0].Plugin != name || len(l[0].Tools) != 3 {
			t.Errorf("%s: %+v", path, l)
		}
	}
	// By the same rules as the repository's.
	put(t, dir, "mute/mute.lua", strings.NewReplacer(`"notes"`, `"mute"`, `setup = "Make a key."`, "").Replace(notes))
	put(t, dir, "other/other.lua", notes)
	for path, want := range map[string]string{"mute": "how to sign in", "other": "calls itself notes"} {
		if l := check(path); l[0].OK || !strings.Contains(l[0].Problem.Text, want) {
			t.Errorf("%s: %+v", path, l[0].Problem)
		}
	}
	b, _ := json.Marshal(check("notes"))
	if !strings.Contains(string(b), `"tools":[`) || strings.Contains(string(b), "Make a key") {
		t.Errorf("%s", b)
	}
	// Those people share pass, if they're here.
	if at := os.Getenv("AGENTYARD_PLUGINS"); filepath.IsAbs(at) {
		all, err := CheckAt(t.Context(), at)
		for _, x := range all {
			if !x.OK {
				err = nil
				t.Errorf("%s: %+v", x.Plugin, x.Problem)
			}
		}
		if err != nil || len(all) == 0 {
			t.Error(len(all), err)
		}
	}
}
