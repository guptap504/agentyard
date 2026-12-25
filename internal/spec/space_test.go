package spec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
)

// spaceMesh is an account with an agentyard, and logins and settings of
// every harness, of its owner's, and our space in it: its mesh with agent a.
func spaceMesh(t *testing.T, h, auth string) (m *config.Mesh, home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = filepath.Join(home, config.SpaceName("abc123"))
	if _, err := config.JoinSpace(dir, "me0001", "mine", time.Now()); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "code", "a")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		auth = ", auth: { " + h + ": { mode: " + auth + " } }"
	}
	file := filepath.Join(dir, "mesh.yaml")
	if err := os.WriteFile(file, []byte("projects:\n  a: { path: "+proj+", isolation: none, harness: "+h+auth+" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadMesh(file, home)
	if err != nil {
		t.Fatal(err)
	}
	return m, home, dir
}

// An unisolated agent in a space has nothing of the account's: its config
// home is the agent's own, and everything rendered is in the space.
func TestSpacePlansAreApart(t *testing.T) {
	for _, a := range harness.All() {
		in := a.Info()
		if !harness.Runs(a, harness.IsolationNone) {
			continue
		}
		t.Run(in.Name, func(t *testing.T) {
			m, home, dir := spaceMesh(t, in.Name, "")
			s, err := Resolve(m, "a")
			if err != nil {
				t.Fatal(err)
			}
			asked := map[string]bool{}
			p, err := PlanSpawn(s, Env{Dir: dir, UserHome: home, TZ: "UTC", HostExe: filepath.Join(dir, "bin", "agentyard"), OwnLogin: true,
				OwnLoginOf: func(string) bool { return true }, HostLogin: func(n string) bool { asked[n] = true; return true }})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range p.Render {
				if !strings.HasPrefix(f.Path, dir+string(filepath.Separator)) {
					t.Errorf("it writes %s", f.Path)
				}
			}
			argv := p.Rex.NewSession.Argv
			line := strings.Join(argv, "\n")
			for _, v := range in.HomeVars {
				i := slices.IndexFunc(argv, func(w string) bool { return strings.HasPrefix(w, v+"=") })
				if i >= 0 && !strings.HasPrefix(argv[i], v+"="+dir) {
					t.Errorf("%s", argv[i])
				}
				if !strings.Contains(line, v) {
					t.Errorf("the account's $%s reaches it", v)
				}
			}
			if a.Auth().Host == nil {
				return
			}
			for _, v := range a.Auth().Host.EnvKeys {
				if !strings.Contains(line, v) {
					t.Errorf("the account's $%s reaches it", v)
				}
			}
			for _, c := range p.Credentials {
				if !strings.HasPrefix(c.File, dir) || strings.Contains(filepath.Base(c.File), "machine") {
					t.Errorf("credential %+v", c)
				}
			}
			if asked[in.Name+"@machine"] {
				t.Error("it looked for the machine's own login")
			}
		})
	}
}

// Whose login: the dialling computer's, forwarded, unless the agent's own
// settings name the machine's; that one is in files of its own.
func TestSpaceLogin(t *testing.T) {
	for _, a := range harness.All() {
		name := a.Info().Name
		if !harness.Runs(a, harness.IsolationNone) || a.Auth().Host == nil || a.Auth().Host.Token == "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			for auth, want := range map[string]string{"": name, "forward": name, "reuse": name + "@machine"} {
				m, home, dir := spaceMesh(t, name, auth)
				s, err := Resolve(m, "a")
				if err != nil {
					t.Fatal(err)
				}
				if s.LoginName() != want || s.Auth.Machine != (auth == "reuse") || s.Auth.Forward == s.Auth.Machine {
					t.Errorf("auth %q: login %s, %+v", auth, s.LoginName(), s.Auth)
				}
				p, err := PlanSpawn(s, Env{Dir: dir, UserHome: home, TZ: "UTC", HostExe: "/x", HostLogin: func(string) bool { return true }})
				if err != nil {
					t.Fatal(err)
				}
				if len(p.Credentials) == 0 {
					t.Errorf("auth %q: no credential: %s", auth, p.AuthNote)
				}
				for _, c := range p.Credentials {
					if strings.HasPrefix(filepath.Base(c.File), "machine-") != (auth == "reuse") {
						t.Errorf("auth %q: %s", auth, c.File)
					}
				}
				// On one's own computer nothing changes.
				own := filepath.Join(home, ".agentyard")
				if err := os.Rename(dir, own); err != nil {
					t.Fatal(err)
				}
				m, err = config.LoadMesh(filepath.Join(own, "mesh.yaml"), home)
				if err != nil {
					t.Fatal(err)
				}
				if s, err = Resolve(m, "a"); err != nil || s.LoginName() != name || s.Auth.Machine || s.Auth.Forward != (auth == "forward") {
					t.Errorf("one's own computer, auth %q: %+v %v", auth, s.Auth, err)
				}
			}
		})
	}
}
