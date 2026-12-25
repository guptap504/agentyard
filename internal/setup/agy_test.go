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
	"github.com/guptap504/agentyard/internal/testpath"
)

// agyMachine is a sandboxed machine whose sh runs agy's pinned install:
// the installed agy reports the pinned version.
func agyMachine(t *testing.T) *machine {
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	m.o.GVisorAssets, m.o.Run = gvisorAssetsFor(t, m.o.Run)
	fake := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "sh" && len(args) > 3 && args[2] == "install-agy" {
			m.installed = append(m.installed, args[3])
			bin := filepath.Join(m.o.User, agy.HostDir, "agy")
			os.MkdirAll(filepath.Dir(bin), 0o755)
			m.version[bin] = "1.6.1\n"
			return nil, os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
		}
		return fake(ctx, name, args...)
	}
	return m
}

// An unisolated agy agent gets the pinned agy, installed as the user in
// their home on its first start, and linked as runtime/bin/agy; one the
// user has that's older than agy's minimum is passed over.
func TestEnsureHostAgy(t *testing.T) {
	testpath.NeedSymlinks(t)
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
		t.Fatalf("%q %v, installs %v", p, err, m.installed)
	}
	if p != filepath.Join(BinDir(m.o.Home), "agy") {
		t.Errorf("path %q", p)
	}
	if r, _ := filepath.EvalSymlinks(p); !strings.HasSuffix(r, filepath.Join(agy.HostDir, "agy")) {
		t.Errorf("links to %q", r)
	}
	man, _ := Load(m.o.Home)
	if man.HostHarnesses["agy"] == nil || man.HostHarnesses["agy"].Source != "installed by agentyard" || man.Claude != nil {
		t.Errorf("manifest %+v %+v", man.HostHarnesses, man.Claude)
	}
	if !m.said(progress.Info, "agy", "too old") {
		t.Errorf("events %+v", m.events)
	}
	if _, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy"); err != nil || len(m.installed) != 1 {
		t.Errorf("second call: %v, installs %v", err, m.installed)
	}
}

// A recent enough agy of the user's own is used, not replaced.
func TestEnsureHostAgyUsesTheUsersOwn(t *testing.T) {
	testpath.NeedSymlinks(t)
	m := agyMachine(t)
	if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "agy")
	os.WriteFile(own, []byte("#!/bin/sh\n"), 0o755)
	m.onPath["agy"] = own
	m.version[own] = "1.5.30\n"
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
		if got := olderThan(c.v, c.min); got != c.want {
			t.Errorf("olderThan(%q, %q) = %v", c.v, c.min, got)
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
		if !ok || !strings.Contains(h.Script, "u="+a.URL+" sha="+a.SHA256) {
			t.Errorf("%s: %v\n%s", pl, ok, h.Script)
		}
	}
	for _, pl := range []string{"windows/amd64", "windows/arm64"} {
		a, ok := agy.Build(agy.Version, pl)
		if !ok || !strings.Contains(h.WinScript, a.SHA256) {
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
