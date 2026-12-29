package main

import (
	"encoding/xml"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Each release's Store version is higher than the one before, and one the
// Store takes.
func TestStoreVersion(t *testing.T) {
	last := [4]int{}
	for _, v := range []string{"0.0.0", "0.9.8", "0.9.10", "0.10.0", "1.0.0", "1.0.1", "2.0.0"} {
		s, err := storeVersion(v)
		if err != nil {
			t.Fatal(err)
		}
		var n [4]int
		for i, p := range strings.Split(s, ".") {
			n[i], _ = strconv.Atoi(p)
		}
		higher := false
		for i := range n {
			if n[i] != last[i] {
				higher = n[i] > last[i]
				break
			}
		}
		if !higher || n[0] == 0 || n[3] != 0 || strings.Count(s, ".") != 3 {
			t.Errorf("%s is %s, after %v", v, s, last)
		}
		last = n
	}
	for _, v := range []string{"0.9.0-rc.1", "0.0.0-dryrun", "20261219-dev", "", "0.65536.0"} {
		if s, err := storeVersion(v); err == nil {
			t.Errorf("%q is %s", v, s)
		}
	}
}

func TestLayOut(t *testing.T) {
	t.Chdir("..") // as `go run ./packaging` has it
	app, out := t.TempDir(), filepath.Join(t.TempDir(), "store")
	for _, f := range []string{"agentyard-gui.exe", "agentyard.exe", "linux-amd64/agentyard", ".mygo-files", "agentyard-setup-0.9.8-amd64.exe"} {
		p := filepath.Join(app, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // over an earlier one too
		if err := layOut(app, out, "1.9.8.0"); err != nil {
			t.Fatal(err)
		}
	}
	for f, want := range map[string]bool{"agentyard.exe": true, "linux-amd64/agentyard": true, ".mygo-files": false, "agentyard-setup-0.9.8-amd64.exe": false} {
		if _, err := os.Stat(filepath.Join(out, f)); (err == nil) != want {
			t.Errorf("%s: %v", f, err)
		}
	}
	b, err := os.ReadFile(filepath.Join(out, "AppxManifest.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Identity struct {
			Name, Publisher, Version string `xml:",attr"`
		}
		Applications struct {
			Application []struct {
				Executable     string `xml:",attr"`
				VisualElements struct {
					Square150x150Logo string `xml:",attr"`
					Square44x44Logo   string `xml:",attr"`
				}
			}
		}
	}
	if err := xml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.Identity.Version != "1.9.8.0" || m.Identity.Name != "PrashantGupta.agentyard" || !strings.HasPrefix(m.Identity.Publisher, "CN=") || len(m.Applications.Application) != 2 {
		t.Errorf("%+v", m)
	}
	for _, a := range m.Applications.Application {
		if _, err := os.Stat(filepath.Join(out, a.Executable)); err != nil {
			t.Error(err)
		}
		for _, l := range []string{a.VisualElements.Square150x150Logo, a.VisualElements.Square44x44Logo} {
			l = strings.TrimSuffix(strings.ReplaceAll(l, `\`, "/"), ".png") + ".scale-200.png"
			f, err := os.Open(filepath.Join(out, l))
			if err != nil {
				t.Error(err)
				continue
			}
			c, err := png.DecodeConfig(f)
			f.Close()
			if err != nil || c.Width != c.Height || c.Width != 300 && c.Width != 88 {
				t.Errorf("%s: %+v, %v", l, c, err)
			}
		}
	}
	// Never in place of a folder that's something else.
	if err := layOut(app, app, "1.9.8.0"); err == nil {
		t.Error("replaced another folder")
	}
}
