package setup

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// The newest release is the last of the bucket's dated folders, over all its
// pages, with both platforms' SHA-512s.
func TestNewestGVisor(t *testing.T) {
	sum := strings.Repeat("ab", 64)
	first := gvisorList + "&startOffset=releases/release/20261229"
	pages := map[string]string{
		first: `{"prefixes":["releases/release/20261229.0/","releases/release/20261229/","releases/release/20261230.9/"],"nextPageToken":"Cg=="}`,
		first + "&pageToken=Cg==": `{"prefixes":["releases/release/20261230.10/","releases/release/20261230/","releases/release/20261299/",
			"releases/release/containerd-shim-runsc-v1/","releases/release/latest/","releases/release/../20270101.0/"]}`,
		gvisorURL("20261230.10", "linux/amd64") + ".sha512": sum + "  gvisor.tar.zstd\n",
		gvisorURL("20261230.10", "linux/arm64") + ".sha512": sum + "  gvisor.tar.zstd\n",
	}
	get := func(_ context.Context, url string) ([]byte, error) {
		if b, ok := pages[url]; ok {
			return []byte(b), nil
		}
		return nil, errors.New("asked for " + url)
	}
	r, err := newestGVisor(t.Context(), get)
	if err != nil || r.Version != "20261230.10" || r.Sums["linux/amd64"] != sum || r.Sums["linux/arm64"] != sum {
		t.Errorf("%+v %v", r, err)
	}
	pages[gvisorURL("20261230.10", "linux/arm64")+".sha512"] = "<Error>"
	if r, err := newestGVisor(t.Context(), get); err == nil {
		t.Errorf("no checksum: %+v", r)
	}
	delete(pages, gvisorURL("20261230.10", "linux/amd64")+".sha512")
	if r, err := newestGVisor(t.Context(), get); err == nil {
		t.Errorf("half of it is there: %+v", r)
	}
	for _, bad := range []string{`x`, `{}`, `{"prefixes":["releases/release/latest/"]}`} {
		pages[first] = bad
		if r, err := newestGVisor(t.Context(), get); err == nil {
			t.Errorf("%s: %+v", bad, r)
		}
	}
}

// A new gVisor comes beside the one in use, by its SHA-512; new sandboxes
// start with it once it's the one in use, and with the one before again
// after that, with no download. What nothing needs goes.
func TestGVisorBesideTheOneInUse(t *testing.T) {
	release := gvisorRelease(t)
	o, _ := gvisorOptions(t, release, false, nil)
	sum := sha512.Sum512(release)
	pinned := o.GVisorAssets["linux/amd64"].URL
	o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == gvisorURL("20261299.1", "linux/amd64") {
			r, _ = http.NewRequestWithContext(r.Context(), r.Method, pinned, nil)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	rep := progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil)
	know := func(s string) {
		harness.Know(spec.GVisorTool, harness.Release{Version: "20261299.1", Sums: map[string]string{"linux/amd64": s}})
	}
	t.Cleanup(func() {
		harness.Use(spec.GVisorTool, "")
		harness.Know(spec.GVisorTool, harness.Release{Version: "20261299.1"})
	})

	g := ensureGVisor(t.Context(), o, rep, true)
	if !g.Ready() {
		t.Fatal(g.Why)
	}
	was := g.Runsc
	if _, err := InstallGVisor(t.Context(), o, rep, "20261299.1"); err == nil {
		t.Error("installed one that nobody named")
	}
	know(strings.Repeat("0", 128))
	if _, err := InstallGVisor(t.Context(), o, rep, "20261299.1"); err == nil || !strings.Contains(err.Error(), "SHA-512") {
		t.Errorf("another file: %v", err)
	}
	know(hex.EncodeToString(sum[:]))
	bin, err := InstallGVisor(t.Context(), o, rep, "20261299.1")
	if err != nil || bin != filepath.Join(gvisorDir(o.Home, "20261299.1"), "runsc") || g.Env().Bin() != was {
		t.Fatalf("installed %q (%v), new ones start with %s", bin, err, g.Env().Bin())
	}
	harness.Use(spec.GVisorTool, "20261299.1")
	if g.Env().Bin() != bin || g.Env().VersionOf("x") != "20261299.1" {
		t.Errorf("in use, and new ones start with %s", g.Env().Bin())
	}
	// A setup that runs again keeps to it.
	if again := ensureGVisor(t.Context(), o, rep, true); again.Runsc != bin || again.Version != "20261299.1" {
		t.Errorf("set up again: %+v", again)
	}

	old, other := gvisorDir(o.Home, "20250101"), filepath.Join(Dir(o.Home), "gvisor", "state")
	for _, d := range []string{old, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	RemoveGVisor(t.Context(), o, []string{"20261299.1", GVisorVersion})
	for p, want := range map[string]bool{old: false, other: true, bin: true, was: true} {
		if fileExists(p) != want {
			t.Errorf("%s: there %v, want %v", p, !want, want)
		}
	}
	// The user may choose one that was removed: a start gets it again, and
	// without the network goes on with the last that ran, else setup's.
	os.RemoveAll(filepath.Dir(bin))
	last := filepath.Join(gvisorDir(o.Home, "20261288.0"), "runsc")
	os.MkdirAll(filepath.Dir(last), 0o755)
	os.WriteFile(last, nil, 0o755)
	if err := g.Env().Started("x", last, 1<<30); err != nil {
		t.Fatal(err)
	}
	last, _ = filepath.EvalSymlinks(last)
	if err := o.record(func(m *Manifest) { m.GVisor = g }); err != nil {
		t.Fatal(err)
	}
	RemoveGVisor(t.Context(), o, nil)
	if got := g.Env().Bin(); got != last {
		t.Errorf("new ones start with %s, not the last that ran, %s", got, last)
	}
	os.RemoveAll(filepath.Dir(last))
	web := o.HTTP
	o.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	if err := EnsureGVisor(t.Context(), o, rep); err != nil || g.Env().Bin() != was || g.Env().VersionOf("x") != GVisorVersion {
		t.Errorf("offline (%v), new ones start with %s", err, g.Env().Bin())
	}
	o.HTTP = web
	if err := EnsureGVisor(t.Context(), o, rep); err != nil || g.Env().Bin() != bin {
		t.Errorf("chosen again (%v), new ones start with %s", err, g.Env().Bin())
	}
}

// A running sandbox keeps the gVisor that started it; one that ended, or
// whose number is another program's now, gets the one in use.
func TestSandboxKeepsItsGVisor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("gVisor runs only on Linux")
	}
	self, err := os.Readlink("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mine := filepath.Join(filepath.Dir(self), "runsc") // beside this program, as gVisor's are
	for _, f := range []string{mine, filepath.Join(dir, "2", "runsc")} {
		os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	defer os.Remove(mine)
	g := &spec.GVisorEnv{Runsc: filepath.Join(dir, "2", "runsc"), Root: filepath.Join(dir, "state")}
	if err := g.Started("a", mine, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if err := g.Started("ended", mine, 1<<30); err != nil {
		t.Fatal(err)
	}
	if err := g.Started("reused", mine, 1); err != nil {
		t.Fatal(err)
	}
	// One that an older agentyard started says nothing of a version.
	os.MkdirAll(g.Root, 0o700)
	os.WriteFile(filepath.Join(g.Root, "older_sandbox:older.state"), nil, 0o600)
	if v := g.VersionOf("older"); v != "" {
		t.Errorf("it runs under %s", v)
	}
	for name, want := range map[string]string{"a": mine, "ended": g.Runsc, "reused": g.Runsc, "none": g.Runsc} {
		if got := g.BinOf(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
