package daemon

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

// checkAdBlocker is guest check for one, which browser tries.
func checkAdBlocker(dir, browser string) {
	b, err := os.ReadFile(filepath.Join(dir, "how"))
	res := versions.Result{}
	if _, no := os.Stat(browser); err != nil || no != nil || string(b) != "works" {
		res.Failed, res.Why = "it blocks an ad", fmt.Sprintf("%s, %v, %v", b, err, no)
	}
	_ = json.NewEncoder(os.Stdout).Encode(res)
}

// adBlockerZip is a version's file.
func adBlockerZip(how string) []byte {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range [][2]string{{"manifest.json", `{"name":"x"}`}, {"how", how}} {
		w, _ := z.CreateHeader(&zip.FileHeader{Name: f[0]})
		_, _ = w.Write([]byte(f[1]))
	}
	_ = z.Close()
	return out.Bytes()
}

// adBlockerPage is what GitHub says of its newest release.
func adBlockerPage(version string, file []byte) []byte {
	return fmt.Appendf(nil, `{"tag_name":%q,"assets":[{"name":"uBOLite_%s.chromium.zip","digest":"sha256:%x"}]}`, version, version, sha256.Sum256(file))
}

// adBlocker is the part of TestInstallBrowser about it, once the browser is
// here.
func adBlocker(t *testing.T, ctx context.Context, d *Daemon, server *cef, home string) {
	defer func() {
		harness.Use(setup.AdBlocker, "")
		harness.Avoid(setup.AdBlocker, "")
		harness.Keep(setup.AdBlocker, false)
	}()
	p := control.VersionsParams{Harness: setup.AdBlocker}
	find := func(all []versions.Status) *versions.Status {
		if i := slices.IndexFunc(all, func(s versions.Status) bool { return s.Harness == setup.AdBlocker }); i >= 0 {
			return &all[i]
		}
		return nil
	}
	here := func(want string) {
		t.Helper()
		waitUntil(t, "ad blocker "+want, 20*time.Second, func() bool { _, v, _ := setup.AdBlockerInstalled(home); return v == want })
	}
	if s := find(d.available()); s == nil || s.State != versions.Absent || find(d.HarnessStatus()) != nil {
		t.Errorf("before it's installed: %+v; here: %+v", s, find(d.HarnessStatus()))
	}
	server.set(func() { server.ads, server.adsAre = "3000.1.1", "broken" })
	if err := d.InstallVersion(ctx, p); err == nil {
		t.Error("one that blocks nothing was installed")
	}
	here("")
	server.set(func() { server.ads, server.adsAre = "3000.1.2", "works" })
	if err := d.InstallVersion(ctx, p); err != nil {
		t.Fatal(err)
	}
	here("3000.1.2")
	if s := find(d.HarnessStatus()); s == nil || !s.Removable || s.Version != "3000.1.2" {
		t.Errorf("installed: %+v", s)
	}
	if s := find(notTheirs(control.MachineInfo{Versions: d.HarnessStatus()}).Versions); s == nil || s.Removable {
		t.Errorf("another host sees %+v", s)
	}
	// A newer one by itself; one that blocks nothing isn't used.
	server.set(func() { server.ads = "3000.1.3" })
	if err := d.CheckVersions(ctx, p); err != nil {
		t.Fatal(err)
	}
	here("3000.1.3")
	server.set(func() { server.ads, server.adsAre = "3000.1.4", "broken" })
	_ = d.CheckVersions(ctx, p)
	waitUntil(t, "the broken one to be tried", 20*time.Second, func() bool {
		s := find(d.HarnessStatus())
		return s != nil && strings.Contains(fmt.Sprintf("%+v", *s), "3000.1.4") && s.Doing == ""
	})
	here("3000.1.3")
	waitUntil(t, "it to be removed", 20*time.Second, func() bool { return d.RemoveVersion(ctx, p) == nil })
	here("")
}
