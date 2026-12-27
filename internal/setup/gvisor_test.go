package setup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/guptap504/agentyard/internal/progress"
)

func gvisorRelease(t *testing.T) []byte {
	t.Helper()
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	for _, n := range append(gvisorFiles, "containerd-shim-runsc-v1", "gvisor-bin/checkpointgofer") {
		body := "#!/bin/sh\n# " + n + "\n"
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	var zb bytes.Buffer
	zw, _ := zstd.NewWriter(&zb)
	zw.Write(tb.Bytes())
	zw.Close()
	return zb.Bytes()
}

func gvisorOptions(t *testing.T, release []byte, restricted bool, probe error) (Options, *[]string) {
	srv := serve(t, map[string][]byte{"/gvisor.tar.zstd": release})
	sum := sha256.Sum256(release)
	var ran []string
	aa := t.TempDir()
	return Options{
		Home: homeUnder(t, aa), GOOS: "linux", GOARCH: "amd64", HTTP: srv.Client(),
		GVisorAssets: map[string]asset{"linux/amd64": {srv.URL + "/gvisor.tar.zstd", hex.EncodeToString(sum[:]), int64(len(release))}},
		Userns:       func() bool { return restricted },
		AppArmorDir:  aa,
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return []byte("Error: re-executing self: permission denied\n"), probe
		},
	}, &ran
}

// homeUnder is an agentyard home in a home folder (@{HOME}) of the
// AppArmor dir aa, which agentyard's profile covers: it adds a temporary
// folder to aa's @{HOMEDIRS}.
func homeUnder(t *testing.T, aa string) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(aa, "tunables", "home.d")
	os.MkdirAll(d, 0o755)
	f, err := os.OpenFile(filepath.Join(d, "test-"+filepath.Base(base)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("@{HOMEDIRS}+=" + filepath.ToSlash(base) + "/\n") // AppArmor's form
	f.Close()
	home := filepath.Join(base, "me", "ay-home")
	os.MkdirAll(home, 0o755)
	return home
}

// Setup unpacks only what agentyard uses of the pinned release, and checks
// that a rootless sandbox runs.
func TestEnsureGVisorInstallsAndProbes(t *testing.T) {
	o, ran := gvisorOptions(t, gvisorRelease(t), false, nil)
	g := ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
	if !g.Ready() {
		t.Fatalf("not ready: %+v", g)
	}
	for _, f := range gvisorFiles {
		if _, err := os.Stat(filepath.Join(gvisorDir(o.Home, GVisorVersion), f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(gvisorDir(o.Home, GVisorVersion), "containerd-shim-runsc-v1")); err == nil {
		t.Error("unpacked a file agentyard doesn't use")
	}
	if len(*ran) != 1 || !strings.Contains((*ran)[0], "--rootless --ignore-cgroups --network=none do true") {
		t.Errorf("probe: %v", *ran)
	}
}

// Under Ubuntu's AppArmor restriction with no profile for runsc, setup
// downloads nothing and shows the admin step; a probe that fails says why.
func TestEnsureGVisorShowsTheAppArmorStep(t *testing.T) {
	o, ran := gvisorOptions(t, gvisorRelease(t), true, nil)
	g := ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
	if g.Ready() || g.Upgrade == nil || !strings.Contains(g.Upgrade.Command, "apparmor_parser -r "+ourProfile(o.AppArmorDir)) || strings.Contains(g.Upgrade.Command, " -R ") {
		t.Fatalf("%+v", g)
	}
	if b, err := os.ReadFile(filepath.Join(Dir(o.Home), "gvisor", "agentyard-runsc.apparmor")); err != nil || !strings.Contains(string(b), "userns,") {
		t.Errorf("profile file: %v", err)
	}
	if _, err := os.Stat(gvisorDir(o.Home, GVisorVersion)); err == nil || len(*ran) != 0 {
		t.Error("downloaded or ran runsc anyway")
	}

	o, _ = gvisorOptions(t, gvisorRelease(t), false, errors.New("exit status 128"))
	g = ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
	if g.Ready() || !strings.Contains(g.Why, "permission denied") {
		t.Errorf("failed probe: %+v", g)
	}
}

// gvisorAssetsFor serves a fake gVisor release for a fake machine (arm64),
// whose probe succeeds.
func gvisorAssetsFor(t *testing.T, run func(context.Context, string, ...string) ([]byte, error)) (map[string]asset, func(context.Context, string, ...string) ([]byte, error)) {
	release := gvisorRelease(t)
	srv := serve(t, map[string][]byte{"/gvisor.tar.zstd": release})
	sum := sha256.Sum256(release)
	return map[string]asset{"linux/arm64": {srv.URL + "/gvisor.tar.zstd", hex.EncodeToString(sum[:]), int64(len(release))}},
		func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if strings.HasSuffix(name, "runsc") {
				return nil, nil
			}
			return run(ctx, name, args...)
		}
}

// appArmorFixture is an /etc/apparmor.d: Ubuntu's home tunables,
// agentyard's profile, and others.
func appArmorFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	base := map[string]string{
		"tunables/home":          "@{HOMEDIRS}=/home/\n@{HOME}=@{HOMEDIRS}/*/ /root/\n",
		"tunables/home.d/ubuntu": "# extra homes\n@{HOMEDIRS}+=/srv/homes/\n",
		"agentyard-runsc":        AppArmorProfile,
		"usr.bin.man":            "profile man /usr/bin/man flags=(attach_disconnected) {\n  /usr/bin/man mr,\n}\n",
		"usr.local.bin.runsc":    "profile runsc /usr/local/bin/runsc {\n  userns,\n}\n",
		"unprivileged_userns":    "profile unprivileged_userns {\n  audit deny capability,\n}\n",
	}
	for k, v := range files {
		base[k] = v
	}
	for name, body := range base {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A profile that attaches to agentyard's runsc beside agentyard's own
// (AppArmor then applies neither) is found by its attachment, with the
// tunables' variables, or by an old agentyard name; unrelated, disabled
// and attachment-less profiles aren't.
func TestOtherRunscProfiles(t *testing.T) {
	const runsc = "/home/me/.agentyard/runtime/gvisor/20261214.0/runsc"
	dir := appArmorFixture(t, map[string]string{
		"smolmesh-runsc":     "abi <abi/4.0>,\ninclude <tunables/global>\n\nprofile smolmesh-runsc @{HOME}/**/runtime/gvisor/*/runsc flags=(unconfined) {\n  userns,\n}\n",
		"hand-runsc":         "# by hand\n/home/*/.agentyard/runtime/gvisor/{20261214.0,20250101}/runsc flags=(unconfined) {\n  userns,\n}\n",
		"old-copy":           "profile agentyard-runsc-old /opt/elsewhere/runsc {\n}\n",
		"srv-only":           "profile srv @{HOMEDIRS}/*/x/runsc {\n}\n",
		"gone-runsc":         "profile gone /home/*/**/runsc {\n}\n",
		"disable/gone-runsc": "",
		"unknown-var":        "profile odd @{nosuchvar}/runsc {\n}\n",
	})
	got := otherRunscProfiles(dir, runsc)
	want := []string{filepath.Join(dir, "hand-runsc"), filepath.Join(dir, "old-copy"), filepath.Join(dir, "smolmesh-runsc")}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %v, want %v", got, want)
	}
	// HOMEDIRS gains /srv/homes/ from home.d.
	if got := otherRunscProfiles(dir, "/srv/homes/me/x/runsc"); !slices.Contains(got, filepath.Join(dir, "srv-only")) || slices.Contains(got, filepath.Join(dir, "hand-runsc")) {
		t.Errorf("home.d: %v", got)
	}
	if got := otherRunscProfiles(appArmorFixture(t, nil), runsc); len(got) != 0 {
		t.Errorf("only agentyard's: %v", got)
	}
	if got := otherRunscProfiles(filepath.Join(dir, "missing"), runsc); got != nil {
		t.Errorf("no dir: %v", got)
	}
}

func TestAttachMatches(t *testing.T) {
	vars := map[string][]string{"HOMEDIRS": {"/home/"}, "HOME": {"@{HOMEDIRS}/*/", "/root/"}}
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"@{HOME}/**/runtime/gvisor/*/runsc", "/home/me/.agentyard/runtime/gvisor/1/runsc", true},
		{"@{HOME}/**/runtime/gvisor/*/runsc", "/root/.agentyard/runtime/gvisor/1/runsc", true},
		{"@{HOME}/**/runtime/gvisor/*/runsc", "/tmp/x/runtime/gvisor/1/runsc", false},
		{"@{HOME}/**/runtime/gvisor/*/runsc", "/home/me/.agentyard/runtime/gvisor/1/2/runsc", false},
		{"/home/*/runsc", "/home/me/a/runsc", false},
		{"/home/?e/runsc", "/home/me/runsc", true},
		{"/home/[a-m]e/runsc", "/home/me/runsc", true},
		{"/opt/{a,b{c,d}}/runsc", "/opt/bd/runsc", true},
		{"/opt/a,b/runsc", "/opt/a,b/runsc", true},
		{"/opt/x.y/runsc", "/opt/xzy/runsc", false},
		{"@{missing}/runsc", "/x/runsc", false},
	} {
		if got := attachMatches(c.glob, vars, c.path); got != c.want {
			t.Errorf("%s ~ %s: %v, want %v", c.glob, c.path, got, c.want)
		}
	}
}

// runsc's reason is on its stderr, often after log lines or before an
// empty one: setup shows that line, not the exit status.
func TestRunscError(t *testing.T) {
	for out, want := range map[string]string{
		"Error executing inside namespace: re-executing self: fork/exec /proc/self/exe: permission denied\n\n": "Error executing inside namespace: re-executing self: fork/exec /proc/self/exe: permission denied",
		"W1221 15:04:05.123456  4242 main.go:12] creating container: no such file\n":                           "creating container: no such file",
		"\n  \nexit status 128\n": "",
		"":                        "",
		strings.Repeat("x", 300):  strings.Repeat("x", 199) + "…",
	} {
		if got := runscError(out); got != want {
			t.Errorf("runscError(%.40q) = %q, want %q", out, got, want)
		}
	}
}

// A probe that fails says runsc's own error (from its stderr), and under
// the userns restriction with an older profile for the same runsc, the
// admin step removes that profile before installing agentyard's.
func TestEnsureGVisorNamesTheOtherProfile(t *testing.T) {
	dir := appArmorFixture(t, map[string]string{
		"smolmesh-runsc": "profile smolmesh-runsc @{HOME}/**/runtime/gvisor/*/runsc flags=(unconfined) {\n  userns,\n}\n",
	})
	o, _ := gvisorOptions(t, gvisorRelease(t), true, nil)
	o.AppArmorDir = dir
	o.Home = homeUnder(t, dir)
	o.Run = func(context.Context, string, ...string) ([]byte, error) {
		return nil, &exec.ExitError{Stderr: []byte("Error executing inside namespace: re-executing self: fork/exec /proc/self/exe: permission denied\n")}
	}
	var warned []progress.Event
	g := ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(e progress.Event) {
		if e.Status == progress.Warn {
			warned = append(warned, e)
		}
	}), "setup", progress.OpSetup, nil), true)
	old := filepath.Join(dir, "smolmesh-runsc")
	if g.Ready() || !strings.Contains(g.Why, "fork/exec /proc/self/exe: permission denied") || !strings.Contains(g.Why, old+" is another AppArmor profile") {
		t.Fatalf("why: %q", g.Why)
	}
	want := "sudo apparmor_parser -R " + old + " && sudo rm " + old + " && sudo install -m 644 "
	if g.Upgrade == nil || !strings.HasPrefix(g.Upgrade.Command, want) || !strings.HasSuffix(g.Upgrade.Command, "sudo apparmor_parser -r "+ourProfile(dir)) {
		t.Fatalf("upgrade: %+v", g.Upgrade)
	}
	if len(warned) != 1 || !strings.Contains(warned[0].Msg, g.Upgrade.Command) {
		t.Errorf("warning: %+v", warned)
	}

	// With no profile of agentyard's yet, installing it alone would make
	// two: the step removes the old one first.
	os.Remove(ourProfile(dir))
	o.Home = homeUnder(t, dir)
	g = ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
	if g.Upgrade == nil || !strings.HasPrefix(g.Upgrade.Command, want) {
		t.Fatalf("no profile yet: %+v", g.Upgrade)
	}
}

// agentyard's profile covers a runsc under a home in HOMEDIRS only: a
// home elsewhere (/tmp) isn't covered, so its manifest stands.
func TestOurProfileAttaches(t *testing.T) {
	dir := appArmorFixture(t, nil)
	if !ourProfileAttaches(dir, "/home/me/.agentyard/runtime/gvisor/20261214.0/runsc") {
		t.Error("the user's own home isn't covered")
	}
	if !ourProfileAttaches(dir, "/home/me/ay-tmp/home/runtime/gvisor/20261214.0/runsc") {
		t.Error("a home under the user's isn't covered")
	}
	if ourProfileAttaches(dir, "/tmp/ay/home/runtime/gvisor/20261214.0/runsc") {
		t.Error("a home in /tmp is covered")
	}
	if ourProfileAttaches(filepath.Join(dir, "missing"), "/home/me/.agentyard/runtime/gvisor/20261214.0/runsc") {
		t.Error("no profile, yet covered")
	}
}

// A home outside every home folder (/tmp/x) has no admin step: agentyard's
// profile attaches to a runsc under @{HOME} only, so installing it again
// (the step setup used to show) changed nothing. Setup says so, and
// downloads and runs nothing.
func TestEnsureGVisorHomeOutsideHomeFolders(t *testing.T) {
	for _, installed := range []bool{true, false} {
		dir := appArmorFixture(t, nil)
		if !installed {
			os.Remove(ourProfile(dir))
		}
		o, ran := gvisorOptions(t, gvisorRelease(t), true, nil)
		o.AppArmorDir, o.Home = dir, t.TempDir()
		g := ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
		runsc := filepath.Join(gvisorDir(o.Home, GVisorVersion), "runsc")
		if g.Ready() || g.Upgrade != nil || !strings.Contains(g.Why, runsc+", is outside it") || !strings.Contains(g.Why, "AGENTYARD_HOME under your home folder") {
			t.Fatalf("installed %v: %+v", installed, g)
		}
		if _, err := os.Stat(gvisorDir(o.Home, GVisorVersion)); err == nil || len(*ran) != 0 {
			t.Errorf("installed %v: downloaded or ran runsc anyway", installed)
		}
	}
	// A home under one is covered.
	if dir := appArmorFixture(t, nil); !profileCovers(dir, "/srv/homes/me/x/runtime/gvisor/1/runsc") || profileCovers(dir, "/tmp/ay/runtime/gvisor/1/runsc") {
		t.Error("profileCovers")
	}
}
