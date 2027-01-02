package pluginindex

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTidy(t *testing.T) {
	user, _ := os.UserHomeDir()
	dir := t.TempDir()
	for at, want := range map[string]string{
		"acme/plugins":                                     "https://github.com/acme/plugins",
		" https://github.com/acme/plugins/ ":               "https://github.com/acme/plugins",
		"https://github.com/acme/my.plugins.git":           "https://github.com/acme/my.plugins",
		"https://github.com/acme/plugins/tree/main/google": "https://github.com/acme/plugins",
		"github.com/acme/plugins":                          "https://github.com/acme/plugins",
		"git@github.com:acme/plugins.git":                  "https://github.com/acme/plugins",
		"https://plugins.acme.example/a/index.json":        "https://plugins.acme.example/a/index.json",
		"http://localhost:8080/index.json":                 "http://localhost:8080/index.json",
		dir + "/":                                          dir,
		"~/plugins":                                        filepath.Join(user, "plugins"),
		"":                                                 "",
		"acme":                                             "",
		"./plugins":                                        "",
		"https://github.com/acme":                          "",
		"https://plugins.acme.example/a":                   "",
		"http://plugins.acme.example/index.json":           "",
		"https://me:secret@acme.example/index.json":        "",
		"file:///etc/index.json":                           "",
		"https://github.com/acme/../x":                     "",
	} {
		got, err := Tidy(at)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", at, got, err)
		}
		if again, err := Tidy(got); got != "" && (again != got || err != nil) {
			t.Errorf("%q isn't as it's kept: %q %v", got, again, err)
		}
	}
	if got := ListOf("https://github.com/acme/plugins"); got != "https://raw.githubusercontent.com/acme/plugins/published/index.json" {
		t.Error(got)
	}
	if got := ListOf(dir); got != dir {
		t.Error(got)
	}
}

func TestSources(t *testing.T) {
	const ours, a, b, c = "https://github.com/us/ours", "https://github.com/a/a", "https://github.com/b/b", "https://github.com/c/c"
	home := t.TempDir()
	is := func(kind string, want ...string) {
		t.Helper()
		if got := Sources(home, kind, ours); !slices.Equal(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	yes := func(string) error { return nil }
	is(Harness, ours)
	if err := AddRepo(home, Harness, ours, "a/a", yes); err != nil {
		t.Fatal(err)
	}
	is(Harness, a, ours)
	is(Connector, ours)
	no := errors.New("no")
	if err := AddRepo(home, Harness, ours, "b/b", func(at string) error {
		if at != b {
			t.Error(at)
		}
		return no
	}); err != no {
		t.Error(err)
	}
	is(Harness, a, ours)
	if err := DropRepo(home, Harness, ours, ours); err != nil {
		t.Fatal(err)
	}
	is(Harness, a)

	// Before v0.15 a machine was told those of the computers that dial it. They
	// go on being asked, and are its own.
	old := `{"harnesses":{"own":["` + a + `"],"not_ours":true},"told":{"mac":{"own":["` + b + `"],"not_ours":true},"pc":{"own":["` + c + `","` + a + `"]}}}`
	if err := os.WriteFile(filepath.Join(home, ReposFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	is(Harness, a, b, c)
	is(Connector, ours)
	if err := DropRepo(home, Harness, ours, b); err != nil {
		t.Fatal(err)
	}
	if err := AddRepo(home, Harness, ours, "us/ours", yes); err != nil {
		t.Fatal(err)
	}
	is(Harness, a, c, ours)
	if b, _ := os.ReadFile(filepath.Join(home, ReposFile)); strings.Contains(string(b), "told") {
		t.Errorf("%s", b)
	}
	// What can't be read isn't written over, and ours goes on.
	if err := os.WriteFile(filepath.Join(home, ReposFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	is(Harness, ours)
	if err := AddRepo(home, Harness, ours, "b/b", yes); err == nil {
		t.Error("written over")
	}
}
