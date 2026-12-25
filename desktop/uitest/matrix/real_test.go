package matrix

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

const (
	realHello    = "TestRealHello"
	realHelloVar = "AGENTYARD_MATRIX_REAL_HELLO"
	realHomeVar  = "AGENTYARD_MATRIX_REAL_HOME"
	realGHVar    = "AGENTYARD_MATRIX_REAL_GH"
)

// TestRealHello is the one test here that uses the user's own logins and
// asks the real providers: one short question to each harness on another
// machine, which has no login and uses this computer's. It's off unless
// AGENTYARD_MATRIX_REAL_HELLO=1, runs only on a Mac, and takes TestRemote's
// variables; AGENTYARD_MATRIX_ONLY names the harnesses, and
// AGENTYARD_MATRIX_REAL_MODELS a model for some ("<harness>=<model> ..."):
// without one a harness may choose a free model, which needs no login and so
// says nothing about it.
//
// The logins are read where they are and never copied here: the Keychain and
// gh through a stub that only reads, the harnesses' folders through links that
// this test's programs can't write to. The machine gets what agentyard sends
// it (an access token or a key, never a refresh token) in its throwaway home,
// which is deleted at the end, also after a failure. A login that's only a
// variable of the user's shell isn't seen. What it says and pictures
// (<dir>/shots) stay on this computer, and may show the account's name.
//
// AGENTYARD_MATRIX_REAL_HELLO=dry is its rehearsal: the same steps with
// made-up logins in a home of the test's own and the stand-in for the
// providers, so nothing of the user's is read and nobody is asked.
func TestRealHello(t *testing.T) {
	how := os.Getenv(realHelloVar)
	if how != "1" && how != "dry" {
		t.Skip(realHelloVar + " isn't 1: it asks the real providers with your own logins")
	}
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if runtime.GOOS != "darwin" || target == "" || target == "stand-in" && how != "dry" {
		t.Skip("it needs a Mac, and AGENTYARD_MATRIX_FAR a real machine")
	}
	var cells []cell
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	for i, h := range harness.Names() {
		if len(only) == 0 || slices.Contains(only, h) {
			c := cell{Name: fmt.Sprintf("h%02d", i+1), Harness: h, Isolation: "none", Login: "forward", Host: farHost}
			for _, m := range strings.Fields(os.Getenv("AGENTYARD_MATRIX_REAL_MODELS")) {
				if of, model, _ := strings.Cut(m, "="); of == h {
					c.Model = model
				}
			}
			cells = append(cells, c)
		}
	}
	w := farWorld(t, target, cells)
	if w == nil {
		return
	}
	if err := w.far.logins(); err != nil {
		t.Fatal(err)
	}
	r := &ran{w: w, row: row{cell: cell{Name: "machine", Host: farHost}}}
	r.do("add the machine", true, func() (string, error) { return "", w.addMachine(farHost, "far") })
	if r.bad {
		t.FailNow()
	}
	var rows []row
	for _, c := range cells {
		rows = append(rows, w.asksReally(c))
	}
	r.do("remove the machine", false, func() (string, error) { return "", w.removeMachine(farHost) })
	r.do("its copies gone", false, func() (string, error) {
		left, err := w.lentTo(cell{})
		if err == nil && left != "" {
			err = errors.New("still there: " + left)
		}
		return "", err
	})
	t.Log("\n" + table(append(rows, r.row)))
}

// asksReally adds an agent, asks it one question and removes it.
func (w *world) asksReally(c cell) row {
	r := &ran{w: w, row: row{cell: c}}
	if w.dry {
		c.Model = w.about[c.Harness].Model
	}
	dir, _, err := w.project(c)
	if err != nil {
		w.t.Fatal(err)
	}
	none := false
	r.do("this computer's login", true, func() (string, error) {
		err := w.standsIn(c)
		if err != nil && strings.Contains(err.Error(), harnessLabel(c.Harness)+": no login yet") {
			none = true
			return "this computer has none", nil
		}
		return "", err
	})
	if none {
		return r.row
	}
	w.pass.Store(true) // the harness is installed there
	defer w.pass.Store(false)
	r.do("add", true, func() (string, error) {
		return "", errors.Join(w.form(c, dir), w.add(c), w.gone(want{Role: "dialog", Label: dialog}, 30*time.Second))
	})
	r.do("start", true, func() (string, error) { return w.ready(c, 15*time.Minute) }) // with its installation
	r.do("a real answer", false, func() (string, error) {
		had, _ := w.screenOf(c)
		answered := func(s string) bool { return strings.Count(s, "42") > strings.Count(had, "42") }
		const question = "Reply with only the number that is 19 plus 23."
		if err := w.types(c.addr(), question, "Enter"); err != nil {
			return "", err
		}
		start, again := time.Now(), false
		err := w.until(2*time.Minute, "the answer", func() (bool, string) {
			s, err := w.screenOf(c)
			if !again && err == nil && time.Since(start) > 20*time.Second && !answered(s) {
				again = true
				text := "" // it's in its box, and wants Enter once more
				if strings.Count(s, "19 plus 23") == strings.Count(had, "19 plus 23") {
					text = question // it was dropped: the window wasn't on screen yet
				}
				_ = w.types(c.addr(), text, "Enter")
			}
			return err == nil && answered(s), tail(s, 700)
		})
		return time.Since(start).Round(time.Second).String(), err
	})
	r.do("the login only in agentyard's secrets", false, func() (string, error) {
		out, err := w.far.run(`cd ~ && for f in ~/@AY/secrets/*; do
	case "$f" in *.json|*.header) continue;; esac
	[ -s "$f" ] || continue
	grep -rlF -f "$f" . --exclude-dir=node_modules --exclude-dir=secrets --exclude=patterns 2>/dev/null
done | sort -u; [ -n "$(ls ~/@AY/secrets/*.meta.json 2>/dev/null)" ] || echo "none of the secrets: there are none"; true`, "")
		if err == nil && strings.TrimSpace(out) != "" {
			err = errors.New("it's in " + out)
		}
		return "", err
	})
	r.bad = !w.inList(c.addr())
	r.do("remove", false, func() (string, error) { return "", w.remove(c, dir) })
	return r.row
}

// linked are the harnesses' folders and files that hold a login or say which
// one is used.
var linked = []string{".claude", ".claude.json", ".codex", ".pi", ".gemini", ".copilot", ".local/share/opencode"}

// realLogins links them into the test's home, last of all that's put there.
func (w *world) realLogins() {
	w.t.Cleanup(func() {
		if err := w.unlink(); err != nil {
			w.t.Error(err)
		}
	})
	home := w.realHome()
	for _, h := range harness.Names() {
		if w.dry {
			if err := putLogin(home, h, w.about[h].Key, true); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	for _, at := range linked {
		to, from := filepath.Join(home, at), w.in("h", at)
		if _, err := os.Stat(to); err != nil {
			continue
		}
		if _, err := os.Lstat(from); err == nil {
			w.t.Fatalf("%s is there from another test: give this one a folder of its own (AGENTYARD_MATRIX_DIR)", from)
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(from), 0o700), os.Symlink(to, from)); err != nil {
			w.t.Fatal(err)
		}
	}
	e := w.realEnv()
	for _, h := range harness.Names() {
		for k, v := range w.about[h].Env {
			if w.dry {
				e[k] = strings.ReplaceAll(v, "@KEY@", w.about[h].Key)
			}
		}
	}
	e["PATH"] = w.in("b") + ":" + systemPath
	for at, text := range loginShell(e) {
		w.put(w.in("h", at), text)
	}
}

// noRenewal stands in for the programs with which a harness renews its login
// in place (HostLogin.Renew): with the login's folder closed to writing, the
// new refresh token would be lost and the user signed out. The login is used
// as it is.
func (w *world) noRenewal() {
	for _, a := range harness.All() {
		h := a.Auth().Host
		if h == nil || len(h.Renew) == 0 {
			continue
		}
		at := w.in("b", h.Renew[0])
		_ = os.Remove(at)
		w.put(at, "#!/bin/sh\necho \"$0 $*\" >> '"+w.in("t", "not-renewed")+"'\nexit 1\n")
		if err := os.Chmod(at, 0o700); err != nil {
			w.t.Fatal(err)
		}
	}
}

// unlink takes the links away: the links, never what they lead to.
func (w *world) unlink() error {
	var errs []error
	for _, at := range linked {
		if i, err := os.Lstat(w.in("h", at)); err == nil && i.Mode()&os.ModeSymlink != 0 {
			errs = append(errs, os.Remove(w.in("h", at)))
		}
	}
	return errors.Join(errs...)
}

// realHome is where the user's logins are.
func (w *world) realHome() string {
	if w.dry {
		at := w.in("user")
		if err := os.MkdirAll(at, 0o700); err != nil {
			w.t.Fatal(err)
		}
		return at
	}
	home, err := os.UserHomeDir()
	if err != nil {
		w.t.Fatal(err)
	}
	return home
}

// realEnv is where the stubs find what they read; none in a rehearsal.
func (w *world) realEnv() map[string]string {
	if !w.real || w.dry {
		return map[string]string{}
	}
	home := w.realHome()
	gh, _ := exec.LookPath("gh")
	return map[string]string{realHomeVar: home, realGHVar: gh}
}

// TestNeverThroughALink: a fake login isn't written, nor a login taken away,
// where a link leads out of the test's home.
func TestNeverThroughALink(t *testing.T) {
	home, real := t.TempDir(), t.TempDir()
	theirs := filepath.Join(real, "auth.json")
	if err := errors.Join(os.WriteFile(theirs, []byte("theirs"), 0o600), os.Symlink(real, filepath.Join(home, ".codex")), os.Symlink(theirs, filepath.Join(home, ".claude.json"))); err != nil {
		t.Skip(err) // Windows without links
	}
	for _, there := range []bool{true, false} {
		if err := putLogin(home, "codex", "key", there); err == nil {
			t.Error("through a folder's link")
		}
		if err := putFiles(filepath.Join("testdata", "logins", "claude", "base"), home, "", there); err == nil {
			t.Error("through a file's link")
		}
	}
	w := &world{t: t, dir: home, dirs: map[string]string{"h": home}}
	if err := w.unlink(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(theirs); string(b) != "theirs" {
		t.Errorf("their file is %q", b)
	}
	if err := putLogin(home, "codex", "key", true); err != nil {
		t.Error(err)
	}
}

// realProgram is security or gh for TestRealHello: to read a login, nothing
// else.
func realProgram(name, home string, args []string) int {
	at := "/usr/bin/security"
	ok := len(args) > 0 && args[0] == "find-generic-password"
	if name == "gh" {
		at, ok = os.Getenv(realGHVar), len(args) > 1 && args[0] == "auth" && args[1] == "token"
	}
	if !ok || at == "" {
		fmt.Fprintln(os.Stderr, name+": not in this test")
		return 1
	}
	c := exec.Command(at, args...)
	c.Env = append(os.Environ(), "HOME="+home)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Run(); err != nil {
		if e, ok := errors.AsType[*exec.ExitError](err); ok {
			return e.ExitCode()
		}
		return 1
	}
	return 0
}

// readsOnly keeps TestRealHello's programs from writing where the user's
// logins, agentyard and harnesses are; SQLite's own two files beside a
// database that's open elsewhere are what a reader needs.
func (w *world) readsOnly(argv []string) []string {
	home, _ := os.UserHomeDir()
	p := []string{"(version 1)", "(allow default)"}
	var d []string
	for _, x := range []string{".agentyard", ".claude", ".claude.json", ".codex", ".pi", ".gemini", ".copilot", ".config", ".aws", ".ssh", ".gnupg", ".local/share", "Library/Keychains", "Library/LaunchAgents"} {
		d = append(d, `(subpath "`+filepath.Join(home, x)+`")`)
	}
	p = append(p, "(deny file-write* "+strings.Join(d, " ")+")",
		`(deny file-read* (subpath "`+filepath.Join(home, ".agentyard")+`"))`,
		`(allow file-write* (literal "`+filepath.Join(home, ".local/share/opencode/opencode.db-shm")+`") (literal "`+filepath.Join(home, ".local/share/opencode/opencode.db-wal")+`"))`,
		`(allow process-exec (literal "/bin/ps") (literal "/usr/bin/login") (literal "/usr/bin/ssh") (literal "/usr/bin/security") (with no-sandbox))`)
	return append([]string{"/usr/bin/sandbox-exec", "-p", strings.Join(p, "\n")}, argv...)
}
