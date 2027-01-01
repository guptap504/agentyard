package connectors

// What the index (internal/pluginindex) says of a connector, and how it's made
// of a clone of the plugins repository (Publish).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/pluginindex"
)

const (
	// API is what a script of today can count on. It goes up when scripts can
	// do something new, and a script that does it says so: api = 2.
	// 2: mcp, and register in oauth { … }.
	// 3: path in key { … }.
	// 4: chat = "…", one built in, which there are none of any more.
	// 5: chat { … }, any in http, time.unix and time.parse.
	API = 5

	indexFile = pluginindex.Name

	// KindConnector is the kind of plugin these are.
	KindConnector = pluginindex.Connector
)

type (
	// Index is the list.
	Index = pluginindex.Index
	// Plugin is one of the index.
	Plugin = pluginindex.Plugin
	// File is one of a plugin's.
	File = pluginindex.File
	// Summary is a connector in short.
	Summary = pluginindex.Summary
	// ToolSummary is a tool in short.
	ToolSummary = pluginindex.ToolSummary
)

func readIndex(b []byte) (list []Plugin, broken []string, err error) {
	return pluginindex.Read(b, KindConnector, "connectors", API)
}

// folder makes the index of a clone of the plugins repository. The scripts
// are by their hash.
func folder(dir string, parse func(string) (*Connector, error)) (list []Plugin, scripts map[string]string, broken []string, err error) {
	root, err := os.OpenRoot(dir) // a link in it isn't followed out of it
	if err != nil {
		return nil, nil, nil, err
	}
	defer root.Close()
	all, err := pluginindex.Places(root)
	if err != nil {
		return nil, nil, nil, err
	}
	scripts = map[string]string{}
	seen := map[string]string{}
	for _, at := range all {
		name := at.Name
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
			err = at.Named()
		}
		if err != nil {
			broken = append(broken, filepath.ToSlash(at.Path())+": "+err.Error())
			continue
		}
		seen[name] = filepath.ToSlash(at.Path())
		sum := hash(src)
		scripts[sum] = src
		p := Plugin{Name: name, Folder: at.In, Kind: KindConnector, API: c.API, Title: c.Title, About: c.About,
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

func readScript(root *os.Root, p pluginindex.Located) (string, error) {
	b, err := pluginindex.ReadFile(root, filepath.Join(p.Path(), p.Name+".lua"), maxSource) // Load says that it's too long
	if err != nil && b == nil {
		return "", fmt.Errorf("its folder has no %s.lua", p.Name)
	}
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
	files := map[string][]byte{}
	for sum, src := range scripts {
		files["files/"+sum+".lua"] = []byte(src)
	}
	return len(list), pluginindex.Write(to, list, files)
}
