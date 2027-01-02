package versions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/testkit"
)

// A coding agent that's in two repositories is the first one's, whichever has
// the higher number. Without that one it's the other's again.
func TestRepos(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t, "twice")
		t.Setenv(plugins.EnvFrom, "") // from here on it's as the user chose
		theirs, mine := s.from, t.TempDir()
		s.put("5", "1.0.0", "")
		write := func(version, more string) {
			s.from = mine
			s.put(version, "1.0.0", more)
			s.from = theirs
		}
		write("2", "")
		if err := s.m.DropRepo(plugins.Repo); err != nil { // no test asks it
			t.Fatal(err)
		}
		if err := s.m.AddRepo(t.Context(), theirs); err != nil {
			t.Fatal(err)
		}
		stop := s.run()
		defer func() { stop() }()
		soon := func() { time.Sleep(time.Minute) }
		soon()
		s.want("1.0.0+5", "")
		s.m.Started(s.name, "1.0.0")

		// Theirs is the first, so mine changes nothing until it's gone.
		if err := s.m.AddRepo(t.Context(), mine); err != nil {
			t.Fatal(err)
		}
		soon()
		s.want("1.0.0+5", "")
		if l := s.m.Library(t.Context(), true); len(l.Repos) != 3 || l.Repos[0].At != theirs || l.Repos[1].Has != 1 || !l.Repos[2].Off || l.Error != "" || len(l.List) != 1 || l.List[0].From != theirs || l.List[0].Here {
			t.Errorf("%+v", l)
		}
		if err := s.m.DropRepo(theirs); err != nil {
			t.Fatal(err)
		}
		soon()
		if got := s.used(); !strings.HasPrefix(got, "1.0.0+2") {
			t.Errorf("it's %s", got)
		}
		if got := s.tries(); !strings.HasPrefix(got, "1.0.0+2") {
			t.Errorf("tried %q", got)
		}
		// It stays over a restart, and while its repository can't be read.
		stop()
		if err := os.Rename(mine, mine+".away"); err != nil {
			t.Fatal(err)
		}
		s.m = New(s.c)
		stop = s.run()
		s.m.Started(s.name, "1.0.0")
		s.m.LookAll()
		soon()
		if st := s.status(); !strings.HasPrefix(st.Plugin.Version, "2") || !strings.Contains(st.Plugin.Note, filepath.Base(mine)) {
			t.Errorf("%+v", st.Plugin)
		}
		// One that doesn't work isn't used, though it's the first one's.
		if err := os.Rename(mine+".away", mine); err != nil {
			t.Fatal(err)
		}
		s.runs = func(_, plugin string) bool { return !strings.HasPrefix(plugin, "3") }
		write("3", "")
		s.m.LookAll()
		soon()
		if st := s.status(); !strings.HasPrefix(st.Plugin.Version, "2") || st.Plugin.State != Refused {
			t.Errorf("%+v", st.Plugin)
		}
		if got := s.tries(); !strings.HasPrefix(got, "1.0.0+3") {
			t.Errorf("tried %q", got)
		}
		if f := s.status().Plugin.Failed; f == nil || !strings.HasPrefix(f.Version, "3") {
			t.Errorf("%+v", f)
		}
	})
}

// Coding agents come from a private repository too, with the machine's own ssh
// key.
func TestRepoOverSSH(t *testing.T) {
	root := testkit.SSHGit(t)
	s := newShelf(t, "secret")
	t.Setenv(plugins.EnvFrom, "")
	const at = "ssh://git@git.acme.example:2222/acme/harnesses"
	if err := s.m.DropRepo(plugins.Repo); err != nil {
		t.Fatal(err)
	}
	site := t.TempDir()
	if _, err := plugins.Publish(s.from, site); err != nil {
		t.Fatal(err)
	}
	testkit.PublishDir(t, root, "acme/harnesses", site)
	if err := s.m.AddRepo(t.Context(), at); err != nil {
		t.Fatal(err)
	}
	l := s.m.Library(t.Context(), true)
	if l.Error != "" || len(l.List) != 1 || l.List[0].Name != s.name || l.List[0].From != at {
		t.Fatalf("%+v", l)
	}
	all, _ := plugins.From()
	if files, err := all[0].Files(t.Context(), l.List[0].Plugin); err != nil || len(files) != 1 {
		t.Errorf("%v %v", files, err)
	}
}
