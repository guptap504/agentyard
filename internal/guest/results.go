package guest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/results"
	"github.com/guptap504/agentyard/internal/wire"
)

// resultInstructions are added to the server instructions.
const resultInstructions = ` When you've made something for the user to read or keep (a report, a comparison, a chart, a page, a PDF, a data file), publish it with result_publish: ` +
	`it opens in the app's Results, where they can read it later and ask you for changes. Not for the code you change in the project, nor for a short answer.`

// publish is result_publish's arguments.
type publish struct {
	Title  string `json:"title"`
	Path   string `json:"path"`
	Text   string `json:"text"`
	Main   string `json:"main"`
	Note   string `json:"note"`
	Update string `json:"update"`
}

// resultTools are result_publish and result_list, on the caller's own
// results.
func resultTools() []toolDef {
	def := adminDef()
	pub := def(wire.MethodResultPublish, "Publish a result for the user",
		"Publish something you made for the user to read, look at or keep: Markdown, a web page (HTML), a picture, a PDF, a CSV table, text, or any other file. "+
			"agentyard takes its own copy, so you may delete yours. Give text (Markdown) or path. "+
			"A page or a Markdown text that needs other files, such as pictures, is a folder with an index.html or index.md. "+
			"A page shows without the network: put its styles, scripts and data in it or in its folder, not on a CDN. "+
			"To change one you published, pass its id as update: it gets a new version, and the user can still see the older ones.",
		obj(map[string]any{
			"title":  str("What it is, in a few words, as a heading. Needed for a new one."),
			"text":   str("The result itself, as Markdown."),
			"path":   str("Instead of text: a file or a folder where you run, relative to your current folder or absolute. A temporary folder is fine."),
			"main":   str("In a folder with no index.html or index.md: the file to show first, by its path in the folder."),
			"note":   str("One line: what's in it, or what changed in this version."),
			"update": str("The id of a result of yours, like r-3, to publish a new version of it."),
		}), false, false)
	pub.params = func(args json.RawMessage, _ string) (any, error) {
		var p publish
		if err := decode(args, &p); err != nil {
			return nil, err
		}
		switch {
		case p.Title == "" && p.Update == "":
			return nil, errors.New("give it a title")
		case (p.Text == "") == (p.Path == ""):
			return nil, errors.New("give either text (Markdown) or path (a file or a folder)")
		}
		return p, nil
	}
	pub.first = func(params any, send func(string, any) (json.RawMessage, error)) (any, error) {
		p := params.(publish)
		up, err := sendFiles(p, send)
		if err != nil {
			return nil, err
		}
		return wire.ResultPublish{Upload: up, Title: p.Title, Note: p.Note, Main: p.Main, Update: p.Update}, nil
	}
	pub.lost = func(string) string {
		return "It may or may not have been published. Once the broker is back (in a few seconds), result_list shows whether it was, before trying again."
	}
	list := def(wire.MethodResultList, "List the results you published",
		"List what you published for the user, the newest first: id, title, version, and whether they have looked at it. Pass an id to result_publish as update to change one.",
		obj(map[string]any{}), true, false)
	return []toolDef{pub, list}
}

// sendFiles brings what's published to the broker, in parts.
func sendFiles(p publish, send func(string, any) (json.RawMessage, error)) (upload string, err error) {
	part := func(name string, data []byte) error {
		raw, err := send(wire.MethodResultPart, wire.ResultPart{Upload: upload, Name: name, Data: data})
		if err != nil {
			return err
		}
		var a wire.ResultParted
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		upload = a.Upload
		return nil
	}
	file := func(name string, r io.Reader) error {
		buf := make([]byte, results.MaxPart)
		for n := 0; ; n++ {
			k, err := io.ReadFull(r, buf)
			if k > 0 || n == 0 { // an empty file is one too
				if err := part(name, buf[:k]); err != nil {
					return err
				}
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			} else if err != nil {
				return fmt.Errorf("reading %s: %w", name, err)
			}
		}
	}
	if p.Text != "" {
		err := file("index.md", strings.NewReader(p.Text))
		return upload, err
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		if !st.Mode().IsRegular() {
			return "", fmt.Errorf("%s isn't a file or a folder", p.Path)
		}
		if err := small(1, st.Size()); err != nil {
			return "", err
		}
		f, err := os.Open(p.Path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		err = file(filepath.Base(p.Path), f)
		return upload, err
	}
	names, err := filesIn(p.Path)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(p.Path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, name := range names {
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return "", err
		}
		err = file(name, f)
		f.Close()
		if err != nil {
			return "", err
		}
	}
	return upload, nil
}

// filesIn are a folder's files, by their paths in it: no hidden ones, no
// links, and not a project's packages.
func filesIn(dir string) (names []string, err error) {
	var size int64
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if strings.HasPrefix(e.Name(), ".") || e.IsDir() && e.Name() == "node_modules" {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() {
			return nil
		}
		i, err := e.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		names, size = append(names, filepath.ToSlash(rel)), size+i.Size()
		return small(len(names), size)
	})
	if err == nil && len(names) == 0 {
		err = fmt.Errorf("%s has no files", dir)
	}
	return names, err
}

// small refuses what's too much before any of it is sent.
func small(files int, size int64) error {
	switch {
	case files > results.MaxFiles:
		return fmt.Errorf("it has over %d files, the most a result can have: publish the few that matter", results.MaxFiles)
	case size > results.MaxBytes:
		return fmt.Errorf("it's over %d MB, the most a result can be", results.MaxBytes>>20)
	}
	return nil
}
