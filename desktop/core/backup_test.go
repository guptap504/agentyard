package core

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
)

// Every choice the app keeps is either in a backup or known not to be.
func TestEveryPrefIsCarriedOrStays(t *testing.T) {
	key := regexp.MustCompile(`\bPref(?:\[[^\]]*\])?\([\w.]+, "([a-z-]+)"`)
	seen := map[string]bool{lastVersion: true}
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "third_party" {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		for _, m := range key.FindAllSubmatch(b, -1) {
			seen[string(m[1])] = true
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range seen {
		n := 0
		for _, l := range [][]string{carried, joined, stay} {
			if slices.Contains(l, k) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%q has to be in one of carried, joined and stay (backup.go)", k)
		}
	}
	for _, k := range slices.Concat(carried, joined, stay) {
		if !seen[k] {
			t.Errorf("nothing keeps %q any more", k)
		}
	}
}

func homeOf(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, ".agentyard", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The app's choices go with the settings and come back, those that say where
// the user was don't.
func TestBackupHasTheAppsChoices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.zip")
	r := start(t)
	r.daemon.Update(func(m *coretest.Mesh) { m.Dir = homeOf(t, map[string]string{"mesh.yaml": "version: 1\n"}) })
	r.SetTheme("dark")
	r.SetKeepAwake(AwakeAlways)
	r.SetAutoUpdate(false, true)
	SetPref(r.Core, "last-agent", "web")
	SetPref(r.Core, "editor-wrap", true)
	SetPref(r.Core, "own-browser", map[string]int{"web": 1, "api": 1})
	if left, err := r.SaveBackup(path); err != nil || len(left) > 0 {
		t.Fatal(left, err)
	}

	o := start(t)
	o.daemon.Update(func(m *coretest.Mesh) { m.Dir = homeOf(t, nil) })
	SetPref(o.Core, "last-agent", "api")
	SetPref(o.Core, "editor-minimap", true)
	SetPref(o.Core, "own-browser", map[string]int{"api": 2, "docs": 2})
	b, p, err := o.OpenBackup(path)
	if err != nil || !p.TakeID {
		t.Fatalf("%+v, %v", p, err)
	}
	if o.Theme() == "dark" {
		t.Error("opening it changed the theme")
	}
	if _, in, err := o.ImportBackup(b, true); !in || err != nil {
		t.Fatal(in, err)
	}
	check, download := o.sys.AutoUpdate()
	if o.Theme() != "dark" || o.KeepAwakeMode() != AwakeAlways || check || !download || !Pref(o.Core, "editor-wrap", false) || Pref(o.Core, "editor-minimap", false) || Pref(o.Core, "last-agent", "") != "api" {
		t.Errorf("the choices are %s, updates %v %v", o.prefs.values, check, download)
	}
	if got := Pref(o.Core, "own-browser", map[string]int{}); !maps.Equal(got, map[string]int{"web": 1, "api": 2, "docs": 2}) {
		t.Errorf("the browsers of their own are %v", got)
	}
	if len(events[PrefsChanged](o)) != 1 {
		t.Errorf("%d events", len(events[PrefsChanged](o)))
	}
}

// Whatever a file says the app's choices are, the app goes on with some.
func TestOddChoices(t *testing.T) {
	r := start(t)
	for _, raw := range []string{`[]`, `{}`, `{"prefs":7}`, `{"prefs":{"theme":7,"sidebar":"x","keep-awake":[1],"terminal-size":1e99,"launcher":null,"panes":{"a":["b"]},"other":1},"updates":{"check":true}}`} {
		r.takeChoices(json.RawMessage(raw))
		if r.Theme() != "system" && r.Theme() != "light" && r.Theme() != "dark" || r.KeepAwakeMode() != AwakeOff || !Pref(r.Core, "sidebar", true) {
			t.Errorf("%s: %s", raw, r.prefs.values)
		}
		if r.prefs.values["panes"] != nil || r.prefs.values["other"] != nil {
			t.Errorf("%s: it took what's no choice: %s", raw, r.prefs.values)
		}
	}
}
