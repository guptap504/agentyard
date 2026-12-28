package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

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
	done map[string]int // the write each file is at
}

func openFiles(dir string) *files {
	f := &files{done: map[string]int{}}
	if dir != "" {
		f.dir = filepath.Join(dir, "browser")
	}
	return f
}

// The names of the files; the prefix keeps an agent called con apart from
// Windows' device.
const prefix, suffix = "tabs-", ".json"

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
	none := saved{Shown: -1}
	if f.dir == "" {
		return none
	}
	name := f.file(agent)
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return none
	}
	var v saved
	if info.Size() <= maxFile {
		b, err := sys.ReadAtomic(name)
		if err != nil {
			return none
		}
		if json.Unmarshal(b, &v) == nil && v.Agent == agent {
			return v
		}
	}
	_ = os.Rename(name, name+".damaged")
	return none
}

// write keeps an agent's tabs, unless a later write (n) was there first.
func (f *files) write(agent string, n int, v saved) error {
	if f.dir == "" {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return f.put(agent, n, func(name string) error { return sys.WriteAtomic(name, b, 0o600) })
}

// remove deletes an agent's file.
func (f *files) remove(agent string, n int) error {
	if f.dir == "" {
		return nil
	}
	return f.put(agent, n, func(name string) error {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

func (f *files) put(agent string, n int, fn func(name string) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n < f.done[agent] {
		return nil
	}
	f.done[agent] = n
	return fn(f.file(agent))
}

// agents are those that have a file.
func (f *files) agents() []string {
	if f.dir == "" {
		return nil
	}
	list, _ := os.ReadDir(f.dir)
	var out []string
	for _, x := range list {
		name, ok := strings.CutSuffix(x.Name(), suffix)
		if name, ok = strings.CutPrefix(name, prefix); !ok || !x.Type().IsRegular() {
			continue
		}
		if agent, err := url.PathUnescape(name); err == nil && filepath.Base(f.file(agent)) == x.Name() {
			out = append(out, agent)
		}
	}
	return out
}
