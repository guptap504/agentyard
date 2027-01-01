package connectors

// The index is the list of plugins that agentyard reads: what each is, and
// the files it's made of. The plugins repository's CI makes it from its
// folders (Publish) and serves it beside those files.
//
// It's read by agentyards of every age, so it only grows:
//   - What an agentyard doesn't know it leaves out: a field, or a whole plugin
//     of another kind.
//   - A plugin that needs more of agentyard than there was says a higher API.
//     An older agentyard lists it, and says that it needs a newer one.
//   - Format changes only if an older one would read it wrongly. That one says
//     that it has to be updated, so the old index stays where it is, and the
//     new one gets another address.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	// API is what a script of today can count on. It goes up when scripts can
	// do something new, and a script that does it says so: api = 2.
	// 2: mcp, and register in oauth { … }.
	// 3: path in key { … }.
	// 4: chat = "…", one built in, which there are none of any more.
	// 5: chat { … }, any in http, time.unix and time.parse.
	API = 5

	indexFormat = 1
	indexFile   = "index.json"
	maxIndex    = 8 << 20

	// KindConnector is the kind of plugin there is.
	KindConnector = "connector"
)

// Index is the list.
type Index struct {
	Format  int      `json:"format"`
	Plugins []Plugin `json:"plugins"`
}

// Plugin is one of it.
type Plugin struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	API   int    `json:"api"` // what it needs of agentyard
	Title string `json:"title"`
	About string `json:"about"`
	Files []File `json:"files"`
	// Folder is what it's listed under, "" for none: the folder of the
	// repository that its own is in, such as google.
	Folder string `json:"folder,omitempty"`
	// Connector is what one of that kind declares, in short. The script says
	// it in full, and is what the user is shown before it's added.
	Connector *Summary `json:"connector,omitempty"`

	// Newer: this agentyard is too old for it. It isn't in the index.
	Newer bool `json:"newer,omitempty"`
}

// File is one of a plugin's.
type File struct {
	Path   string `json:"path"`   // in the plugin's folder
	SHA256 string `json:"sha256"` // of what's in it
	At     string `json:"at"`     // where it is, from the index's address
}

// Summary is a connector in short.
type Summary struct {
	Hosts []string      `json:"hosts"`
	MCP   string        `json:"mcp,omitempty"` // it's that server, which says its tools
	Sign  string        `json:"sign_in"`       // the kind
	Tools []ToolSummary `json:"tools"`
}

// ToolSummary is a tool in short.
type ToolSummary struct {
	Name  string `json:"name"`
	About string `json:"about"`
	Write bool   `json:"write,omitempty"`
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// script is the file a connector is.
func (p *Plugin) script() (File, bool) {
	i := slices.IndexFunc(p.Files, func(f File) bool { return f.Path == p.Name+".lua" })
	if i < 0 || !shaRE.MatchString(p.Files[i].SHA256) {
		return File{}, false
	}
	return p.Files[i], true
}

// readIndex reads one that somebody else made: what's wrong with a plugin
// leaves out that one.
func readIndex(b []byte) (list []Plugin, broken []string, err error) {
	var x struct {
		Format  int               `json:"format"`
		Plugins []json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(b, &x); err != nil || x.Format < 1 {
		return nil, nil, errors.New("what's there is no list of connectors")
	}
	if x.Format > indexFormat {
		return nil, nil, errors.New("the list of connectors needs a newer agentyard")
	}
	seen := map[string]bool{}
	for _, raw := range x.Plugins {
		var is struct{ Name, Kind string }
		if json.Unmarshal(raw, &is) == nil && is.Kind != KindConnector {
			continue
		}
		var p Plugin
		err := json.Unmarshal(raw, &p)
		_, ok := p.script()
		p.Name, p.Newer = is.Name, p.API > API
		switch {
		case !nameRE.MatchString(is.Name):
			broken = append(broken, "one has no name that can be used")
		case seen[is.Name]:
			broken = append(broken, is.Name+": it's there twice")
		case !p.Newer && (err != nil || !ok):
			broken = append(broken, is.Name+": the list doesn't say where its script is")
		default:
			seen[p.Name] = true
			if !nameRE.MatchString(p.Folder) {
				p.Folder = ""
			}
			p.Title, p.About = cmp.Or(oneLine(p.Title), p.Name), oneLine(p.About)
			list = append(list, p)
		}
	}
	return list, broken, nil
}

// located is where a plugin is in a clone of the plugins repository: a folder
// for each, itself in a folder of several or not.
type located struct{ in, name string }

func (p located) path() string { return filepath.Join(p.in, p.name) }

// named says what's wrong with the folder it's in.
func (p located) named() error {
	if p.in != "" && !nameRE.MatchString(p.in) {
		return fmt.Errorf("the folder %q has to be lower case letters, digits and _", p.in)
	}
	return nil
}

// places finds them. A folder with none in it is one that's broken.
func places(root *os.Root) ([]located, error) {
	dirs := func(at string) (out []string, err error) {
		f, err := root.Open(at)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		des, err := f.ReadDir(-1)
		for _, de := range des {
			if de.IsDir() && !strings.HasPrefix(de.Name(), ".") {
				out = append(out, de.Name())
			}
		}
		slices.Sort(out)
		return out, err
	}
	is := func(p located) bool {
		_, err := root.Stat(filepath.Join(p.path(), p.name+".lua"))
		return err == nil
	}
	top, err := dirs(".")
	if err != nil {
		return nil, err
	}
	var out []located
	for _, name := range top {
		if is(located{"", name}) {
			out = append(out, located{"", name})
			continue
		}
		in, _ := dirs(name)
		if !slices.ContainsFunc(in, func(n string) bool { return is(located{name, n}) }) {
			out = append(out, located{"", name})
			continue
		}
		for _, n := range in {
			out = append(out, located{name, n})
		}
	}
	slices.SortFunc(out, func(a, b located) int { return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.in, b.in)) })
	return out, nil
}

// folder makes the index of a clone of the plugins repository. The scripts
// are by their hash.
func folder(dir string, parse func(string) (*Connector, error)) (list []Plugin, scripts map[string]string, broken []string, err error) {
	root, err := os.OpenRoot(dir) // a link in it isn't followed out of it
	if err != nil {
		return nil, nil, nil, err
	}
	defer root.Close()
	all, err := places(root)
	if err != nil {
		return nil, nil, nil, err
	}
	scripts = map[string]string{}
	seen := map[string]string{}
	for _, at := range all {
		name := at.name
		src, err := readScript(root, at)
		var c *Connector
		if err == nil {
			c, err = parse(src)
		}
		if err == nil {
			err = c.shareable(name)
		}
		if was, twice := seen[name]; twice && err == nil {
			err = fmt.Errorf("it's there twice, as %s too", was)
		}
		if err == nil {
			err = at.named()
		}
		if err != nil {
			broken = append(broken, filepath.ToSlash(at.path())+": "+err.Error())
			continue
		}
		seen[name] = filepath.ToSlash(at.path())
		sum := hash(src)
		scripts[sum] = src
		p := Plugin{Name: name, Folder: at.in, Kind: KindConnector, API: c.API, Title: c.Title, About: c.About,
			Files:     []File{{Path: name + ".lua", SHA256: sum, At: "files/" + sum + ".lua"}},
			Connector: &Summary{Hosts: c.Hosts, MCP: c.MCP, Sign: c.Sign.Kind}}
		for _, t := range c.Tools {
			p.Connector.Tools = append(p.Connector.Tools, ToolSummary{Name: t.Name, About: t.About, Write: t.Write})
		}
		list = append(list, p)
	}
	return list, scripts, broken, nil
}

// shareable says what's missing for it to be in the repository, in the
// folder name.
func (c *Connector) shareable(name string) error {
	switch {
	case c.Name != name:
		return fmt.Errorf("it calls itself %s", c.Name)
	case c.About == "":
		return errors.New("about doesn't say what it's for")
	case c.Setup == "" && c.Sign.Kind != SignNone:
		return errors.New("setup doesn't say how to sign in")
	}
	return nil
}

func readScript(root *os.Root, p located) (string, error) {
	name := p.name
	at := filepath.Join(p.path(), name+".lua")
	if fi, err := root.Stat(at); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("its folder has no %s.lua", name)
	}
	f, err := root.Open(at)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSource+1)) // Load says that it's too long
	return string(b), err
}

// Publish writes the index of the plugins in from, and their files, to the
// folder to. A file's name is its hash, so those that are there stay: an
// index somebody still has names them.
func Publish(ctx context.Context, from, to string) (int, error) {
	list, scripts, broken, err := folder(from, func(src string) (*Connector, error) { return Load(ctx, src) })
	if err != nil {
		return 0, err
	}
	if len(broken) > 0 {
		return 0, errors.New(strings.Join(broken, "\n"))
	}
	if len(list) == 0 {
		return 0, fmt.Errorf("there are no plugins in %s", from)
	}
	b, err := json.MarshalIndent(Index{Format: indexFormat, Plugins: list}, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Join(to, "files"), 0o755); err != nil {
		return 0, err
	}
	for sum, src := range scripts {
		if err := os.WriteFile(filepath.Join(to, "files", sum+".lua"), []byte(src), 0o644); err != nil {
			return 0, err
		}
	}
	return len(list), os.WriteFile(filepath.Join(to, indexFile), append(b, '\n'), 0o644)
}
