// Package results keeps what agents publish for the user: a report, a page,
// a picture, a PDF or another file, each with a title and its versions.
//
// They're agentyard's own copies, in its folder and not an agent's, so a
// result outlives the agent that made it, its sandbox and its files. An
// agent's file names are kept in the record only: on disk a version's files
// are numbered, so that no name can lead anywhere else, or be one this system
// can't have.
//
//	results/last            the last number given out
//	results/r-3/result.json the record
//	results/r-3/v2/0, 1, …  the second version's files
//	results/new-*           a version on its way here
//
// The daemon is the only one to write here.
package results

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/sys"
)

// Limits on what's kept.
const (
	MaxBytes    = 100 << 20 // a version's files together
	MaxFiles    = 500
	MaxVersions = 20 // the older ones go
	MaxPart     = 4 << 20
	maxTitle    = 160
	maxNote     = 600
	maxName     = 400
	maxOpen     = 8       // versions of one agent's on their way at once
	maxText     = 2 << 20 // a file longer than this isn't shown as text
)

// Kind is how a version is shown, by its main file.
type Kind string

const (
	Markdown Kind = "markdown"
	Page     Kind = "page"  // what a web view shows: HTML, SVG, WebP
	Picture  Kind = "image" // PNG, JPEG, GIF
	PDF      Kind = "pdf"
	Table    Kind = "table" // CSV, TSV
	Text     Kind = "text"
	Other    Kind = "file" // only to be saved
)

// File is one of a version's files. Name is the agent's: a relative path with
// forward slashes, already checked, and still not one to open by.
type File struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Version is a result as it was published once.
type Version struct {
	N     int       `json:"n"` // from 1; stays as older ones go
	At    time.Time `json:"at"`
	Note  string    `json:"note,omitempty"`
	Kind  Kind      `json:"kind"`
	Main  int       `json:"main"` // which of Files shows
	Files []File    `json:"files"`
}

// Size is that of its files together.
func (v Version) Size() (n int64) {
	for _, f := range v.Files {
		n += f.Size
	}
	return n
}

// Result is what an agent published, its oldest version first; there's at
// least one.
type Result struct {
	ID       string    `json:"id"`
	Agent    string    `json:"agent"`
	Title    string    `json:"title"`
	Versions []Version `json:"versions"`
	// Seen is the newest version the user has looked at, 0 for none.
	Seen int `json:"seen,omitempty"`
}

// Last is the newest version.
func (r Result) Last() Version {
	if len(r.Versions) == 0 {
		return Version{}
	}
	return r.Versions[len(r.Versions)-1]
}

// New says whether the user hasn't seen its newest version.
func (r Result) New() bool { return r.Seen < r.Last().N }

// Version is version n, 0 the newest.
func (r Result) Version(n int) (Version, bool) {
	if n == 0 {
		return r.Last(), len(r.Versions) > 0
	}
	i := slices.IndexFunc(r.Versions, func(v Version) bool { return v.N == n })
	if i < 0 {
		return Version{}, false
	}
	return r.Versions[i], true
}

// ErrNone is a result that isn't there (any more).
var ErrNone = errors.New("there's no such result: it may have been deleted")

// Store is the results in a folder.
type Store struct {
	dir string
	now func() time.Time

	mu   sync.Mutex
	open []*upload // the oldest first
}

type upload struct {
	agent, id, dir string
	files          []File
	size           int64
}

// Open is the store in agentyard's folder home. What was on its way when the
// daemon last ended is thrown away.
func Open(home string, now func() time.Time) *Store {
	s := &Store{dir: filepath.Join(home, "results"), now: now}
	if es, err := os.ReadDir(s.dir); err == nil {
		for _, e := range es {
			if strings.HasPrefix(e.Name(), "new-") {
				_ = os.RemoveAll(filepath.Join(s.dir, e.Name()))
			}
		}
	}
	return s
}

var idRE = regexp.MustCompile(`^r-[1-9][0-9]{0,8}$`)

const record = "result.json"

// Add takes a part of a file of the version that agent is about to publish.
// The first part of the first file has upload "", and the answer names it. A
// file's parts come in order, and files one after the other. Of those an
// agent begins and never publishes, the oldest go.
func (s *Store) Add(agent, uploadID, name string, data []byte) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	if len(data) > MaxPart {
		return "", fmt.Errorf("a part of %s is %d bytes, over %d", name, len(data), MaxPart)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.upload(agent, uploadID)
	if uploadID == "" {
		if err := os.MkdirAll(s.dir, 0o700); err != nil {
			return "", err
		}
		dir, err := os.MkdirTemp(s.dir, "new-")
		if err != nil {
			return "", err
		}
		u = &upload{agent: agent, id: filepath.Base(dir), dir: dir}
		s.open = append(s.open, u)
		n, old := 0, (*upload)(nil)
		for _, x := range slices.Backward(s.open) {
			if x.agent == agent {
				n, old = n+1, x
			}
		}
		if n > maxOpen {
			s.drop(old)
		}
	}
	if u == nil {
		return "", errLate
	}
	n := len(u.files) - 1
	if n < 0 || u.files[n].Name != name {
		if slices.ContainsFunc(u.files, func(f File) bool { return f.Name == name }) {
			return "", fmt.Errorf("%s came twice", name)
		}
		if len(u.files) == MaxFiles {
			return "", fmt.Errorf("it has over %d files: publish the few that matter", MaxFiles)
		}
		u.files = append(u.files, File{Name: name})
		n++
	}
	if u.size += int64(len(data)); u.size > MaxBytes {
		s.drop(u)
		return "", fmt.Errorf("it's over %d MB, the most a result can be", MaxBytes>>20)
	}
	f, err := os.OpenFile(filepath.Join(u.dir, strconv.Itoa(n)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		s.drop(u)
		return "", err
	}
	u.files[n].Size += int64(len(data))
	return u.id, nil
}

var errLate = errors.New("its files didn't all arrive, as agentyard restarted meanwhile: publish it again")

// upload is what agent has under way as id, or nil. s.mu is held.
func (s *Store) upload(agent, id string) *upload {
	for _, u := range s.open {
		if u.agent == agent && u.id == id {
			return u
		}
	}
	return nil
}

// drop throws away what's left of an upload. s.mu is held.
func (s *Store) drop(u *upload) {
	_ = os.RemoveAll(u.dir)
	s.open = slices.DeleteFunc(s.open, func(x *upload) bool { return x == u })
}

// Meta is what an agent says of what it publishes.
type Meta struct {
	Title  string // may be "" for a new version: it stays
	Note   string // what it is, or what changed
	Main   string // the file that shows; "" picks one
	Update string // the result it's a new version of; "" for a new one
}

// Publish makes the files that agent sent a result, or the next version of
// one of its own.
func (s *Store) Publish(agent, uploadID string, m Meta) (Result, error) {
	m.Title, m.Note = oneLine(m.Title, maxTitle), oneLine(m.Note, maxNote)
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.upload(agent, uploadID)
	if u == nil {
		return Result{}, errLate
	}
	defer s.drop(u) // gone already if all went well
	main, err := pick(u.files, m.Main)
	if err != nil {
		return Result{}, err
	}
	var r Result
	if m.Update != "" {
		if r, err = s.get(m.Update); err != nil || r.Agent != agent {
			return Result{}, fmt.Errorf("you have no result %s to update: result_list has yours", m.Update)
		}
		if m.Title != "" {
			r.Title = m.Title
		}
	} else {
		if m.Title == "" {
			return Result{}, errors.New("give it a title")
		}
		n, err := s.next()
		if err != nil {
			return Result{}, err
		}
		r = Result{ID: "r-" + strconv.Itoa(n), Agent: agent, Title: m.Title}
	}
	v := Version{N: r.Last().N + 1, At: s.now().UTC(), Note: m.Note, Main: main, Files: u.files}
	v.Kind = kindOf(u.files[main], filepath.Join(u.dir, strconv.Itoa(main)))
	dir := filepath.Join(s.dir, r.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Result{}, err
	}
	to := filepath.Join(dir, "v"+strconv.Itoa(v.N))
	if err := os.RemoveAll(to); err != nil { // one whose record was never written
		return Result{}, err
	}
	if err := sys.MoveNew(u.dir, to); err != nil {
		return Result{}, err
	}
	r.Versions = append(r.Versions, v)
	var old []Version
	if n := len(r.Versions) - MaxVersions; n > 0 {
		old, r.Versions = r.Versions[:n], slices.Clone(r.Versions[n:])
	}
	if err := s.write(r); err != nil {
		_ = os.RemoveAll(to)
		return Result{}, err
	}
	for _, v := range old {
		_ = os.RemoveAll(filepath.Join(dir, "v"+strconv.Itoa(v.N)))
	}
	return r, nil
}

// next is a number no result has had. s.mu is held.
func (s *Store) next() (int, error) {
	file := filepath.Join(s.dir, "last")
	b, _ := os.ReadFile(file)
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	es, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	for _, e := range es { // should the number be lost
		if k, err := strconv.Atoi(strings.TrimPrefix(e.Name(), "r-")); err == nil && idRE.MatchString(e.Name()) {
			n = max(n, k)
		}
	}
	n++
	return n, sys.WriteAtomic(file, []byte(strconv.Itoa(n)+"\n"), 0o600)
}

func (s *Store) write(r Result) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return sys.WriteAtomic(filepath.Join(s.dir, r.ID, record), append(b, '\n'), 0o600)
}

func (s *Store) get(id string) (Result, error) {
	if !idRE.MatchString(id) {
		return Result{}, ErrNone
	}
	b, err := os.ReadFile(filepath.Join(s.dir, id, record))
	if errors.Is(err, fs.ErrNotExist) {
		return Result{}, ErrNone
	} else if err != nil {
		return Result{}, err
	}
	var r Result
	if err := json.Unmarshal(b, &r); err != nil {
		return Result{}, fmt.Errorf("%s's record is broken: %w", id, err)
	}
	if r.ID != id || len(r.Versions) == 0 {
		return Result{}, fmt.Errorf("%s's record is broken", id)
	}
	return r, nil
}

// Get is one result.
func (s *Store) Get(id string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(id)
}

// List is every result, the one last published first. One whose record is
// broken is left out, and the rest still show.
func (s *Store) List() ([]Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	es, err := os.ReadDir(s.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out := []Result{}
	for _, e := range es {
		if r, err := s.get(e.Name()); err == nil {
			out = append(out, r)
		}
	}
	Sort(out)
	return out, nil
}

// Sort puts the one last published first.
func Sort(rs []Result) {
	slices.SortStableFunc(rs, func(a, b Result) int { return b.Last().At.Compare(a.Last().At) })
}

// Read is up to MaxPart bytes of a file of a version (0: the newest) from off
// on, and the file's size.
func (s *Store) Read(id string, version, file int, off int64) ([]byte, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return nil, 0, err
	}
	v, ok := r.Version(version)
	if !ok || file < 0 || file >= len(v.Files) || off < 0 {
		return nil, 0, ErrNone
	}
	f, err := os.Open(filepath.Join(s.dir, id, "v"+strconv.Itoa(v.N), strconv.Itoa(file)))
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	b := make([]byte, min(MaxPart, max(0, v.Files[file].Size-off)))
	n, err := f.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, err
	}
	return b[:n], v.Files[file].Size, nil
}

// See notes that the user looked at a version.
func (s *Store) See(id string, version int) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return Result{}, err
	}
	if v := min(version, r.Last().N); v > r.Seen {
		r.Seen = v
		err = s.write(r)
	}
	return r, err
}

// Delete deletes a result, all its versions, and says what it was.
func (s *Store) Delete(id string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	if err != nil {
		return r, err
	}
	dir := filepath.Join(s.dir, id)
	// The record first: without it the rest is no result.
	if err := os.Remove(filepath.Join(dir, record)); err != nil {
		return r, err
	}
	return r, os.RemoveAll(dir)
}

// checkName refuses a name that isn't a plain path under the version: they
// become a page's addresses and the names in a zip.
func checkName(name string) error {
	if !fs.ValidPath(name) || name == "." || len(name) > maxName || strings.ContainsAny(name, `\:`) || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("%q can't be a file's name in a result", name)
	}
	return nil
}

// pick is which file shows.
func pick(fs []File, want string) (int, error) {
	if len(fs) == 0 {
		return 0, errors.New("it has no files")
	}
	at := func(name string) int {
		return slices.IndexFunc(fs, func(f File) bool { return strings.EqualFold(f.Name, name) })
	}
	if want != "" {
		if i := at(path.Clean(want)); i >= 0 {
			return i, nil
		}
		return 0, fmt.Errorf("main is %s, and there's no such file in it", want)
	}
	if len(fs) == 1 {
		return 0, nil
	}
	for _, name := range []string{"index.html", "index.htm", "index.md", "report.html", "report.md", "report.pdf", "readme.md"} {
		if i := at(name); i >= 0 {
			return i, nil
		}
	}
	return 0, errors.New("it's a folder of several files with no index.html or index.md: say with main which one to show first")
}

func kindOf(f File, file string) Kind {
	switch strings.ToLower(path.Ext(f.Name)) {
	case ".md", ".markdown":
		return textOr(Markdown, f, file)
	case ".html", ".htm", ".svg", ".webp": // the last is one the app itself can't draw
		return Page
	case ".png", ".jpg", ".jpeg", ".gif":
		return Picture
	case ".pdf":
		return PDF
	case ".csv", ".tsv":
		return textOr(Table, f, file)
	}
	return textOr(Text, f, file)
}

// textOr is k for a file that is text and not too long to show.
func textOr(k Kind, f File, file string) Kind {
	if f.Size > maxText {
		return Other
	}
	b, err := os.ReadFile(file)
	if err != nil || !utf8.Valid(b) || slices.Contains(b, 0) {
		return Other
	}
	return k
}

// oneLine is s without what a line of text can't show, and not too long.
func oneLine(s string, most int) string {
	s = strings.ToValidUTF8(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s), "")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= most {
		return s
	}
	n := most - len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimSpace(s[:n]) + "…"
}
