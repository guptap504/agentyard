//go:build !windows

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
)

// farAccount is an account on another machine: a home folder here, whose
// shell runs what comes over ssh, and whose agentyard is this package's own
// Run, once its program was copied there.
type farAccount struct {
	t    *testing.T
	home string
	cmds []string
	down bool // ssh doesn't get there
	// cut fails the nth command from now (1 is the next), after it ran.
	cut int
}

func newFarAccount(t *testing.T) *farAccount {
	t.Helper()
	linuxBuild(t)
	f := &farAccount{t: t, home: t.TempDir()}
	oldSSH, oldRex, oldRun, oldSpace := sshRun, StopOwnRex, serviceRun, spaceRun
	t.Cleanup(func() {
		sshRun, StopOwnRex, serviceRun, spaceRun = oldSSH, oldRex, oldRun, oldSpace
		openTree(f.home)
	})
	sshRun = f.ssh
	StopOwnRex = func(context.Context, string) error { return nil }
	serviceRun = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	spaceRun = serviceRun
	return f
}

func (f *farAccount) ssh(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	cmd := args[len(args)-1]
	f.cmds = append(f.cmds, cmd)
	if f.down {
		return errors.New("exit status 255: ssh: connect to host box port 22: Connection refused")
	}
	err := f.do(ctx, cmd, in, out)
	if f.cut > 0 {
		if f.cut--; f.cut == 0 {
			return errors.New("exit status 255: Connection to box closed by remote host")
		}
	}
	return err
}

func (f *farAccount) do(ctx context.Context, cmd string, in io.Reader, out io.Writer) error {
	rest, ok := strings.CutPrefix(cmd, "~/")
	bin, line, _ := strings.Cut(rest, " ")
	dir, is := strings.CutSuffix(bin, "/bin/agentyard")
	if !ok || !is {
		c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
		c.Env = []string{"HOME=" + f.home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		var stderr bytes.Buffer
		c.Stdin, c.Stdout, c.Stderr = in, out, &stderr
		if err := c.Run(); err != nil {
			return fmt.Errorf("%w: %s", err, stderr.String())
		}
		return nil
	}
	if fi, err := os.Stat(filepath.Join(f.home, bin)); err != nil || fi.Mode()&0o111 == 0 {
		return errors.New("exit status 127: no such file: " + bin)
	}
	home := filepath.Join(f.home, dir)
	switch {
	case line == "setup --json":
		return errors.Join(os.MkdirAll(filepath.Join(home, "runtime"), 0o700), os.WriteFile(filepath.Join(home, "runtime", "manifest.json"), []byte(`{"sandbox":"none"}`), 0o600))
	case strings.HasPrefix(line, "daemon "):
		return nil
	}
	var stderr bytes.Buffer
	code := Run(ctx, strings.Fields(line), Env{UserHome: f.home, Stdout: out, Stderr: &stderr, Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}})
	if code != 0 {
		return fmt.Errorf("exit status %d: %s", code, lastLine(stderr.String()))
	}
	return nil
}

func (f *farAccount) write(rel, text string) {
	f.t.Helper()
	p := filepath.Join(f.home, rel)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
		f.t.Fatal(err)
	}
}

// tree is every file below rel, with what's in it, its mode and its time.
func (f *farAccount) tree(rel string) map[string]string {
	f.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(filepath.Join(f.home, rel), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		s := fi.Mode().String() + " " + fi.ModTime().String()
		if fi.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			s += " " + string(b)
		}
		out[p] = s
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// owner gives the account an agentyard of its owner's.
func (f *farAccount) owner() {
	f.write(".agentyard/mesh.yaml", "version: 1\nprojects:\n  theirs: { path: ~/theirs }\nhosts:\n  mac: {}\n")
	f.write(".agentyard/bin/agentyard", "their build")
	f.write(".agentyard/secrets/claude-token", "fake-owners-token")
	f.write(".claude/settings.json", "{}")
}

// computer is a user's own computer, which calls itself mac.
func computer(t *testing.T) Env {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "mesh.yaml"), []byte("version: 1\nself: mac\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
}

func addBox(t *testing.T, env Env, space string) hostAddResult {
	t.Helper()
	res, err := addHost(context.Background(), env, hostAddRequest{Name: "box", Target: "me@box", Space: space}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func boxOf(t *testing.T, env Env) *config.Host {
	t.Helper()
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	return m.Host("box")
}

// hasProject puts agent name in the mesh.yaml of dir, an agentyard home of
// the account's, for the project folder path.
func (f *farAccount) hasProject(dir, name, path string) error {
	p := filepath.Join(dir, "mesh.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(b, []byte("projects:\n  "+name+": { path: "+path+" }\n")...), 0o600)
}

// Two people's computers of the same name on one account, whose owner uses
// agentyard too: each has a folder of its own, and what one does, the
// others don't notice.
func TestSpacesOnOneAccount(t *testing.T) {
	f := newFarAccount(t)
	f.owner()
	owners, dots := f.tree(".agentyard"), f.tree(".claude")
	a, b := computer(t), computer(t)
	ra := addBox(t, a, "")
	rb := addBox(t, b, "")
	if ra.Space == "" || ra.Space == rb.Space || !rb.Owner || !rb.Forward || rb.ClaudeLogin {
		t.Fatalf("%+v\n%+v", ra, rb)
	}
	if len(ra.Others) != 0 || len(rb.Others) != 1 || rb.Others[0].ID != ra.Space || len(rb.Others[0].Names) != 1 {
		t.Errorf("others: %+v, then %+v", ra.Others, rb.Others)
	}
	for i, env := range []Env{a, b} {
		r := []hostAddResult{ra, rb}[i]
		h := boxOf(t, env)
		if h.Home != "~/"+config.SpaceName(r.Space) || h.Agentyard != h.Home+"/bin/agentyard" || h.As != "" {
			t.Errorf("host %+v", h)
		}
		there := f.tree(config.SpaceName(r.Space))
		if m := there[filepath.Join(f.home, config.SpaceName(r.Space), "mesh.yaml")]; !strings.Contains(m, "mac:") {
			t.Errorf("mesh there: %q", m)
		}
		// An update stays where it is, and lists nothing twice.
		if again := addBox(t, env, ""); again.Space != r.Space || !again.Known {
			t.Errorf("an update: %+v", again)
		}
	}
	if !maps.Equal(owners, f.tree(".agentyard")) || !maps.Equal(dots, f.tree(".claude")) {
		t.Error("the owner's files changed")
	}

	// a's agents, with what's hard to delete: folders that can't be written
	// in, and links that lead out.
	at := config.SpaceName(ra.Space)
	f.write("code/web/main.go", "package main")
	f.write(at+"/state/web/go/pkg/mod/x@v1/x.go", "package x")
	if err := errors.Join(os.Symlink(filepath.Join(f.home, "code"), filepath.Join(f.home, at, "state", "web", "code")),
		os.Chmod(filepath.Join(f.home, at, "state/web/go/pkg/mod/x@v1/x.go"), 0o444),
		os.Chmod(filepath.Join(f.home, at, "state/web/go/pkg/mod/x@v1"), 0o555)); err != nil {
		t.Fatal(err)
	}
	if err := f.hasProject(filepath.Join(f.home, at), "web", filepath.Join(f.home, "code", "web")); err != nil {
		t.Fatal(err)
	}
	bs, code := f.tree(config.SpaceName(rb.Space)), f.tree("code")
	r, err := a.aboutRemoval(context.Background(), "box")
	if err != nil || len(r.About.Agents) != 1 || r.About.Agents[0].Name != "web" || r.About.Bytes == 0 || r.Shared || len(r.About.Inside) != 0 {
		t.Fatalf("about: %+v %v", r, err)
	}
	if s := strings.Join(r.text(false), "\n"); !strings.Contains(s, "web") || !strings.Contains(s, "can't be undone") || !strings.Contains(s, "Project folders stay") {
		t.Errorf("the question:\n%s", s)
	}
	if _, err := a.removeHost(context.Background(), "box", removeOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(f.home, at)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there: %v", at, err)
	}
	if boxOf(t, a) != nil {
		t.Error("box is still listed")
	}
	if !maps.Equal(bs, f.tree(config.SpaceName(rb.Space))) || !maps.Equal(owners, f.tree(".agentyard")) || !maps.Equal(code, f.tree("code")) {
		t.Error("something else changed with a's removal")
	}
}

// A removal that's cut anywhere is finished by another, and until then the
// machine stays listed.
func TestRemovalCutAnywhere(t *testing.T) {
	for n := 1; n < 50; n++ {
		f := newFarAccount(t)
		env := computer(t)
		r := addBox(t, env, "")
		f.write(config.SpaceName(r.Space)+"/state/web/x", "x")
		f.cmds, f.cut = nil, n
		_, err := env.removeHost(context.Background(), "box", removeOptions{}, nil)
		if f.cut > 0 { // it has fewer commands
			if err != nil {
				t.Fatal(err)
			}
			if n < 4 {
				t.Fatalf("only %d commands: %q", n, f.cmds)
			}
			return
		}
		if (boxOf(t, env) == nil) != (err == nil) { // a cut after its answer may do no harm
			t.Fatalf("cut at %d: %v, and listed: %v", n, err, boxOf(t, env) != nil)
		}
		if err == nil {
			// It's all done, as looked at below.
		} else if _, err := env.removeHost(context.Background(), "box", removeOptions{}, nil); err != nil {
			t.Fatalf("cut at %d, again: %v\n%s", n, err, strings.Join(f.cmds, "\n"))
		}
		if es, _ := filepath.Glob(filepath.Join(f.home, ".agentyard*")); len(es) > 0 || boxOf(t, env) != nil {
			t.Fatalf("cut at %d: left %v", n, es)
		}
	}
	t.Fatal("it never ends")
}

// A folder half deleted there, in every state a crash can leave: the
// removal finishes, and so does adding the machine again.
func TestHalfRemovedSpace(t *testing.T) {
	for name, half := range map[string]func(dir string) error{
		"marked": func(dir string) error {
			s, err := config.ReadSpace(dir)
			s.Leaving = true
			return errors.Join(err, config.WriteSpace(dir, s))
		},
		"no program": func(dir string) error { return os.RemoveAll(filepath.Join(dir, "bin")) },
		"only the program": func(dir string) error {
			err := errors.Join(os.RemoveAll(filepath.Join(dir, "runtime")), os.Remove(filepath.Join(dir, "mesh.yaml")), os.Remove(filepath.Join(dir, "space.json")))
			return err
		},
		"gone": os.RemoveAll,
	} {
		for _, then := range []string{"remove", "add"} {
			t.Run(name+", then "+then, func(t *testing.T) {
				f := newFarAccount(t)
				env := computer(t)
				r := addBox(t, env, "")
				dir := filepath.Join(f.home, config.SpaceName(r.Space))
				if err := half(dir); err != nil {
					t.Fatal(err)
				}
				if then == "add" {
					again := addBox(t, env, "")
					if s, err := config.ReadSpace(dir); err != nil || s.Leaving || again.Space != r.Space {
						t.Errorf("%+v %v", s, err)
					}
					return
				}
				if _, err := env.removeHost(context.Background(), "box", removeOptions{}, nil); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(dir); err == nil {
					t.Error("it's still there")
				}
			})
		}
	}
}

// What isn't this computer's by its own file isn't deleted, nor what a link
// leads to, nor a project in the folder.
func TestRemovalRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(f *farAccount, dir string) error
		want string
	}{
		"a link in its place": {func(f *farAccount, dir string) error {
			return errors.Join(os.Rename(dir, f.home+"/precious"), os.Symlink(f.home+"/precious", dir))
		}, "is a link"},
		"another's": {func(f *farAccount, dir string) error {
			sp, err := config.ReadSpace(dir)
			sp.Computers = []config.SpaceComputer{{ID: "other1", Name: "Ann's PC"}}
			return errors.Join(err, config.WriteSpace(dir, sp))
		}, "Ann's PC"},
		"no file, but things in it": {func(f *farAccount, dir string) error { return os.Remove(filepath.Join(dir, "space.json")) }, "no file that says whose it is"},
		"a file of another folder's": {func(f *farAccount, dir string) error {
			return os.WriteFile(filepath.Join(dir, "space.json"), []byte(`{"id":"zzzzzz","computers":[]}`), 0o600)
		}, "about another folder"},
		"a project in it": {func(f *farAccount, dir string) error {
			f.write(filepath.Base(dir)+"/code/web/main.go", "package main")
			return f.hasProject(dir, "web", filepath.Join(dir, "code", "web"))
		}, "is a project folder inside"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFarAccount(t)
			env := computer(t)
			r := addBox(t, env, "")
			dir := filepath.Join(f.home, config.SpaceName(r.Space))
			f.write(config.SpaceName(r.Space)+"/state/web/keep", "keep")
			if err := c.set(f, dir); err != nil {
				t.Fatal(err)
			}
			_, err := env.removeHost(context.Background(), "box", removeOptions{}, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v", err)
			}
			if b, err := os.ReadFile(filepath.Join(dir, "state/web/keep")); err != nil || string(b) != "keep" {
				t.Errorf("deleted: %v", err)
			}
			if boxOf(t, env) == nil {
				t.Error("it isn't listed any more")
			}
		})
	}
}

// A machine that can't be reached: nothing goes by itself; its entry here
// goes on request, with the command for what stays, which is told once the
// machine is added again.
func TestRemoveUnreachable(t *testing.T) {
	f := newFarAccount(t)
	env := computer(t)
	r := addBox(t, env, "")
	dir := filepath.Join(f.home, config.SpaceName(r.Space))
	if err := f.hasProject(dir, "web", f.home); err != nil {
		t.Fatal(err)
	}
	f.down = true
	var out bytes.Buffer
	env.Stdout = &out
	err := runHost(context.Background(), []string{"remove", "box", "--yes"}, env)
	if err == nil || !strings.Contains(err.Error(), "can't be reached, so nothing was removed") || !strings.Contains(err.Error(), "space remove --for") || boxOf(t, env) == nil {
		t.Fatalf("%v", err)
	}
	if err := runHost(context.Background(), []string{"remove", "box", "--here", "--yes"}, env); err != nil {
		t.Fatal(err)
	}
	if boxOf(t, env) != nil || len(env.leftBehind()) != 1 || !strings.Contains(out.String(), "is still on box") {
		t.Errorf("%+v\n%s", env.leftBehind(), out.String())
	}
	f.down = false
	var evs []progress.Event
	res, err := addHost(context.Background(), env, hostAddRequest{Name: "again", Target: "me@box"}, progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), "again", progress.OpSetup, nil))
	if err != nil || !slices.Equal(res.Listed, []string{"web"}) || len(env.leftBehind()) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if !slices.ContainsFunc(evs, func(e progress.Event) bool { return strings.Contains(e.Msg, "which was there") }) {
		t.Errorf("events %+v", evs)
	}
	// The command it gave does it.
	_, cmd, _ := strings.Cut(out.String(), "run there:\n")
	if err := f.do(context.Background(), strings.TrimSpace(cmd), nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Error("it's still there")
	}
}

// One person's second computer takes the folder of the first: both list the
// same agents, each links under a name of its own, and one leaving leaves
// the other its agents.
func TestUseAnotherSpace(t *testing.T) {
	f := newFarAccount(t)
	a, b := computer(t), computer(t)
	ra := addBox(t, a, "")
	dir := filepath.Join(f.home, config.SpaceName(ra.Space))
	if err := f.hasProject(dir, "web", f.home); err != nil {
		t.Fatal(err)
	}
	own := addBox(t, b, "")
	rb := addBox(t, b, ra.Space)
	if rb.Space != ra.Space || !slices.Equal(rb.Listed, []string{"web"}) || !rb.Known || !rb.Forward {
		t.Fatalf("%+v", rb)
	}
	if h := boxOf(t, b); h.As != "mac-2" || h.RemoteSpaceID() != ra.Space {
		t.Errorf("%+v", h)
	}
	if _, err := os.Lstat(filepath.Join(f.home, config.SpaceName(own.Space))); err == nil {
		t.Error("b's own empty folder is still there")
	}
	// Not another any more, now that agents are listed.
	if _, err := addHost(context.Background(), b, hostAddRequest{Name: "box", Target: "me@box", Space: ownAgentyard}, nil); err == nil || !strings.Contains(err.Error(), "web") {
		t.Errorf("moved away from its agents: %v", err)
	}
	r, err := a.aboutRemoval(context.Background(), "box")
	if err != nil || !r.Shared {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := a.removeHost(context.Background(), "box", removeOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadMesh(filepath.Join(dir, "mesh.yaml"), f.home)
	if err != nil || m.Project("web") == nil || m.Host("mac") != nil || m.Host("mac-2") == nil {
		t.Errorf("%+v %v", m, err)
	}
	if _, err := addHost(context.Background(), a, hostAddRequest{Name: "box", Target: "me@box", Space: "zzz999"}, nil); err == nil || !strings.Contains(err.Error(), "any more") {
		t.Errorf("one that isn't there: %v", err)
	}
	if _, err := b.removeHost(context.Background(), "box", removeOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if es, _ := filepath.Glob(filepath.Join(f.home, ".agentyard*")); len(es) > 0 {
		t.Errorf("left %v", es)
	}
}

// The machine's own agentyard, as one person's other computer: its agents
// are listed here, and removing it deletes nothing there but the link.
func TestItsOwnAgentyard(t *testing.T) {
	f := newFarAccount(t)
	f.owner()
	env := computer(t)
	r := addBox(t, env, ownAgentyard)
	if r.Space != "" || r.Home != "~/.agentyard" || !slices.Equal(r.Listed, []string{"theirs"}) || r.Forward {
		t.Fatalf("%+v", r)
	}
	h := boxOf(t, env)
	if h.Home != "" || h.As != "mac-2" { // mac is another computer there, from before ids
		t.Errorf("%+v", h)
	}
	before := f.tree(".agentyard")
	mesh := filepath.Join(f.home, ".agentyard", "mesh.yaml")
	if _, err := env.removeHost(context.Background(), "box", removeOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	after := f.tree(".agentyard")
	if !strings.Contains(after[mesh], "mac: {}") || strings.Contains(after[mesh], "mac-2") {
		t.Errorf("mesh there: %s", after[mesh])
	}
	for _, x := range []string{mesh, filepath.Dir(mesh)} {
		delete(before, x)
		delete(after, x)
	}
	for p, was := range before {
		if after[p] != was {
			t.Errorf("%s: %.80q, was %.80q", p, after[p], was)
		}
	}
}

// A daemon doesn't start in a space that's being removed, whatever dials.
func TestNoDaemonInALeavingSpace(t *testing.T) {
	f := newFarAccount(t)
	env := computer(t)
	r := addBox(t, env, "")
	dir := filepath.Join(f.home, config.SpaceName(r.Space))
	s, err := config.ReadSpace(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Leaving = true
	if err := config.WriteSpace(dir, s); err != nil {
		t.Fatal(err)
	}
	run := func() error {
		return daemon.Run(context.Background(), daemon.Options{Dir: dir, UserHome: f.home, Log: io.Discard})
	}
	if err := run(); !errors.Is(err, config.ErrLeaving) {
		t.Errorf("%v", err)
	}
	// Nor once only its program is left of it, or a link that was starting
	// as it was deleted would make it again.
	if err := os.Remove(filepath.Join(dir, "space.json")); err != nil {
		t.Fatal(err)
	}
	if err := run(); !errors.Is(err, config.ErrNoSpace) {
		t.Errorf("%v", err)
	}
	spawned := false
	err = startDaemon(context.Background(), dir, "", func(string, []string) (func() error, error) {
		spawned = true
		return nil, errors.New("spawned")
	}, func(context.Context, string) (registry.Source, error) { return nil, errors.New("none") })
	if !errors.Is(err, config.ErrNoSpace) || spawned {
		t.Errorf("started one: %v", err)
	}
}
