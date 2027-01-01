package uitest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// settingsIn has the daemon's settings in files of an agentyard home.
func settingsIn(t *testing.T, r *Rig, mesh, id string) (home string) {
	t.Helper()
	dir := t.TempDir()
	home = filepath.Join(dir, ".agentyard")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"mesh.yaml": mesh, "id": id + "\n"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.Daemon.Update(func(m *coretest.Mesh) { m.Dir = dir })
	return home
}

const oldMesh = `hosts:
  devbox: { url: ssh://me@devbox, home: ~/.agentyard-abc123 }
projects:
  web: { path: ~/code/web, mcp: { db: { command: [db], env: { KEY: S3CR3T } } } }
  infra@devbox: {}
`

// saved is a backup that the app made of oldMesh.
func saved(t *testing.T) string {
	t.Helper()
	r := New(t)
	settingsIn(t, r, oldMesh, "abc123")
	r.Core.SetTheme("dark")
	r.Sys.Save = filepath.Join(t.TempDir(), "mine.zip")
	r.Press(keys.Settings)
	r.Has("Backup", "SSH keys")
	r.ScrollTo("Back up settings…")
	r.Click("Back up settings…")
	r.Until("the file", func() bool { return r.HasText("Settings backed up") })
	r.Has("web: mcp.db.env.KEY")
	r.Shots("backup-saved")
	r.Click("Show")
	if got := r.Sys.Revealed(); len(got) != 1 || got[0] != r.Sys.Save {
		t.Errorf("revealed %q", got)
	}
	return r.Sys.Save
}

func (r *Rig) pickBackup(path string) {
	r.T.Helper()
	r.Sys.Files = []string{path}
	r.App.ShowSettings()
	r.Settle()
	r.ScrollTo("Import settings…")
	r.Click("Import settings…")
	r.Until("the question", func() bool { return r.HasText("Import settings?") })
	r.Settle()
}

func TestImportSettings(t *testing.T) {
	path := saved(t)
	r := New(t)
	home := settingsIn(t, r, "hosts:\n  gpu: { url: ssh://me@gpu }\nprojects:\n  mine: { path: ~/mine }\n", "zzz999")
	r.pickBackup(path)
	r.Has("From old-mac", "infra@devbox", "~/code/web isn't on this computer", "mine, gpu. Their folders, history and sandboxes stay.",
		"Running now", "web: mcp.db.env.KEY", "Is old-mac still in use?", "Yes, both are in use", "Import only a file that you made yourself")
	r.Shots("import-settings")
	r.Click("Cancel")
	r.Settle()
	r.Hasnt("Import settings?")
	if b, _ := os.ReadFile(filepath.Join(home, "mesh.yaml")); !strings.Contains(string(b), "mine") {
		t.Errorf("Cancel changed mesh.yaml: %s", b)
	}

	// Its own id by default, as a machine knows it.
	r.pickBackup(path)
	r.Click("Import")
	r.Until("the end", func() bool { return r.HasText("Settings imported") })
	r.Called("Import false")
	r.Has("To give again: web: mcp.db.env.KEY")
	r.Hasnt("Import settings?")
	if r.App.Theme.Peek() != "dark" {
		t.Error("the theme isn't the backup's")
	}
	if b, _ := os.ReadFile(filepath.Join(home, "mesh.yaml")); !strings.Contains(string(b), "devbox") {
		t.Errorf("mesh.yaml is %s", b)
	}
	r.Click("Show")
	if got := r.Sys.Revealed(); len(got) != 1 || !strings.HasPrefix(got[0], filepath.Join(home, "replaced")) {
		t.Errorf("revealed %q", got)
	}

	// The other choice.
	r.pickBackup(path)
	r.Click("No, this computer takes its place")
	r.Click("Import")
	r.Until("the end", func() bool { return r.Daemon.Called("Import true") && r.App.ImportSettings.Peek() == nil })
	if b, _ := os.ReadFile(filepath.Join(home, "id")); string(b) != "abc123\n" {
		t.Errorf("the id is %s", b)
	}
	// Now it's the same computer: nothing to choose.
	r.pickBackup(path)
	r.Hasnt("still in use?")
}

// One that fails says why and stays open; nothing of the app's changes.
func TestImportSettingsFails(t *testing.T) {
	path := saved(t)
	r := New(t)
	settingsIn(t, r, "version: 1\n", "zzz999")
	r.Daemon.Fail("Import", errors.New("nothing was imported: the disk is full"))
	r.pickBackup(path)
	r.Click("Import")
	r.Until("the reason", func() bool { return r.HasText("the disk is full") })
	r.Has("Import settings?")
	if r.App.Theme.Peek() == "dark" {
		t.Error("the theme changed")
	}
	r.Click("Cancel")

	bad := filepath.Join(t.TempDir(), "photo.zip")
	if err := os.WriteFile(bad, []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Sys.Files = []string{bad}
	r.App.ShowSettings()
	r.Settle()
	r.ScrollTo("Import settings…")
	r.Click("Import settings…")
	r.Until("the reason", func() bool { return r.HasText("photo.zip can't be imported") })
	r.Hasnt("Import settings?")
}

// A cancelled picker does nothing, and a backup that fails says why.
func TestBackupCancelledOrFailed(t *testing.T) {
	r := New(t)
	r.Press(keys.Settings)
	r.ScrollTo("Back up settings…")
	r.Click("Back up settings…")
	r.ScrollTo("Import settings…")
	r.Click("Import settings…")
	r.Settle()
	if r.Daemon.Called("Backup") || r.App.View.Peek().Kind != app.General || r.App.ImportSettings.Peek() != nil {
		t.Error("a cancelled picker did something")
	}
	r.Sys.Save = filepath.Join(t.TempDir(), "x.zip")
	r.ScrollTo("Back up settings…")
	r.Click("Back up settings…")
	r.Until("the reason", func() bool { return r.HasText("mesh.yaml can't be read") })
	if _, err := os.Stat(r.Sys.Save); err == nil {
		t.Error("it wrote a file")
	}
}

// The first screen of a new computer has it too.
func TestImportOnTheFirstScreen(t *testing.T) {
	path := saved(t)
	m := coretest.Sample()
	m.Snap.Cards, m.Snap.Tasks = nil, nil
	r := New(t, Options{Mesh: m})
	settingsIn(t, r, "version: 1\n", "zzz999")
	r.Sys.Files = []string{path}
	r.Shots("first-screen")
	r.ScrollTo("Import settings…")
	r.Click("Import settings…")
	r.Until("the question", func() bool { return r.HasText("Import settings?") })
	r.Click("Import")
	r.Until("the end", func() bool { return r.Daemon.Called("Import true") && r.App.ImportSettings.Peek() == nil })
	if r.Core.Theme() != "dark" {
		t.Error("the theme isn't the backup's")
	}
}
