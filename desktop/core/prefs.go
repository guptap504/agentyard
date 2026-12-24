package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The app's own choices (the theme, whether the sidebar shows…) are one JSON
// file, prefs.json, in the app's user data, by key. Pref and SetPref answer
// from memory and write in the background, so the UI may call them.

type prefs struct {
	mu     sync.Mutex
	file   string // "": in memory only
	values map[string]json.RawMessage
	write  sync.Mutex
}

func (p *prefs) open(dir string) {
	p.values = map[string]json.RawMessage{}
	if dir == "" {
		return
	}
	p.file = filepath.Join(dir, "prefs.json")
	if b, err := os.ReadFile(p.file); err == nil {
		if json.Unmarshal(b, &p.values) != nil || p.values == nil {
			p.values = map[string]json.RawMessage{}
		}
	}
}

func (p *prefs) save() {
	p.write.Lock() // one at a time, each with the newest values
	defer p.write.Unlock()
	p.mu.Lock()
	b, err := json.MarshalIndent(p.values, "", "  ")
	p.mu.Unlock()
	if err != nil || os.MkdirAll(filepath.Dir(p.file), 0o700) != nil {
		return
	}
	tmp := p.file + ".new"
	if os.WriteFile(tmp, append(b, '\n'), 0o600) == nil {
		_ = os.Rename(tmp, p.file)
	}
}

// Pref is the choice kept under key, or def.
func Pref[T any](c *Core, key string, def T) T {
	c.prefs.mu.Lock()
	defer c.prefs.mu.Unlock()
	b, ok := c.prefs.values[key]
	if !ok {
		return def
	}
	var v T
	if json.Unmarshal(b, &v) != nil {
		return def
	}
	return v
}

// SetPref keeps a choice for the next start.
func SetPref[T any](c *Core, key string, v T) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.prefs.mu.Lock()
	same := string(c.prefs.values[key]) == string(b)
	c.prefs.values[key] = b
	c.prefs.mu.Unlock()
	if !same && c.prefs.file != "" {
		c.prefs.save() // at once: the app may quit next
	}
}

// Theme is the look the user chose: "system", "light" or "dark".
func (c *Core) Theme() string {
	if t := Pref(c, "theme", ""); validTheme(t) {
		return t
	}
	// The earlier desktop app's choice.
	if d, err := os.UserCacheDir(); err == nil && c.prefs.file != "" {
		if b, err := os.ReadFile(filepath.Join(d, "agentyard", "theme")); err == nil && validTheme(strings.TrimSpace(string(b))) {
			return strings.TrimSpace(string(b))
		}
	}
	return "system"
}

func (c *Core) SetTheme(t string) {
	if validTheme(t) {
		SetPref(c, "theme", t)
	}
}

func validTheme(t string) bool { return t == "system" || t == "light" || t == "dark" }
