// Package plugins is where the coding agents' plugins (internal/harness/
// luaharness) come from, and which of each this machine uses. They're made in
// a repository of their own (Repo), whose CI checks them and publishes the
// list of them (Publish); agentyard comes with a copy (internal/harness/
// scripts), and keeps those it got since under its home (store.go).
// internal/versions looks for newer ones, tries them and chooses.
package plugins

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/pluginindex"
)

const (
	// Repo is where they're made, and Index the list its CI makes of them.
	Repo  = "https://github.com/guptap504/agentyard-harnesses"
	Index = "https://raw.githubusercontent.com/guptap504/agentyard-harnesses/published/" + pluginindex.Name

	// EnvFrom is another address of the list, or a folder: one's own clone of
	// the repository, to work on a plugin. Nothing is got from elsewhere then,
	// whichever repositories the user chose (pluginindex.Repos).
	EnvFrom = "AGENTYARD_HARNESSES"
)

const (
	maxFile  = 1 << 20
	maxFiles = 32
)

// Source is where plugins are got from: the address of a list, or a clone of
// the repository.
type Source struct {
	At     string
	Repo   string       // the repository, as the user gave it ("": agentyard's own)
	Client *http.Client // nil: a plain one
}

// From are the sources in use, in their order: what's in several is the first
// one's. fixed says that EnvFrom names it.
func From() (all []Source, fixed bool) {
	if at := strings.TrimSpace(os.Getenv(EnvFrom)); at != "" {
		if at == Index {
			return []Source{{At: at}}, true
		}
		return []Source{{At: at, Repo: at}}, true
	}
	for _, at := range pluginindex.Sources(base(), pluginindex.Harness, Repo) {
		if at == Repo {
			all = append(all, Source{At: Index})
		} else {
			all = append(all, Source{At: pluginindex.ListOf(at), Repo: at})
		}
	}
	return all, false
}

// Local reports whether it's a folder.
func (s Source) Local() bool { return filepath.IsAbs(s.At) }

func (s Source) client() *http.Client {
	if s.Client == nil {
		return http.DefaultClient
	}
	return s.Client
}

// List is what's there. One that's in it wrongly is left out, and broken says
// so. In a folder each is one's own work: it isn't checked until it's got.
func (s Source) List(ctx context.Context) (list []pluginindex.Plugin, broken []string, err error) {
	if s.Local() {
		all, broken, err := readFolder(s.At)
		for _, f := range all {
			list = append(list, f.entry)
		}
		return list, broken, err
	}
	b, err := pluginindex.Get(ctx, base(), s.client(), s.At, "", pluginindex.Most)
	if err != nil {
		return nil, nil, err
	}
	return pluginindex.Read(b, pluginindex.Harness, "coding agents", luaharness.API)
}

// ErrNewer is a plugin that needs more of agentyard than there is here.
var ErrNewer = errors.New("it needs a newer agentyard")

// Files gets those of one of List's, each as the list says it is.
func (s Source) Files(ctx context.Context, p pluginindex.Plugin) (map[string][]byte, error) {
	if p.Newer {
		return nil, ErrNewer
	}
	out := map[string][]byte{}
	if s.Local() {
		all, _, err := readFolder(s.At)
		if err != nil {
			return nil, err
		}
		for _, f := range all {
			if f.entry.Name == p.Name {
				out = f.files
			}
		}
	} else {
		if len(p.Files) > maxFiles {
			return nil, fmt.Errorf("it has %d files, and may have %d", len(p.Files), maxFiles)
		}
		for _, f := range p.Files {
			b, err := pluginindex.Get(ctx, base(), s.client(), s.At, f.At, maxFile)
			if err != nil {
				return nil, err
			}
			out[f.Path] = b
		}
	}
	if len(out) != len(p.Files) {
		return nil, errors.New("its files aren't those the list says")
	}
	for _, f := range p.Files {
		if b, ok := out[f.Path]; !ok || pluginindex.Hash(b) != f.SHA256 {
			return nil, fmt.Errorf("its %s isn't what the list says", f.Path)
		}
	}
	return out, nil
}

// ---- a clone of the repository

// one is a plugin of it.
type one struct {
	entry   pluginindex.Plugin
	files   map[string][]byte // by name
	adapter *luaharness.Adapter
	at      time.Time // when one of them last changed
}

// published reports whether a file of a plugin's folder is part of the
// plugin: its tests, and what's written about it, are beside it.
func published(name string) bool {
	return !strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".md") && !testRE.MatchString(name)
}

var testRE = regexp.MustCompile(`_test\.[a-z]+$`)

// readFolder reads the plugins of a clone, none of them run.
func readFolder(dir string) (all []*one, broken []string, err error) {
	root, err := os.OpenRoot(dir) // a link in it isn't followed out of it
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	places, err := pluginindex.Places(root)
	if err != nil {
		return nil, nil, err
	}
	for _, at := range places {
		if _, err := root.Stat(filepath.Join(at.Path(), at.Name+".lua")); errors.Is(err, fs.ErrNotExist) {
			continue // the repository's own, such as its tests
		}
		o, err := readOne(root, at)
		if err != nil {
			broken = append(broken, at.Name+": "+err.Error())
			continue
		}
		all = append(all, o)
	}
	return all, broken, nil
}

// Read is the plugin whose script is the file at path, not run: that file, and
// what belongs to it in its folder if that has the plugin's name too.
func Read(path string) (name string, files map[string][]byte, err error) {
	name, ok := strings.CutSuffix(filepath.Base(path), ".lua")
	if !ok || !pluginindex.IsName(name) {
		return "", nil, fmt.Errorf("%s isn't a coding agent's script: that's a .lua file, named in lower case letters, digits and _", filepath.Base(path))
	}
	dir := filepath.Dir(path)
	in := filepath.Base(dir) == name
	if in {
		dir = filepath.Dir(dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	if in {
		o, err := readOne(root, pluginindex.Located{Name: name})
		if err != nil {
			return "", nil, err
		}
		return name, o.files, nil
	}
	b, err := pluginindex.ReadFile(root, name+".lua", maxFile)
	if err == nil && len(b) > maxFile {
		err = fmt.Errorf("%s.lua is over %d KB", name, maxFile>>10)
	}
	return name, map[string][]byte{name + ".lua": b}, err
}

func readOne(root *os.Root, at pluginindex.Located) (*one, error) {
	name := at.Name
	if !pluginindex.IsName(name) {
		return nil, errors.New("a name is lower case letters, digits and _, and begins with a letter")
	}
	if err := at.Named(); err != nil {
		return nil, err
	}
	d, err := root.Open(at.Path())
	if err != nil {
		return nil, err
	}
	defer d.Close()
	des, err := d.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	o := &one{files: map[string][]byte{}}
	low := map[string]bool{}
	for _, de := range des {
		n := de.Name()
		if de.IsDir() || !published(n) {
			continue
		}
		if l := strings.ToLower(n); !pluginindex.IsFile(n) || low[l] {
			return nil, fmt.Errorf("a file can't be named %q", n)
		} else {
			low[l] = true
		}
		b, err := pluginindex.ReadFile(root, filepath.Join(at.Path(), n), maxFile)
		if err == nil && len(b) > maxFile {
			err = fmt.Errorf("%s is over %d KB", n, maxFile>>10)
		}
		if err != nil {
			return nil, err
		}
		if fi, err := de.Info(); err == nil && fi.ModTime().After(o.at) {
			o.at = fi.ModTime()
		}
		o.files[n] = b
	}
	if len(o.files) > maxFiles {
		return nil, fmt.Errorf("it has %d files, and may have %d", len(o.files), maxFiles)
	}
	o.adapter = luaharness.New(name, luaharness.MemFS(o.files))
	o.entry = pluginindex.Plugin{Name: name, Kind: pluginindex.Harness, API: o.adapter.API(), Version: o.adapter.Version(), Title: name, Folder: at.In, Newer: o.adapter.API() > luaharness.API}
	for _, n := range slices.Sorted(maps.Keys(o.files)) {
		sum := pluginindex.Hash(o.files[n])
		o.entry.Files = append(o.entry.Files, pluginindex.File{Path: n, SHA256: sum, At: "files/" + sum + filepath.Ext(n)})
	}
	return o, nil
}

// checked is the plugins of a clone, each of them run and found right beside
// the others.
func checked(dir string) ([]*one, error) {
	all, broken, err := readFolder(dir)
	if err != nil {
		return nil, err
	}
	others := map[string]harness.Adapter{}
	for _, o := range all {
		others[o.entry.Name] = o.adapter
	}
	seen := map[string]bool{}
	for _, o := range all {
		if seen[o.entry.Name] {
			broken = append(broken, o.entry.Name+": it's there twice")
			continue
		}
		seen[o.entry.Name] = true
		if err := o.adapter.Check(others); err != nil {
			broken = append(broken, o.entry.Name+": "+err.Error())
			continue
		}
		_, says := Says(o.adapter)
		o.entry.Harness = &says
		d, _ := o.adapter.Declared()
		if o.entry.Title, o.entry.About = d.Title, d.About; d.Title == "" || d.About == "" {
			broken = append(broken, o.entry.Name+": connector { … } needs a title, and about, which says what it is")
		}
	}
	if len(broken) > 0 {
		return nil, errors.New(strings.Join(broken, "\n"))
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("there are no plugins in %s: one is <name>/<name>.lua", dir)
	}
	return all, nil
}

// Publish checks the plugins in the clone from, and writes the list of them
// and their files to the folder to. That has what was published before: one
// that changed since and didn't say a higher version is refused, as no machine
// would take it.
func Publish(from, to string) (int, error) {
	all, err := checked(from)
	if err != nil {
		return 0, err
	}
	before := map[string]pluginindex.Plugin{}
	b, err := os.ReadFile(filepath.Join(to, pluginindex.Name))
	if err == nil {
		// Of any API: what's refused mustn't depend on this agentyard's.
		list, broken, err := pluginindex.Read(b, pluginindex.Harness, "coding agents", 1<<30)
		if err == nil && len(broken) > 0 {
			err = errors.New(strings.Join(broken, "; "))
		}
		if err != nil {
			return 0, fmt.Errorf("what was published before can't be read: %w", err)
		}
		for _, p := range list {
			before[p.Name] = p
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	var wrong []string
	files, list := map[string][]byte{}, []pluginindex.Plugin{}
	for _, o := range all {
		if was, ok := before[o.entry.Name]; ok {
			same := slices.Equal(was.Files, o.entry.Files)
			switch now := o.entry.Version; {
			case now < was.Version:
				wrong = append(wrong, fmt.Sprintf("%s: version %d was published already, and this is %d", o.entry.Name, was.Version, now))
			case now == was.Version && !same:
				wrong = append(wrong, fmt.Sprintf("%s: it changed since version %d was published: say version = %d", o.entry.Name, was.Version, was.Version+1))
			}
		}
		for _, f := range o.entry.Files {
			files[f.At] = o.files[f.Path]
		}
		list = append(list, o.entry)
		delete(before, o.entry.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(before)) {
		wrong = append(wrong, name+": it was published already, and isn't in "+from+" any more: machines that have it would get no newer one")
	}
	if len(wrong) > 0 {
		return 0, errors.New(strings.Join(wrong, "\n"))
	}
	return len(list), pluginindex.Write(to, list, files)
}

// Copy puts the plugins of a source in the folder to, one for each, in the
// place of those there: that's how agentyard's own copy is made. All are
// checked first, and nothing is changed if one is wrong.
func Copy(ctx context.Context, from Source, to string) ([]string, error) {
	got := map[string]map[string][]byte{}
	var names []string
	if from.Local() {
		all, err := checked(from.At)
		if err != nil {
			return nil, err
		}
		for _, o := range all {
			got[o.entry.Name], names = o.files, append(names, o.entry.Name+" "+strconv.Itoa(o.entry.Version))
		}
	} else {
		list, broken, err := from.List(ctx)
		if err == nil && len(broken) > 0 {
			err = errors.New(strings.Join(broken, "\n"))
		}
		if err == nil && len(list) == 0 {
			err = errors.New("there are none")
		}
		if err != nil {
			return nil, err
		}
		others := map[string]harness.Adapter{}
		for _, p := range list {
			files, err := from.Files(ctx, p)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.Name, err)
			}
			got[p.Name], names = files, append(names, p.Name+" "+strconv.Itoa(p.Version))
			others[p.Name] = luaharness.New(p.Name, luaharness.MemFS(files))
		}
		for name, a := range others {
			if err := a.(*luaharness.Adapter).Check(others); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}
	}
	des, err := os.ReadDir(to)
	if err != nil {
		return nil, err
	}
	for _, de := range des {
		if de.IsDir() && pluginindex.IsName(de.Name()) {
			if err := os.RemoveAll(filepath.Join(to, de.Name())); err != nil {
				return nil, err
			}
		}
	}
	for name, files := range got {
		if err := writeFiles(filepath.Join(to, name), files, 0o755, 0o644); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func writeFiles(dir string, files map[string][]byte, dirMode, mode fs.FileMode) error {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, mode); err != nil {
			return err
		}
	}
	return nil
}
