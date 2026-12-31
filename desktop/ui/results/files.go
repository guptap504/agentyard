package results

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/results"
)

// pdfs: this system's web view shows them. WebKitGTK and WebView2 weren't
// tried.
const pdfs = runtime.GOOS == "darwin"

// files are a version's for its page, each read as it's asked for.
type files struct {
	c  *core.Core
	id string
	v  results.Version
}

func (x files) Open(name string) (fs.File, error) {
	b, err := x.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return &file{bytes.NewReader(b), info{path.Base(name), int64(len(b))}}, nil
}

func (x files) ReadFile(name string) ([]byte, error) {
	i := slices.IndexFunc(x.v.Files, func(f results.File) bool { return f.Name == name })
	if i < 0 {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return x.c.ResultFile(x.id, x.v.N, i)
}

type file struct {
	*bytes.Reader
	i info
}

func (f *file) Stat() (fs.FileInfo, error) { return f.i, nil }
func (*file) Close() error                 { return nil }

type info struct {
	name string
	size int64
}

func (i info) Name() string     { return i.name }
func (i info) Size() int64      { return i.size }
func (info) Mode() fs.FileMode  { return 0o444 }
func (info) ModTime() time.Time { return time.Time{} }
func (info) IsDir() bool        { return false }
func (info) Sys() any           { return nil }

// ---- saving

// save asks where a copy goes: the file, or a zip of several.
func (f *feature) save(r core.Result, v results.Version) {
	if len(v.Files) == 1 {
		f.saveFile(fileName(r.Title)+strings.ToLower(path.Ext(v.Files[0].Name)), func() ([]byte, error) { return f.a.Core.ResultFile(r.ID, v.N, 0) })
		return
	}
	f.saveFile(fileName(r.Title)+".zip", func() ([]byte, error) {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for i, x := range v.Files {
			data, err := f.a.Core.ResultFile(r.ID, v.N, i)
			if err != nil {
				return nil, err
			}
			w, err := z.CreateHeader(&zip.FileHeader{Name: x.Name, Method: zip.Deflate, Modified: v.At})
			if err != nil {
				return nil, err
			}
			if _, err := w.Write(data); err != nil {
				return nil, err
			}
		}
		err := z.Close() // which writes the end of it
		return b.Bytes(), err
	})
}

func (f *feature) saveFile(name string, read func() ([]byte, error)) {
	a := f.a
	app.Go(a, func() (string, error) {
		to, err := a.Sys.SaveAs("Save a copy", path.Base(name))
		if to == "" || err != nil {
			return "", err
		}
		b, err := read()
		if err != nil {
			return "", err
		}
		return to, os.WriteFile(to, b, 0o644)
	}, func(to string, err error) {
		switch {
		case err != nil:
			a.Fail("Saving a copy", err)
		case to != "":
			a.Toast(ui.Toast{ID: "result-saved", Type: "success", Title: "Saved " + filepath.Base(to), Description: to, Action: "Show", OnAction: func() {
				a.Act("Showing the file", func() error { return a.Sys.Reveal(to) })
			}})
		}
	})
}

// fileName is a title as the name of a file on any system.
func fileName(title string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || unicode.IsControl(r) || kit.Hidden(r) {
			return ' '
		}
		return r
	}, title)
	name = strings.Join(strings.Fields(name), " ")
	if rs := []rune(name); len(rs) > 80 {
		name = string(rs[:80])
	}
	if name = strings.Trim(name, ". "); name == "" {
		return "Result"
	}
	return name
}

// ---- tables

const (
	maxRows = 50_000
	maxCols = 200
)

// table reads a CSV or TSV text: its first line heads the columns. ok is
// false for one that's better shown as text.
func table(b []byte, ext string) (head []string, rows [][]string, ok bool) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	first, _, _ := bytes.Cut(b, []byte("\n"))
	switch n := bytes.Count(first, []byte(",")); {
	case strings.EqualFold(ext, ".tsv"):
		r.Comma = '\t'
	case bytes.Count(first, []byte(";")) > n: // where the comma is in the numbers
		r.Comma = ';'
	case bytes.Count(first, []byte("\t")) > n:
		r.Comma = '\t'
	}
	cols := 0
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) > maxCols || len(rows) > maxRows {
			return nil, nil, false
		}
		rows, cols = append(rows, rec), max(cols, len(rec))
	}
	if len(rows) == 0 {
		return nil, nil, false
	}
	head, rows = rows[0], rows[1:]
	for len(head) < cols {
		head = append(head, "")
	}
	return head, rows, true
}

// numeric says whether a column has numbers only, as its first rows go.
func numeric(rows [][]string, c int) bool {
	some := false
	for _, r := range rows[:min(len(rows), 200)] {
		if c >= len(r) || strings.TrimSpace(r[c]) == "" {
			continue
		}
		t := strings.NewReplacer(",", "", "%", "", "$", "", "€", "", " ", "").Replace(r[c])
		if _, err := strconv.ParseFloat(t, 64); err != nil {
			return false
		}
		some = true
	}
	return some
}
