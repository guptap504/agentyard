package setup

import (
	"cmp"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/versions"
)

// TestITRex installs the real Rex from Superlogical's builds into a temporary
// home (AGENTYARD_IT=1; 20 MB): the built-in one, and what their page says is
// the newest.
func TestITRex(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") == "" {
		t.Skip("AGENTYARD_IT=1")
	}
	o := Options{Home: t.TempDir(), User: t.TempDir(), Apps: []string{},
		LookPath: func(string) (string, error) { return "", os.ErrNotExist }}
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { t.Log(e.Status, e.Step, e.Msg) }), "setup", progress.OpSetup, nil)
	ctx := context.Background()
	o.fill()
	tool, err := ensureRex(ctx, o, rep, true, RexVersion)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Version != RexVersion || tool.Source != "installed by agentyard" {
		t.Errorf("tool %+v", tool)
	}
	r, err := newestRex(ctx, versions.Fetch)
	if err != nil || harness.Older(r.Version, RexVersion) || r.Sums[o.platform()] == "" {
		t.Fatalf("the newest: %+v %v", r, err)
	}
	if r.Version == RexVersion && r.Commit != RexCommit {
		t.Errorf("Rex %s is commit %s, not %s", r.Version, r.Commit, RexCommit)
	}
	harness.Know(Rex, r)
	if _, err := InstallRex(ctx, o, rep, r.Version); err != nil {
		t.Error(err)
	}
}

// TestITBrowser finds CEF's newest build and installs the built-in one into a
// temporary home. AGENTYARD_BROWSER_TAR is a copy of that one's download for
// this machine: only without it is it fetched (AGENTYARD_IT=1). It stays in
// AGENTYARD_BROWSER_HOME, for the checks that need an engine.
func TestITBrowser(t *testing.T) {
	tar := os.Getenv("AGENTYARD_BROWSER_TAR")
	o := Options{Home: cmp.Or(os.Getenv("AGENTYARD_BROWSER_HOME"), t.TempDir()), User: t.TempDir()}
	if o.fill(); os.Getenv("AGENTYARD_IT") == "" && tar == "" || browserPlatforms[o.platform()] == "" {
		t.Skip("AGENTYARD_IT=1, or AGENTYARD_BROWSER_TAR, on a computer that has the browser")
	}
	r, err := NewestBrowser(t.Context(), versions.Fetch)
	if err != nil || harness.Older(r.Version, BrowserVersion) {
		t.Fatalf("the newest: %+v %v", r, err)
	}
	if r.Version == BrowserVersion && (r.Build != browserBuild || r.Sums[o.platform()] != browserSums[o.platform()]) {
		t.Errorf("the built-in one is published as %+v", r)
	}
	if tar != "" {
		o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			f, err := os.Open(tar)
			return &http.Response{StatusCode: http.StatusOK, Body: f, ContentLength: -1}, err
		})}
	}
	start := time.Now()
	dir, err := InstallBrowser(t.Context(), o, nil, BrowserVersion)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s in %s; the newest is %s", BrowserVersion, time.Since(start).Round(time.Millisecond), r.Version)
	engine := []string{"Chromium Embedded Framework", "Libraries", "Resources/Info.plist"}
	switch o.GOOS {
	case "windows":
		engine = []string{"bootstrap.exe", "libcef.dll", "icudtl.dat", "resources.pak", "locales/en-US.pak"}
	case "linux":
		engine = []string{"libcef.so", "icudtl.dat", "resources.pak", "locales/en-US.pak"}
	}
	for _, f := range engine {
		if _, err := os.Stat(filepath.Join(dir, browsercheck.Framework, f)); err != nil {
			t.Error(err)
		}
	}
	for _, f := range []string{"LICENSE.txt", "CREDITS.html"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}
}

// TestITAdBlocker installs the real ad blocker, the built-in one and the
// newest, where TestITBrowser does the browser.
func TestITAdBlocker(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") == "" || !BrowserSupported() {
		t.Skip("AGENTYARD_IT=1, on a computer that has the browser")
	}
	o := Options{Home: cmp.Or(os.Getenv("AGENTYARD_BROWSER_HOME"), t.TempDir()), User: t.TempDir()}
	r, err := newestAdBlocker(t.Context(), versions.Fetch)
	if err != nil || harness.Older(r.Version, AdBlockerVersion) {
		t.Fatalf("the newest: %+v %v", r, err)
	}
	harness.Know(AdBlocker, r)
	for _, v := range []string{AdBlockerVersion, r.Version} {
		dir, err := InstallAdBlocker(t.Context(), o, nil, v)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(dir)
	}
}
