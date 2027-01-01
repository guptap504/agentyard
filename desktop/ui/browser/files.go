package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/internal/sys"
)

// saved is an agent's tabs, as its file has them.
type saved struct {
	Agent   string            `json:"agent"`
	Tabs    []savedTab        `json:"tabs"`
	Folders []savedFolder     `json:"folders,omitempty"`
	Icons   map[string][]byte `json:"icons,omitempty"` // PNGs by their hash: many tabs are of one site
	Shown   int               `json:"shown"`           // a tab's place, -1 none
	Hidden  bool              `json:"hidden,omitempty"`
	Width   float32           `json:"width,omitempty"`
}

type savedTab struct {
	URL    string `json:"url"`
	Title  string `json:"title,omitempty"`
	Icon   string `json:"icon,omitempty"`
	Folder int    `json:"folder,omitempty"` // a folder's place, from 1
}

type savedFolder struct {
	Name   string `json:"name"`
	Closed bool   `json:"closed,omitempty"`
}

const (
	maxFile = 32 << 20 // of an agent's file
	maxURL  = 8 << 10  // of a tab's address: a longer one is a page written into its address
	maxIcon = 32 << 10
)

// files are the agents' files, in a folder of the app's own that only the
// user can read. Each is written whole, off the main thread, the newest last.
type files struct {
	dir  string // "" keeps nothing
	mu   sync.Mutex
	done map[string]int // the write each file is at, by its path
}

func openFiles(dir string) *files { return &files{dir: dir, done: map[string]int{}} }

// The names of the files; the prefix keeps an agent called con apart from
// Windows' device.
const prefix, suffix, damaged = "tabs-", ".json", ".damaged"

// file is an agent's: its address, with what a file's name can't have
// written as %XX.
func (f *files) file(agent string) string {
	var b strings.Builder
	for i := range len(agent) {
		if c := agent[i]; c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '@' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return filepath.Join(f.dir, prefix+b.String()+suffix)
}

// read is what an agent's file has; nothing when it has none. One that can't
// be read is put aside, not written over.
func (f *files) read(agent string) saved {
	if v, ok := load(f, f.file(agent), func(v saved) bool { return v.Agent == agent }); ok {
		return v
	}
	return saved{Shown: -1}
}

// history is what the history's file has, of a profile.
func (f *files) history(profile string) savedHistory {
	v, _ := load(f, f.past(profile), func(savedHistory) bool { return true })
	return v
}

func (f *files) past(profile string) string {
	name := "history"
	if profile != "" {
		name += "-" + profile
	}
	return filepath.Join(f.dir, name+suffix)
}

// histories are the profiles that have a history's file, but for the shared one.
func (f *files) histories() []string {
	if f.dir == "" {
		return nil
	}
	list, _ := os.ReadDir(f.dir)
	var out []string
	for _, x := range list {
		name, _ := strings.CutSuffix(strings.TrimSuffix(x.Name(), damaged), suffix)
		if name, ok := strings.CutPrefix(name, "history-"); ok && x.Type().IsRegular() && wire.ProfileOK(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func load[T any](f *files, name string, good func(T) bool) (v T, ok bool) {
	var none T
	if f.dir == "" {
		return none, false
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return none, false
	}
	if info.Size() <= maxFile {
		b, err := sys.ReadAtomic(name)
		if err != nil {
			return none, false
		}
		if json.Unmarshal(b, &v) == nil && good(v) {
			return v, true
		}
	}
	_ = os.Rename(name, name+damaged)
	return none, false
}

// write keeps an agent's tabs, unless a later write (n) was there first.
func (f *files) write(agent string, n int, v saved) error { return f.put(f.file(agent), n, v) }

// remove deletes an agent's file.
func (f *files) remove(agent string, n int) error { return f.put(f.file(agent), n, nil) }

// keep keeps a profile's history. An empty one has no file, nor one put aside.
func (f *files) keep(profile string, n int, v savedHistory) error {
	if len(v.Pages) == 0 {
		if f.dir != "" {
			_ = os.Remove(f.past(profile) + damaged)
		}
		return f.put(f.past(profile), n, nil)
	}
	return f.put(f.past(profile), n, v)
}

// put writes a file, or deletes it if v is nil.
func (f *files) put(name string, n int, v any) error {
	if f.dir == "" {
		return nil
	}
	var b []byte
	if v != nil {
		var err error
		if b, err = json.Marshal(v); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n < f.done[name] {
		return nil
	}
	f.done[name] = n
	if v != nil {
		if _, err := os.Stat(filepath.Dir(f.dir)); errors.Is(err, fs.ErrNotExist) {
			return nil // agentyard's data was deleted, and the app quits
		}
		return sys.WriteAtomic(name, b, 0o600)
	}
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// agents are those that have a file.
func (f *files) agents() []string {
	if f.dir == "" {
		return nil
	}
	list, _ := os.ReadDir(f.dir)
	var out []string
	for _, x := range list {
		name, _ := strings.CutSuffix(x.Name(), suffix)
		name, ok := strings.CutPrefix(name, prefix)
		if !ok || !x.Type().IsRegular() {
			continue
		}
		if agent, err := url.PathUnescape(name); err == nil && filepath.Base(f.file(agent)) == x.Name() {
			out = append(out, agent)
		}
	}
	return out
}
