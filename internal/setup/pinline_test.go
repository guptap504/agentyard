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
	"github.com/guptap504/agentyard/internal/testpath"
)

// pinMachine is a sandboxed machine whose sh runs a's pinned host
// install: the installed binary reports its pinned version.
func pinMachine(t *testing.T, a harness.Adapter) *machine {
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.o.GVisorAssets, m.o.Run = gvisorAssetsFor(t, m.o.Run)
	in := a.Info()
	ins, _ := a.Install(harness.InstallInput{})
	fake := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "sh" && len(args) > 3 && args[2] == "install-"+in.Binary {
			m.installed = append(m.installed, args[3])
			bin := filepath.Join(m.o.User, ins.Host.Local, in.Binary)
			os.MkdirAll(filepath.Dir(bin), 0o755)
			m.version[bin] = ins.Host.Version + "\n"
			return nil, os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
		}
		return fake(ctx, name, args...)
	}
	return m
}

// An adapter pinned to its release line (Install.Host.SameLine) never runs
// the user's own binary of another line, a newer one included: setup
// installs the pin beside it, says why, and says how agents sign in
// (Install.Host.SignIn). The user's own at the pin, or a patch release
// above it on the same major.minor, is used as it is; an older patch isn't.
func TestEnsureHostPinnedLine(t *testing.T) {
	testpath.NeedSymlinks(t)
	n := 0
	for _, a := range harness.All() {
		ins, _ := a.Install(harness.InstallInput{})
		if ins.Host == nil || !ins.Host.SameLine {
			continue
		}
		n++
		in := a.Info()
		t.Run(in.Name, func(t *testing.T) {
			m := pinMachine(t, a)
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
			if r, _ := filepath.EvalSymlinks(p); r == ownReal {
				t.Errorf("links the user's own %s", own)
			}
			if !m.said(progress.Info, in.Name, "at or above the "+ins.Host.Version+" agentyard pins") {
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
			if r, _ := filepath.EvalSymlinks(p); err != nil || r != ownReal || len(m.installed) != 1 {
				t.Errorf("after the user's update to %s: %s %v, installs %v", upd, p, err, m.installed)
			}

			m2 := pinMachine(t, a)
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
			m3 := pinMachine(t, a)
			if _, err := Ensure(context.Background(), m3.o, m3.rep()); err != nil {
				t.Fatal(err)
			}
			m3.onPath[in.Binary] = own
			m3.version[own] = patch + "\n"
			p, err = EnsureHostHarness(context.Background(), m3.o, m3.rep(), in.Name)
			if r, _ := filepath.EvalSymlinks(p); err != nil || len(m3.installed) != 0 || r != ownReal {
				t.Errorf("%s %s, the user's own on the pin's line %s: %s %v, installs %v", in.Name, patch, line, p, err, m3.installed)
			}

			// An older patch on the line isn't the pin's.
			if _, older := bumpPatch(ins.Host.Version, -1); older != "" {
				m4 := pinMachine(t, a)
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

func TestOnLine(t *testing.T) {
	for v, want := range map[string]bool{"2.6.6": true, "2.6.7": true, "v2.6.10": true, "2.6.7-beta": true, "2.6.5": false, "2.7.0": false, "3.6.6": false, "2.6": false, "x.y": false} {
		if got := onLine(v, "2.6.6"); got != want {
			t.Errorf("onLine(%q, 2.6.6) = %v", v, got)
		}
	}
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
