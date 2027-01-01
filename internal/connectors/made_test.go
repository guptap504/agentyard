package connectors

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mail is a plugin with a key, whose tools say which key they came with.
func mailPlugin(at string) string {
	return fmt.Sprintf(`connector { name = "mail", title = "Mail", about = "Mail", hosts = { %q }, sign_in = key {} }
tool { name = "who", access = "read", about = "Whose", run = function() return http.get(%[2]q) end }
tool { name = "send", access = "write", about = "Send", run = function() return http.post(%[2]q) end }`, strings.TrimPrefix(at, "http://"), at)
}

// One plugin is a connector for each account, and nothing of one is another's.
func TestSeveralOfOne(t *testing.T) {
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, map[string]string{"Bearer key-of-work": "work", "Bearer key-of-home": "home"}[r.Header.Get("Authorization")])
	})
	s := Open(t.TempDir())
	_, work, err := s.Add(mailPlugin(at), "  Work   mail ")
	if err != nil {
		t.Fatal(err)
	}
	home, err := s.Make("mail", "Home")
	if err != nil || home == work {
		t.Fatalf("%s %s %v", work, home, err)
	}
	for _, bad := range []string{"", " ", "home", "WORK MAIL", "a\u202eb", "a\x00", strings.Repeat("x", 61)} {
		if _, err := s.Make("mail", bad); err == nil {
			t.Errorf("made one named %q", bad)
		}
		if bad != "home" && s.Rename(home, bad) == nil {
			t.Errorf("renamed one to %q", bad)
		}
	}
	if _, err := s.Make("nope", "x"); err == nil {
		t.Error("made one of a plugin that isn't here")
	}
	if _, _, err := s.Add(mailPlugin(at), "Home"); err == nil {
		t.Error("added one with a name that's taken")
	}
	_ = s.SetKey(work, "key-of-work", "")
	if info(t, s, "mail"); s.held(home, &Connector{}).in() {
		t.Error("the other is signed in too")
	}
	_ = s.SetKey(home, "key-of-home", "")
	_ = s.SetAccess(work, "web", Ask)
	_ = s.SetAccess(home, "web", Read)
	_ = s.SetAccess(home, "api", Read)
	for name, want := range map[string]string{"Work mail": "work", "work MAIL": "work", "Home": "home"} {
		if got, err := use(s, name, "who", `{}`); err != nil || got != want {
			t.Errorf("%s is %s, %v", name, got, err)
		}
	}
	// What each may do is its own, and the plugin's name is nobody's.
	if _, err := use(s, "Home", "send", `{}`); err == nil || !strings.Contains(err.Error(), "only read with Home (Mail)") {
		t.Errorf("%v", err)
	}
	for _, x := range [][2]string{{"web", "mail"}, {"web", home}, {"api", "Work mail"}, {"api", "mail"}} {
		_, err := s.May(x[0], Call{Connector: x[1], Tool: "who"})
		if x[1] == home { // an agent that knows an ID of its own has that one anyway
			continue
		}
		if err == nil {
			t.Errorf("%s has %s", x[0], x[1])
		}
	}
	u, err := s.For("web")
	if b, _ := json.Marshal(u); err != nil || len(u) != 2 || u[0].Connector != "Home" || u[0].Service != "Mail" || u[1].Connector != "Work mail" || strings.Contains(string(b), work) || strings.Contains(string(b), home) {
		t.Errorf("%s %v", b, err)
	}

	// What the user said yes to is that one's, by any name; and no other's
	// that has its name by now.
	call, err := s.May("web", Call{Connector: "work mail", Tool: "send"})
	if err != nil || !call.Asks || call.Title != "Work mail" {
		t.Fatalf("%+v %v", call, err)
	}
	raw, _ := json.Marshal(call)
	if err := s.Rename(work, "Office"); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename(home, "Work mail"); err != nil {
		t.Fatal(err)
	}
	again := func() (string, error) {
		var c Call
		_ = json.Unmarshal(raw, &c)
		c, err := s.May("web", c)
		if err != nil {
			return "", err
		}
		return s.Run(t.Context(), c)
	}
	if got, err := again(); err != nil || got != "work" {
		t.Errorf("it was sent from %s, %v", got, err)
	}
	if i := info(t, s, "mail"); !i.Signed || i.Access["web"] == None {
		t.Errorf("a new name lost something: %+v", i)
	}
	if err := s.Remove(work); err != nil {
		t.Fatal(err)
	}
	if got, err := again(); err == nil {
		t.Errorf("sent from %s after it was removed", got)
	}
	if _, err := os.Stat(s.secretFile(work)); !errors.Is(err, os.ErrNotExist) {
		t.Error("its key stays")
	}
	if got, err := use(s, "Work mail", "who", `{}`); err != nil || got != "home" {
		t.Errorf("the other went too: %s %v", got, err)
	}

	// A plugin's newer script is every connector's; removing it is all of them.
	if _, _, err := s.Add(mailPlugin(at)+"\n-- newer", ""); err != nil {
		t.Fatal(err)
	}
	if p := installed(t, s, "mail"); !slices.Equal(p.Used, []string{"Work mail"}) {
		t.Errorf("%+v", p)
	}
	_ = s.Remove(home)
	if p := installed(t, s, "mail"); len(p.Used) != 0 {
		t.Errorf("%+v", p)
	}
	if u, _ := s.For("web"); len(u) != 0 {
		t.Errorf("%+v", u)
	}
	third, _ := s.Make("mail", "Third")
	_ = s.SetKey(third, "key-of-work", "")
	if err := s.RemovePlugin("mail"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	if left, _ := filepath.Glob(filepath.Join(s.home, "secrets", "*")); len(left) != 0 {
		t.Errorf("%q stay", left)
	}
}

// Up to 0.12.0 a script was one connector: its sign-in, its agents and what
// they call it stay, whatever is added after.
func TestFromBefore(t *testing.T) {
	at := service(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Header.Get("Authorization")) })
	s := Open(t.TempDir())
	src := mailPlugin(at)
	c, err := s.parse(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{s.write("mail", src), s.write("bad", "connector {"),
		os.MkdirAll(filepath.Join(s.home, "secrets"), 0o700),
		os.WriteFile(filepath.Join(s.home, "secrets", "connector-mail.json"), fmt.Appendf(nil, `{"for":%q,"key":"key-of-before"}`, signedFor(c)), 0o600),
		os.WriteFile(s.accessFile(), []byte(`{"mail":{"web":"write"}}`), 0o600)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	is := func() {
		t.Helper()
		if i := info(t, s, "mail"); i.ID != "mail" || i.Called != "Mail" || !i.Signed || i.Access["web"] != Write {
			t.Errorf("%+v", i)
		}
		for _, name := range []string{"mail", "Mail"} { // "mail" is what a session that goes on calls it
			if got, err := use(s, name, "who", `{}`); err != nil || got != "Bearer [hidden]" {
				t.Errorf("%s: %s, %v", name, got, err)
			}
		}
	}
	is()
	if _, err := os.Stat(s.madeFile()); err == nil {
		t.Error("looking wrote a file")
	}
	if _, _, err := s.Add(strings.ReplaceAll(src, `"mail"`, `"other"`), "Other"); err != nil {
		t.Fatal(err)
	}
	if err := s.New("mine"); err != nil {
		t.Fatal(err)
	}
	is()
	l, _ := s.List()
	var names []string
	for _, i := range l {
		names = append(names, i.Called)
	}
	if want := []string{"bad", "Mail", "mine", "Other"}; !slices.Equal(names, want) {
		t.Errorf("%q, not %q", names, want)
	}
	// Its own name works after it has another, until one has that name.
	if err := s.Rename("mail", "Post"); err != nil {
		t.Fatal(err)
	}
	if _, err := use(s, "mail", "who", `{}`); err != nil {
		t.Error(err)
	}
	// A list that can't be read is said, and not written over.
	if err := os.WriteFile(s.madeFile(), []byte(`[{"id":"../x","plugin":"mail","name":"x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(); err == nil {
		t.Error("it's read")
	}
	if _, err := s.Make("mail", "New"); err == nil {
		t.Error("it's written over")
	}
}

// The user tries a text with the sign-in they choose, of that plugin alone.
func TestTryAs(t *testing.T) {
	at := service(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Header.Get("Authorization") == "Bearer key-of-work")
	})
	s := Open(t.TempDir())
	src := mailPlugin(at)
	_, work, _ := s.Add(src, "Work")
	home, _ := s.Make("mail", "Home")
	_ = s.SetKey(work, "key-of-work", "")
	other := strings.ReplaceAll(src, `"mail"`, `"other"`)
	if _, _, err := s.Add(other, ""); err != nil {
		t.Fatal(err)
	}
	if r := s.Try(t.Context(), "mail", work, src, "who", nil); r.Problem != nil || r.Text != "true" {
		t.Errorf("%+v", r)
	}
	for _, x := range [][3]string{{"mail", home, src}, {"mail", "", src}, {"other", work, other}, {"other", "", other}, {"mail", "nope", src}} {
		if r := s.Try(t.Context(), x[0], x[1], x[2], "who", nil); r.Problem == nil {
			t.Errorf("%s as %q ran: %+v", x[0], x[1], r)
		}
	}
	if _, signed, p := s.Check("mail", work, src); !signed || p != nil {
		t.Error(signed, p)
	}
	if _, signed, _ := s.Check("mail", home, src); signed {
		t.Error("signed in with the other's")
	}
}
