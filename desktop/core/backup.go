package core

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/guptap504/agentyard/internal/backup"
)

// The user's settings in one file (internal/backup): what the command line
// puts in it, and the app's own choices beside that.

type (
	Backup     = backup.Backup
	ImportPlan = backup.Plan
	Imported   = backup.Done
)

// NotInBackup is what a backup doesn't have, and BackupName its file's name.
const NotInBackup = backup.NotIn

var BackupName = backup.Name

// carried are the choices of prefs.json that go in a backup. The others are
// where the user was, on this computer: stay.
var (
	carried = []string{"theme", "sidebar", "sidebar-width", "terminal-dark", "terminal-size", "launcher", "keep-awake", "keep-awake-lid",
		"diff-unified", "diff-wrap", "editor-minimap", "editor-wrap", "editor-side", "editor-side-hidden"}
	// joined are kept by agent: what this computer has stays, and the others of
	// the backup come to it.
	joined = []string{"own-browser"}
	stay   = []string{"last-agent", "panes", "own-login", lastVersion}
)

// appChoices is the backup's app.json.
type appChoices struct {
	Prefs   map[string]json.RawMessage `json:"prefs"`
	Updates *struct {
		Check    bool `json:"check"`
		Download bool `json:"download"`
	} `json:"updates,omitempty"`
}

func (c *Core) appChoices() (json.RawMessage, error) {
	v := appChoices{Prefs: map[string]json.RawMessage{}}
	c.prefs.mu.Lock()
	for _, k := range slices.Concat(carried, joined) {
		if b, ok := c.prefs.values[k]; ok {
			v.Prefs[k] = b
		}
	}
	c.prefs.mu.Unlock()
	check, download := c.sys.AutoUpdate()
	v.Updates = &struct {
		Check    bool `json:"check"`
		Download bool `json:"download"`
	}{check, download}
	return json.MarshalIndent(v, "", "  ")
}

// takeChoices puts a backup's in place of the app's, if it has any, and says
// so with PrefsChanged. A value of another kind than its key's is as none
// (Pref).
func (c *Core) takeChoices(raw json.RawMessage) {
	var v appChoices
	if raw == nil || json.Unmarshal(raw, &v) != nil {
		return
	}
	c.prefs.mu.Lock()
	for _, k := range carried {
		if b, ok := v.Prefs[k]; ok {
			c.prefs.values[k] = b
		} else {
			delete(c.prefs.values, k)
		}
	}
	for _, k := range joined {
		var all, own map[string]json.RawMessage
		if json.Unmarshal(v.Prefs[k], &all) != nil || all == nil {
			continue
		}
		if json.Unmarshal(c.prefs.values[k], &own) == nil {
			maps.Copy(all, own)
		}
		if b, err := json.Marshal(all); err == nil {
			c.prefs.values[k] = b
		}
	}
	c.prefs.mu.Unlock()
	if c.prefs.file != "" {
		c.prefs.save()
	}
	c.SetKeepAwake(Pref(c, "keep-awake", AwakeOff))
	c.SetKeepAwakeClosed(Pref(c, "keep-awake-lid", false))
	if u := v.Updates; u != nil {
		c.SetAutoUpdate(u.Check, u.Download)
	}
	c.emit(PrefsChanged{})
}

// SaveBackup writes the settings to path, and says what of mesh.yaml isn't in
// it, as it is or may be a secret.
func (c *Core) SaveBackup(path string) (left []string, err error) {
	app, err := c.appChoices()
	if err != nil {
		return nil, err
	}
	b, err := c.b.Backup(app)
	if err != nil {
		return nil, err
	}
	for _, l := range b.LeftOut {
		left = append(left, l.String())
	}
	return left, b.Save(path)
}

// OpenBackup reads the file at path, checks all of it, and says what
// importing it would do. It changes nothing.
func (c *Core) OpenBackup(path string) (*Backup, ImportPlan, error) {
	b, err := backup.Open(path)
	if err != nil {
		return nil, ImportPlan{}, err
	}
	p, err := c.b.ImportPlan(c.ctx, b)
	return b, p, err
}

// ImportBackup puts b in place of the settings here; takeID when this
// computer takes the place of the one it's from. in says that it's done, also
// with an error: then the daemon didn't take all of it up.
func (c *Core) ImportBackup(b *Backup, takeID bool) (done Imported, in bool, err error) {
	defer c.forceRefresh()
	app, err := c.appChoices()
	if err != nil {
		return done, false, err
	}
	done, err = c.b.Import(c.ctx, b, takeID, app)
	if in = err == nil || done != (Imported{}); in {
		c.takeChoices(b.App())
	}
	return done, in, err
}
