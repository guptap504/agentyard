package daemon

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
)

// loginAt is a harness whose login is found where its plugin says.
type loginAt struct {
	harness.Adapter
	name, at string
}

func (l loginAt) Info() harness.Info {
	in := l.Adapter.Info()
	in.Name = l.name
	return in
}

func (l loginAt) Auth() harness.Auth {
	a := l.Adapter.Auth()
	a.Host = nil
	if l.at != "" {
		a.Host = &harness.HostLogin{File: l.at}
	}
	return a
}

type saidSource string

func (s saidSource) Login(context.Context) (creds.Login, error) {
	return creds.Login{AccessToken: string(s)}, nil
}

// Where a login is found is the plugin's to say, so a newer one is asked from
// the moment it's in use, and a harness that wasn't there has one too.
func TestLoginsOfANewerPlugin(t *testing.T) {
	// In a process of its own: the harness it makes up stays in the list, and
	// the daemons of other tests would look for its login too.
	if os.Getenv("AGENTYARD_TEST_ALONE") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLoginsOfANewerPlugin$")
		cmd.Env = append(os.Environ(), "AGENTYARD_TEST_ALONE=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	d := &Daemon{own: map[string]creds.Source{}, srcs: map[string]creds.Source{}}
	made := 0
	d.makeLogins = func(name string, h *harness.HostLogin) (creds.Source, map[string]creds.Source) {
		made++
		own := saidSource(h.File)
		return own, map[string]creds.Source{name: own, creds.OfMachine(name): own}
	}
	const name = "moved"
	if d.source(name) != nil {
		t.Fatal("a harness that nobody knows has a login")
	}
	for _, at := range []string{".one", ".two", "", ".three"} {
		harness.Put(name, loginAt{harness.Default(), name, at})
		for range 2 {
			for _, src := range []creds.Source{d.source(name), d.ownLogin(name), d.source(creds.OfMachine(name))} {
				if at == "" {
					if src != nil {
						t.Errorf("it has no login any more, and is given %v", src)
					}
				} else if src != saidSource(at) {
					t.Errorf("its login is %v, want %s", src, at)
				}
			}
		}
	}
	if made != 3 {
		t.Errorf("they're made %d times", made)
	}
}
