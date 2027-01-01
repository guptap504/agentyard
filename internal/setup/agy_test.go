package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/agy"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/testkit"
)

// agyMachine is a sandboxed machine whose sh runs agy's pinned install:
// the installed agy reports the pinned version.
func agyMachine(t *testing.T) *machine {
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.o.GVisorAssets, m.o.Run = gvisorAssetsFor(t, m.o.Run)
	return m
}

// An unisolated agy agent gets the pinned agy, installed as the user in
// their home on its first start, and linked as runtime/bin/agy; one the
// user has that's older than agy's minimum is passed over.
func TestEnsureHostAgy(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := agyMachine(t)
	if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(t.TempDir(), "agy")
	os.WriteFile(old, []byte("#!/bin/sh\n"), 0o755)
	m.onPath["agy"] = old
	m.version[old] = "1.5.2\n"
	p, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy")
	if err != nil || len(m.installed) != 1 || m.installed[0] != agy.Version {
		t.Fatalf("%+v %v, installs %v", p, err, m.installed)
	}
	if p.Path != filepath.Join(BinDir(m.o.Home), "agy") || p.Version != "1.6.5" {
		t.Errorf("%+v", p)
	}
	if r, _ := filepath.EvalSymlinks(p.Path); !strings.HasSuffix(r, filepath.Join(agy.HostDir(agy.Version), "agy")) {
		t.Errorf("links to %q", r)
	}
	man, _ := Load(m.o.Home)
	if man.HostHarnesses["agy"] == nil || man.HostHarnesses["agy"].Source != "installed by agentyard" || man.HostHarnesses["claude"] != nil {
		t.Errorf("manifest %+v %+v", man.HostHarnesses, man.HostHarnesses["claude"])
	}
	if !m.said(progress.Info, "agy", "too old") {
		t.Errorf("events %+v", m.events)
	}
	if _, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy"); err != nil || len(m.installed) != 1 {
		t.Errorf("second call: %v, installs %v", err, m.installed)
	}
}

// An agy of the user's own that's as new as agentyard's is used, not replaced.
func TestEnsureHostAgyUsesTheUsersOwn(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := agyMachine(t)
	if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "agy")
	os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755)
	m.onPath["agy"] = own
	m.version[own] = harness.Plain(agy.Version) + "\n"
	if _, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy"); err != nil || len(m.installed) != 0 {
		t.Fatalf("%v, installs %v", err, m.installed)
	}
}

func TestOlderThan(t *testing.T) {
	for _, c := range []struct {
		v, min string
		want   bool
	}{
		{"1.5.29", "1.5.30", true}, {"1.5.30", "1.5.30", false}, {"1.6.1", "1.5.30", false},
		{"1.6.1-5833254750781440", "1.5.30", false}, {"2", "1.5.30", false}, {"x", "1.5.30", true}, {"1.5", "1.5.30", true},
	} {
		if got := harness.Older(c.v, c.min); got != c.want {
			t.Errorf("harness.Older(%q, %q) = %v", c.v, c.min, got)
		}
	}
}

// The pinned install is sha-checked for every platform agy has a build
// for, and on Windows checks Google's signature too.
func TestAgyHostScripts(t *testing.T) {
	ins, _ := agy.Adapter{}.Install(harness.InstallInput{Version: agy.Version})
	h := ins.Host
	for _, pl := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64"} {
		a, ok := agy.Build(agy.Version, pl)
		if !ok || !strings.Contains(h.Script, "u="+a.URL+" sha="+a.Sum) {
			t.Errorf("%s: %v\n%s", pl, ok, h.Script)
		}
	}
	for _, pl := range []string{"windows/amd64", "windows/arm64"} {
		a, ok := agy.Build(agy.Version, pl)
		if !ok || !strings.Contains(h.WinScript, a.Sum) {
			t.Errorf("%s: %v", pl, ok)
		}
	}
	for _, want := range []string{"Get-FileHash", "Get-AuthenticodeSignature", "O=Google LLC", "--gemini_dir"} {
		if !strings.Contains(h.WinScript, want) {
			t.Errorf("WinScript lacks %q", want)
		}
	}
	if strings.Contains(h.Script, "sudo") || strings.Contains(h.WinScript, "RunAs") {
		t.Error("a host install must never need root")
	}
}

// A disk too full for a harness is said before its installer runs into it.
func TestNoRoomForAHarness(t *testing.T) {
	m := agyMachine(t)
	m.o.Free = func(string) (int64, error) { return 19_000_000, nil }
	_, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy")
	if !disk.IsNoSpace(err) || !strings.Contains(err.Error(), "19 MB free") {
		t.Errorf("%v", err)
	}
}

// An installer that fails says why, in its last words.
func TestFailedInstallerSaysWhy(t *testing.T) {
	m := agyMachine(t)
	run := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "sh" && len(args) > 3 && args[2] == "install-agy" {
			return nil, &exec.ExitError{Stderr: []byte("downloading\nError: EACCES: permission denied, mkdir '/home/me/.config'\n")}
		}
		return run(ctx, name, args...)
	}
	if _, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy"); err == nil || !strings.HasSuffix(err.Error(), "permission denied, mkdir '/home/me/.config'") {
		t.Errorf("%v", err)
	}
}

// The version agents use can't be installed: they go on with what they have,
// or start with the user's own older one, and it's said.
func TestInstallFailsAgentsGoOn(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := agyMachine(t)
	first, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy")
	if err != nil {
		t.Fatal(err)
	}
	run := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "sh" {
			return nil, &exec.ExitError{Stderr: []byte("download: checksum did NOT match")}
		}
		return run(ctx, name, args...)
	}
	harness.Know("agy", harness.Release{Version: "9.0.0-1", Sums: map[string]string{"linux/arm64": strings.Repeat("a", 64)}})
	harness.Use("agy", "9.0.0-1")
	defer harness.Use("agy", "")
	got, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy")
	if err != nil || got.Version != first.Version || !m.said(progress.Warn, "agy", "did NOT match: agents go on with "+first.Version) {
		t.Errorf("%+v %v\n%+v", got, err, m.events)
	}
	if dirs, _ := filepath.Glob(filepath.Join(m.o.installs(), "agy-9*")); len(dirs) != 0 {
		t.Errorf("left behind: %v", dirs)
	}

	m2 := agyMachine(t)
	m2.o.Run = m.o.Run
	own := filepath.Join(t.TempDir(), "agy")
	os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755)
	m2.onPath["agy"], m.version[own] = own, "1.5.31\n"
	if got, err := EnsureHostHarness(context.Background(), m2.o, m2.rep(), "agy"); err != nil || got.Version != "1.5.31" {
		t.Errorf("the user's own: %+v %v", got, err)
	}
}

// Another version goes in beside the one agents run, which stays theirs
// until it's told to be the one; then the old one can go, and what agents
// are linked to can't.
func TestVersionsSideBySide(t *testing.T) {
	testkit.NeedSymlinks(t)
	m := agyMachine(t)
	first, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy")
	if err != nil {
		t.Fatal(err)
	}
	harness.Know("agy", harness.Release{Version: "9.0.0-1", Sums: map[string]string{"linux/arm64": strings.Repeat("a", 64)}})
	bin, err := InstallVersion(context.Background(), m.o, m.rep(), "agy", "9.0.0-1")
	if err != nil || !strings.Contains(bin, "agy-9.0.0-1") {
		t.Fatalf("%s %v", bin, err)
	}
	if again, err := InstallVersion(context.Background(), m.o, m.rep(), "agy", "9.0.0-1"); err != nil || again != bin || len(m.installed) != 2 {
		t.Errorf("again: %s %v, installs %v", again, err, m.installed)
	}
	target := func() string { p, _ := filepath.EvalSymlinks(first.Path); return p }
	was := target()
	if got, _ := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy"); got.Version != first.Version || target() != was {
		t.Errorf("agents run %+v before it's in use", got)
	}
	RemoveVersions(m.o, "agy", []string{"9.0.0-1"})
	if target() != was {
		t.Error("what agents are linked to was removed")
	}
	harness.Use("agy", "9.0.0-1")
	defer harness.Use("agy", "")
	if got, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy"); err != nil || got.Version != "9.0.0" || target() != bin {
		t.Errorf("%+v %v, runs %s", got, err, target())
	}
	RemoveVersions(m.o, "agy", []string{"9.0.0-1"})
	if _, err := os.Stat(was); err == nil || !fileExists(bin) {
		t.Errorf("the old one is still there, or the new one gone (%v)", err)
	}
	// An install that was cut short is done again.
	os.Remove(m.o.installed("agy", "9.0.0-1"))
	if _, err := InstallVersion(context.Background(), m.o, m.rep(), "agy", "9.0.0-1"); err != nil || len(m.installed) != 3 {
		t.Errorf("%v, installs %v", err, m.installed)
	}
}
