// Package backup is agentyard's settings in one file, to have the same
// agentyard again once a computer was erased, or on another one.
//
// The file is a zip that anybody can look into, with these in it and nothing
// else:
//
//	manifest.json  what made it, when and on which computer, the format's
//	               number, and what was left out
//	mesh.yaml      agents, machines, links and defaults, without secrets
//	               (config.CarryOut)
//	id             this computer's id, by which machines know their folder of
//	               it (config/space.go)
//	listed.json    what each machine had said of its agents
//	forwards.json  the ports that were forwarded
//	lenders.json   which computer's logins agents here use, of those that
//	               lend theirs
//	schedules.json the tasks agents get again and again, if there are any
//	app.json       the desktop app's own choices, if the app made the file
//
// Everything else under the agentyard home stays: logins and tokens
// (secrets, state, runtime/swap), the agents' history and drawings (state),
// the log and what was approved (audit.db: each approval is asked for again,
// as the project's file may be another by then), and what's made again by
// itself (runtime, layers, templates, tools, harnesses.json and
// toolchains.json, rex, sockets, logs).
//
// Only the user makes or imports one, with the app or the command line. No
// daemon, link or MCP tool has a call for it.
package backup

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/sys"
)

// Format is the number of what this agentyard writes, and the highest it
// reads. A file with anything in it that this one's readers don't know needs
// the next number. A backup without scheduled tasks, which are the news of 2,
// is a 1 still: older ones read it.
const Format = 2

// NotIn is what a backup doesn't have, for people.
const NotIn = "sign-ins, API keys and tokens, SSH keys, project folders, the agents' conversations, canvases and results, and their sandboxes"

// The files in it.
const (
	manifestFile = "manifest.json"
	meshFile     = "mesh.yaml"
	idFile       = "id"
	appFile      = "app.json"
)

// limits are the most that's read of each file.
var limits = map[string]int64{manifestFile: 1 << 20, meshFile: 16 << 20, idFile: 64, config.ListedFile: 4 << 20, config.ForwardsFile: 1 << 20, config.LendersFile: 1 << 20, schedule.File: 32 << 20, appFile: 1 << 20}

const maxFile = 32 << 20 // the backup itself

// Manifest is what a backup says of itself.
type Manifest struct {
	Format    int       `json:"format"`
	Agentyard string    `json:"agentyard"` // the version that made it
	Made      time.Time `json:"made"`
	Computer  string    `json:"computer"`
	OS        string    `json:"os"`
	Files     []string  `json:"files"`
	// LeftOut is what mesh.yaml had that is, or may be, a secret.
	LeftOut []config.LeftOut `json:"left_out,omitempty"`
}

// Backup is one, read and checked, or made and not yet written.
type Backup struct {
	Manifest
	files map[string][]byte
}

// App is app.json (nil: it has none).
func (b *Backup) App() json.RawMessage { return b.files[appFile] }

// ID is the id of the computer it's from.
func (b *Backup) ID() string { return strings.TrimSpace(string(b.files[idFile])) }

// Source is what Make reads.
type Source struct {
	Home, UserHome string
	Version        string          // agentyard's
	Computer, OS   string          // this one's name and GOOS
	App            json.RawMessage // the desktop app's choices, or nil
}

// Make is a backup of the settings as they are now.
func Make(s Source, now time.Time) (*Backup, error) {
	mesh := config.MeshFile(s.Home)
	text, err := config.ReadMeshText(mesh)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(text)) == 0 {
		text = []byte("version: 1\n")
	}
	text, left, err := config.CarryOut(config.AbbrevPath(mesh, s.UserHome), text, s.UserHome)
	if err != nil {
		return nil, err
	}
	id, err := config.ID(s.Home)
	if err != nil {
		return nil, fmt.Errorf("this computer's id: %w", err)
	}
	b := &Backup{Manifest{Format: 1, Agentyard: s.Version, Made: now.UTC().Truncate(time.Second), Computer: config.CleanName(s.Computer), OS: s.OS, LeftOut: left},
		map[string][]byte{meshFile: text, idFile: []byte(id + "\n")}}
	for name := range tidy {
		raw, _ := os.ReadFile(filepath.Join(s.Home, name))
		if b.files[name], err = tidy[name](raw); err != nil { // none, or damaged: the daemon begins anew too
			b.files[name], _ = tidy[name]([]byte("null"))
		}
	}
	if raw, err := os.ReadFile(filepath.Join(s.Home, schedule.File)); err == nil {
		if raw, err = schedule.Carry(raw); err == nil && raw != nil { // a damaged one the app tells of
			b.files[schedule.File], b.Format = raw, 2
		}
	}
	if s.App != nil {
		b.files[appFile] = s.App
	}
	for name := range b.files {
		b.Files = append(b.Files, name)
	}
	slices.Sort(b.Files)
	return b, nil
}

// tidy checks the daemon's files, and writes them anew with only what it
// reads.
var tidy = map[string]func([]byte) ([]byte, error){
	config.ListedFile: func(raw []byte) ([]byte, error) {
		v := map[string][]string{}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if v == nil {
			v = map[string][]string{}
		}
		for h, names := range v {
			for _, n := range append([]string{h}, names...) {
				if err := config.ValidName(n); err != nil {
					return nil, err
				}
			}
		}
		return indented(v)
	},
	config.ForwardsFile: func(raw []byte) ([]byte, error) {
		type forward struct {
			Agent string `json:"agent"`
			Port  int    `json:"port"`
			Local int    `json:"local"`
		}
		v := []forward{}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if v == nil {
			v = []forward{}
		}
		for _, f := range v {
			if _, err := config.ParseAddress(f.Agent); err != nil {
				return nil, err
			}
			if f.Port < 1 || f.Port > 65535 || f.Local < 0 || f.Local > 65535 {
				return nil, fmt.Errorf("%d isn't a port", max(f.Port, f.Local))
			}
		}
		return indented(v)
	},
	config.LendersFile: func(raw []byte) ([]byte, error) {
		var v struct {
			Computer string            `json:"computer,omitempty"`
			Of       map[string]string `json:"of,omitempty"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		names := []string{}
		if v.Computer != "" {
			names = append(names, v.Computer)
		}
		for h, c := range v.Of {
			names = append(names, h, c)
		}
		for _, n := range names {
			if err := config.ValidName(n); err != nil {
				return nil, err
			}
		}
		return indented(v)
	},
}

func indented(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return append(b, '\n'), err
}

// Name is what a backup's file is called unless the user says otherwise.
func Name(now time.Time) string { return "agentyard-" + now.Format("2006-01-02") + ".zip" }

// Save writes it to path, in the place of what's there.
func (b *Backup) Save(path string) error {
	m, err := indented(b.Manifest)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range append([]string{manifestFile}, b.Files...) {
		data := b.files[name]
		if name == manifestFile {
			data = m
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: b.Made})
		if err == nil {
			_, err = w.Write(data)
		}
		if err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return sys.WriteAtomic(path, buf.Bytes(), 0o600)
}

// errNone: the file is something else, or damaged.
var errNone = errors.New("it isn't a backup of agentyard's settings, or it's damaged")

// Open reads the backup at path and checks all of it. Nothing in it is
// written anywhere by its own name.
func Open(path string) (*Backup, error) {
	b, err := open(path)
	if err != nil {
		return nil, fmt.Errorf("%s can't be imported: %w", filepath.Base(path), err)
	}
	return b, nil
}

func open(path string) (*Backup, error) {
	switch fi, err := os.Stat(path); { // before it's opened: a pipe would wait
	case err != nil:
		return nil, err
	case !fi.Mode().IsRegular():
		return nil, errNone
	case fi.Size() > maxFile:
		return nil, fmt.Errorf("%w: it's far too large", errNone)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, errNone
	}
	b := &Backup{files: map[string][]byte{}}
	i := slices.IndexFunc(z.File, func(f *zip.File) bool { return f.Name == manifestFile })
	if i < 0 {
		return nil, errNone
	}
	// The number first: a newer one may have anything else in it.
	m, err := read(z.File[i])
	if err != nil {
		return nil, err
	}
	var v struct {
		Format    int    `json:"format"`
		Agentyard string `json:"agentyard"`
	}
	if json.Unmarshal(m, &v) != nil || v.Format < 1 {
		return nil, errNone
	}
	if v.Format > Format {
		return nil, fmt.Errorf("a newer agentyard made it (%s): update agentyard on this computer, then import it again", oneWord(v.Agentyard))
	}
	if json.Unmarshal(m, &b.Manifest) != nil {
		return nil, errNone
	}
	b.Agentyard, b.Computer = oneWord(b.Agentyard), cmp.Or(config.CleanName(b.Computer), "another computer")
	for j, f := range z.File {
		if j == i {
			continue
		}
		if _, ok := limits[f.Name]; !ok || f.Name == manifestFile || b.files[f.Name] != nil {
			return nil, fmt.Errorf("%w: %q doesn't belong in it", errNone, config.CleanName(f.Name))
		}
		if b.files[f.Name], err = read(f); err != nil {
			return nil, err
		}
	}
	for _, name := range append([]string{meshFile, idFile, config.ListedFile, config.ForwardsFile, config.LendersFile}, b.Files...) {
		if b.files[name] == nil {
			return nil, fmt.Errorf("%w: %s is missing", errNone, config.CleanName(name))
		}
	}
	if !config.ValidID(b.ID()) {
		return nil, fmt.Errorf("%w: its id isn't one", errNone)
	}
	for name, check := range tidy {
		if b.files[name], err = check(b.files[name]); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errNone, name, err)
		}
	}
	if raw := b.files[schedule.File]; raw != nil {
		if b.files[schedule.File], err = schedule.Carry(raw); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errNone, schedule.File, err)
		}
	}
	if a := b.App(); a != nil && json.Unmarshal(a, &map[string]json.RawMessage{}) != nil {
		return nil, fmt.Errorf("%w: %s can't be read", errNone, appFile)
	}
	return b, nil
}

// read is what's in f, a plain file no larger than it may be.
func read(f *zip.File) ([]byte, error) {
	if !f.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s isn't a plain file", errNone, f.Name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, errNone
	}
	defer r.Close()
	// Not by the size it says it has.
	data, err := io.ReadAll(io.LimitReader(r, limits[f.Name]+1))
	switch {
	case err != nil:
		return nil, errNone
	case int64(len(data)) > limits[f.Name]:
		return nil, fmt.Errorf("%w: %s is far too large", errNone, f.Name)
	}
	return data, nil // never nil: io.ReadAll's is empty
}

// oneWord is a version as it's shown, whoever wrote it.
func oneWord(s string) string {
	v, _, _ := strings.Cut(config.CleanName(s), " ")
	return cmp.Or(v, "?")
}
