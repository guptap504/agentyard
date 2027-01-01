package connectors

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDevelop(t *testing.T) {
	s := Open(t.TempDir())
	for _, bad := range []string{"", "Weather", "../x", "a b"} {
		if s.New(bad) == nil {
			t.Errorf("made one named %q", bad)
		}
	}
	if err := s.New("weather"); err != nil {
		t.Fatal(err)
	}
	if err := s.New("weather"); err == nil {
		t.Error("made twice")
	}
	x, err := s.Script("weather")
	if err != nil || x.Origin != (Origin{}) || x.Path == "" {
		t.Fatalf("%+v %v", x, err)
	}
	if c, signed, p := s.Check("weather", "", x.Source); p != nil || !signed || len(c.Tools) != 1 {
		t.Errorf("what one starts from: %+v %+v", c, p)
	}

	// A mistake is where it is, and is kept as it's saved.
	bad := strings.Replace(x.Source, "run = function(input)", "run = = function(input)", 1)
	line := strings.Count(bad[:strings.Index(bad, "= =")], "\n") + 1
	if _, _, p := s.Check("weather", "", bad); p == nil || p.Line != line || p.Col == 0 || strings.Contains(p.Text, "connector:") {
		t.Errorf("%+v, not on line %d", p, line)
	}
	if _, err := s.Save("weather", bad); err != nil {
		t.Error(err)
	}
	if info(t, s, "weather").Broken == "" || installed(t, s, "weather").Broken == "" {
		t.Error("it isn't said to be broken")
	}
	renamed := strings.Replace(x.Source, `name = "weather"`, `name = "gmail"`, 1)
	if _, _, p := s.Check("weather", "", renamed); p == nil {
		t.Error("another name passes")
	}
	if _, err := s.Save("weather", renamed); err == nil {
		t.Error("another name is saved")
	}
	if _, err := s.Save("nothing", x.Source); err == nil {
		t.Error("saved one that isn't there")
	}
}

func TestTry(t *testing.T) {
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/no" {
			w.WriteHeader(404)
		}
		if r.URL.Path == "/slow" {
			time.Sleep(20 * time.Millisecond)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"you":%q}`, r.Header.Get("Authorization"))
	})
	src := func(run string) string {
		return fmt.Sprintf(`connector { name = "fake", hosts = { %q }, sign_in = key {} }
print("not while it loads")
tool { name = "t", access = "read", about = "t", input = { { name = "n", type = "integer" } }, run = function(input)
%s
end }`, strings.TrimPrefix(at, "http://"), strings.ReplaceAll(run, "AT", at))
	}
	s := Open(t.TempDir())
	if err := s.New("fake"); err != nil {
		t.Fatal(err)
	}
	try := func(run, in string) *Tried {
		return s.Try(t.Context(), "fake", idOf(s, "fake"), src(run), "t", json.RawMessage(in))
	}
	if r := try(`return 1`, `{"n":1}`); r.Problem == nil {
		t.Error("ran without a sign-in")
	}
	if _, err := s.Save("fake", src(`return 1`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetKey(idOf(s, "fake"), "secret_key_1", ""); err != nil {
		t.Fatal(err)
	}
	r := try(`print("n is", input.n, { a = 1 }, nil, print)
local x = http.get("AT/slow", { query = { q = "secret_key_1" } })
return x`, `{"n":3}`)
	if r.Problem != nil || len(r.Requests) != 1 || len(r.Printed) != 1 {
		t.Fatalf("%+v", r)
	}
	if r.Printed[0] != `n is  3  {"a":1}  nil  function` {
		t.Errorf("printed %q", r.Printed)
	}
	if q := r.Requests[0]; q.Method != "GET" || q.Status != 200 || q.Millis < 20 || !strings.Contains(q.Answer, "[hidden]") {
		t.Errorf("%+v", q)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "secret_key_1") {
		t.Errorf("it has the key: %s", b)
	}
	// What failed, and where.
	if r := try("\nhttp.get(\"AT/no\")", `{"n":3}`); r.Problem == nil || r.Problem.Line != 5 || r.Requests[0].Status != 404 {
		t.Errorf("%+v", r)
	}
	if r := try(`http.post("AT/x")`, `{"n":3}`); r.Problem == nil || len(r.Requests) != 0 {
		t.Errorf("%+v", r)
	}
	if r := try(`return 1`, `{"n":"x"}`); r.Problem == nil || r.Problem.Line != 0 {
		t.Errorf("%+v", r.Problem)
	}
	if r := try(`for i = 1, 1000 do print(string.rep("x", 9000)) end`, `{"n":3}`); len(r.Printed) != maxPrinted || len(r.Printed[0]) > maxPrint+5 {
		t.Errorf("%d lines", len(r.Printed))
	}
}

func installed(t *testing.T, s *Set, name string) Installed {
	t.Helper()
	all, err := s.Installed()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range all {
		if i.Name == name {
			return i
		}
	}
	t.Fatalf("no plugin %s", name)
	return Installed{}
}

func info(t *testing.T, s *Set, name string) Info {
	t.Helper()
	all, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range all {
		if i.Name == name {
			return i
		}
	}
	t.Fatalf("no %s", name)
	return Info{}
}
