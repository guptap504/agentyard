package setup

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/testkit"
)

// pinMachine is a sandboxed machine.
func pinMachine(t *testing.T) *machine {
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.o.GVisorAssets, m.o.Run = gvisorAssetsFor(t, m.o.Run)
	return m
}

// An adapter that depends on its release line (Install.Host.SameLine) doesn't
// run the user's own binary of a newer line until agentyard's own version is
// of that line, having passed its checks here: setup installs that beside
// theirs, says why, and says how agents sign in (Install.Host.SignIn). The
// user's own at agentyard's version, or a patch release above it, is used as
// it is; an older one isn't.
func TestEnsureHostPinnedLine(t *testing.T) {
	testkit.NeedSymlinks(t)
	n := 0
	for _, a := range harness.All() {
		ins, _ := a.Install(harness.InstallInput{})
		if ins.Host == nil || !ins.Host.SameLine {
			continue
		}
		n++
		in := a.Info()
		t.Run(in.Name, func(t *testing.T) {
			m := pinMachine(t)
			if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil {
				t.Fatal(err)
			}
			own := filepath.Join(t.TempDir(), in.Binary)
			os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755)
			ownReal, _ := filepath.EvalSymlinks(own) // macOS's /var is /private/var
			m.onPath[in.Binary] = own
			m.version[own] = "99.0.0\n" // newer than any pin
			p, err := EnsureHostHarness(context.Background(), m.o, m.rep(), in.Name)
			if err != nil || len(m.installed) != 1 || m.installed[0] != ins.Host.Version {
				t.Fatalf("%q %v, installs %v", p, err, m.installed)
			}
			if r, _ := filepath.EvalSymlinks(p.Path); r == ownReal {
				t.Errorf("links the user's own %s", own)
			}
			if !m.said(progress.Info, in.Name, "is newer than any agentyard has checked") {
				t.Errorf("no reason given: %+v", m.events)
			}
			if ins.Host.SignIn == "" || !m.said(progress.OK, in.Name, ins.Host.SignIn) {
				t.Errorf("no sign-in text %q: %+v", ins.Host.SignIn, m.events)
			}
			// The user updates theirs to a patch release on the line: the
			// next start runs it, not the copy agentyard installed.
			_, upd := bumpPatch(ins.Host.Version, +1)
			m.version[own] = upd + "\n"
			p, err = EnsureHostHarness(context.Background(), m.o, m.rep(), in.Name)
			if r, _ := filepath.EvalSymlinks(p.Path); err != nil || r != ownReal || len(m.installed) != 1 {
				t.Errorf("after the user's update to %s: %s %v, installs %v", upd, p, err, m.installed)
			}

			// Agentyard's own has reached the user's line: theirs is used.
			harness.Know(in.Name, harness.Release{Version: "99.0.0", Sums: map[string]string{"linux/amd64": strings.Repeat("a", 64)}})
			harness.Use(in.Name, "99.0.0")
			m0 := pinMachine(t)
			m0.onPath[in.Binary], m0.version[own] = own, "99.0.0\n"
			p, err = EnsureHostHarness(context.Background(), m0.o, m0.rep(), in.Name)
			harness.Use(in.Name, "")
			if err != nil || p.Version != "99.0.0" || len(m0.installed) != 0 {
				t.Errorf("the user's own on the line that passed: %+v %v, installs %v", p, err, m0.installed)
			}

			m2 := pinMachine(t)
			if _, err := Ensure(context.Background(), m2.o, m2.rep()); err != nil {
				t.Fatal(err)
			}
			m2.onPath[in.Binary] = own
			m2.version[own] = ins.Host.Version + "\n"
			if _, err := EnsureHostHarness(context.Background(), m2.o, m2.rep(), in.Name); err != nil || len(m2.installed) != 0 {
				t.Errorf("the pinned version of the user's own: %v, installs %v", err, m2.installed)
			}

			// A patch release above the pin, on its line: the user's own.
			line, patch := bumpPatch(ins.Host.Version, +1)
			m3 := pinMachine(t)
			if _, err := Ensure(context.Background(), m3.o, m3.rep()); err != nil {
				t.Fatal(err)
			}
			m3.onPath[in.Binary] = own
			m3.version[own] = patch + "\n"
			p, err = EnsureHostHarness(context.Background(), m3.o, m3.rep(), in.Name)
			if r, _ := filepath.EvalSymlinks(p.Path); err != nil || len(m3.installed) != 0 || r != ownReal {
				t.Errorf("%s %s, the user's own on the pin's line %s: %s %v, installs %v", in.Name, patch, line, p, err, m3.installed)
			}

			// The user chose the pin's version for agents: that one it is,
			// though theirs is newer and was used before.
			harness.Keep(in.Name, true)
			defer harness.Keep(in.Name, false)
			p, err = EnsureHostHarness(context.Background(), m3.o, m3.rep(), in.Name)
			if r, _ := filepath.EvalSymlinks(p.Path); err != nil || len(m3.installed) != 1 || m3.installed[0] != ins.Host.Version || r == ownReal {
				t.Errorf("%s kept at %s: %s %v, installs %v", in.Name, ins.Host.Version, p, err, m3.installed)
			}
			harness.Keep(in.Name, false)
			p, err = EnsureHostHarness(context.Background(), m3.o, m3.rep(), in.Name)
			if r, _ := filepath.EvalSymlinks(p.Path); err != nil || r != ownReal {
				t.Errorf("%s, not kept any more: %s %v", in.Name, p, err)
			}

			// An older patch on the line isn't the pin's.
			if _, older := bumpPatch(ins.Host.Version, -1); older != "" {
				m4 := pinMachine(t)
				if _, err := Ensure(context.Background(), m4.o, m4.rep()); err != nil {
					t.Fatal(err)
				}
				m4.onPath[in.Binary] = own
				m4.version[own] = older + "\n"
				if _, err := EnsureHostHarness(context.Background(), m4.o, m4.rep(), in.Name); err != nil || len(m4.installed) != 1 {
					t.Errorf("%s %s, older than the pin: %v, installs %v", in.Name, older, err, m4.installed)
				}
			}
		})
	}
	if n == 0 {
		t.Fatal("no adapter pins a release line")
	}
}

// bumpPatch is v's major.minor and v with its patch moved by d ("" when
// that's below 0).
func bumpPatch(v string, d int) (line, out string) {
	parts := strings.SplitN(v, ".", 3)
	n, _ := strconv.Atoi(parts[2])
	if n+d < 0 {
		return parts[0] + "." + parts[1], ""
	}
	return parts[0] + "." + parts[1], parts[0] + "." + parts[1] + "." + strconv.Itoa(n+d)
}

// Every host install says how its agents sign in, in its own terms: no
// adapter falls back to "log in once in an agent's window".
func TestHostInstallsSaySignIn(t *testing.T) {
	for _, a := range harness.All() {
		ins, _ := a.Install(harness.InstallInput{})
		if ins.Host != nil && strings.TrimSpace(ins.Host.SignIn) == "" {
			t.Errorf("%s: no Install.Host.SignIn", a.Info().Name)
		}
	}
}
