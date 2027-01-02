// Package projectfs is the app's editor's way into a project's folder:
// list a directory, read, write and stat a file, by a path relative to
// the folder. It's the user's, through the daemon's control socket (and
// over a link, for a project on another machine); no agent reaches it.
//
// Every path stays inside the folder. One that's absolute or has a ".."
// is refused, and so is one that a symlink takes out of it: the deepest
// part of the path that exists is resolved (filepath.EvalSymlinks), and
// what it resolves to must be under the folder's own real path. The
// calls then work on that real path through an os.Root of the folder, so
// a symlink swapped in between the check and the call can't reach out
// either. A write replaces the file in one step (a temp file beside it,
// then a rename), keeps its mode, and creates nothing outside.
//
// Paths in the API use forward slashes on every OS; they're converted
// here.
package projectfs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/sys"
)

// MaxEncoded is the most a file's text may take once encoded as a JSON
// string (EncodedSize), so the editor can open and save it: a file
// travels whole in one message, to the app and back, and a message is at
// most wire.DefaultMaxLine (16 MB). The rest leaves room for the message
// around it.
const MaxEncoded = 12 << 20

// EncodedSize is the length of s as a JSON string, as encoding/json
// writes it (which the wire uses): quotes, backslashes and \b \f \n \r \t
// take two bytes, other control characters, <, >, &, U+2028 and U+2029
// six, a byte that isn't UTF-8 three (it becomes U+FFFD), the rest as
// they are, plus the two quotes.
func EncodedSize(s string) int {
	n := 2
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			switch {
			case b == '"' || b == '\\' || b == '\b' || b == '\f' || b == '\n' || b == '\r' || b == '\t':
				n += 2
			case b < 0x20 || b == '<' || b == '>' || b == '&':
				n += 6
			default:
				n++
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && w == 1:
			n += 3
		case r == '\u2028' || r == '\u2029':
			n += 6
		default:
			n += w
		}
		i += w
	}
	return n
}

// TooLarge is why s can't travel to or from the editor, or "".
func TooLarge(s string) string {
	if n := EncodedSize(s); n > MaxEncoded {
		return fmt.Sprintf("too large for the editor (%s as sent, over %s)", size(int64(n)), size(MaxEncoded))
	}
	return ""
}

// MaxEntries is the most entries a listing returns.
const MaxEntries = 5000

// Entry is one name in a directory.
type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"` // a directory, or a symlink to one inside the folder
	// Link: a symlink. One that leads out of the folder, or nowhere, has
	// Outside set and can't be opened.
	Link bool `json:"link,omitempty"`
	// A submodule of a branch that's looked at has Outside, and no Link.
	Outside bool  `json:"outside,omitempty"`
	Size    int64 `json:"size"`
}

// List is a directory's entries: directories first, then files, each by
// name; .git left out.
type List struct {
	Path      string  `json:"path"`
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated,omitempty"` // more than MaxEntries
}

// Stat is what the editor watches a file by.
type Stat struct {
	Path   string    `json:"path"`
	Exists bool      `json:"exists"`
	Size   int64     `json:"size"`
	Mtime  time.Time `json:"mtime"`
	// ID is the content's own name in git, for a file of a branch that's
	// looked at: it has no Mtime.
	ID string `json:"id,omitempty"`
}

// File is a file's text, with its stat when it was read.
type File struct {
	Stat
	Content string `json:"content"`
}

// ErrConflict is a write whose file changed on disk since the editor
// read it.
var ErrConflict = errors.New("the file changed on disk since it was opened")

// FS is one project folder.
type FS struct {
	root string // the folder's real path
	top  string // what the files are opened through: root, or a folder around it
}

// Open is folder (absolute) as an FS.
func Open(folder string) (*FS, error) {
	if !filepath.IsAbs(folder) {
		return nil, fmt.Errorf("the project folder %s isn't an absolute path", folder)
	}
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, fmt.Errorf("the project folder: %w", err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("the project folder: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("the project folder %s isn't a folder", folder)
	}
	return &FS{root: real, top: real}, nil
}

// OpenIn is the folder rel of a project's folder as an FS. Its files are
// opened through the project's: whoever can write there can put a link in the
// folder's place, and it still leads nowhere else.
func OpenIn(folder, rel string) (*FS, error) {
	f, err := Open(folder)
	if err != nil {
		return nil, err
	}
	return f.In(rel)
}

// In is a folder of f as an FS, opened through f's.
func (f *FS) In(rel string) (*FS, error) {
	real, shown, err := f.resolve(rel)
	if err != nil {
		return nil, err
	}
	root, err := f.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if fi, err := root.Stat(real); err != nil {
		return nil, fmt.Errorf("%s: %w", shown, unwrapPath(err))
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s isn't a folder", shown)
	}
	return &FS{root: filepath.Join(f.top, real), top: f.top}, nil
}

// Within is p's path in folder, if it's in it (links resolved, for what's
// there of them).
func Within(folder, p string) (rel string, ok bool) {
	in := func(folder, p string) (string, bool) {
		if !within(folder, p) {
			return "", false
		}
		r, err := filepath.Rel(folder, p)
		return filepath.ToSlash(r), err == nil
	}
	if rel, ok := in(folder, p); ok {
		return rel, true
	}
	a, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", false
	}
	if b, err := filepath.EvalSymlinks(p); err == nil {
		p = b
	}
	return in(a, p)
}

// clean checks a path from the API and gives its parts ("" or "." is the
// folder itself: no parts).
func clean(rel string) ([]string, error) {
	if strings.ContainsRune(rel, 0) {
		return nil, errors.New("a path can't have a NUL in it")
	}
	if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return nil, fmt.Errorf("%s: paths are relative to the project's folder", rel)
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(rel, `\:`) {
		return nil, fmt.Errorf("%s: paths use forward slashes, and no colons", rel)
	}
	var parts []string
	for p := range strings.SplitSeq(rel, "/") {
		switch p {
		case "", ".":
		case "..":
			return nil, fmt.Errorf("%s: a path can't go up out of the project's folder (..)", rel)
		default:
			parts = append(parts, p)
		}
	}
	return parts, nil
}

// within says whether p is root or under it.
func within(root, p string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r)
}

// resolve is rel's real path under the folder, relative to top (in the
// OS's separators; "." for the folder itself), and rel cleaned (forward
// slashes) for answers.
func (f *FS) resolve(rel string) (real, shown string, err error) {
	parts, err := clean(rel)
	if err != nil {
		return "", "", err
	}
	shown = path.Join(parts...)
	if parts, err = f.onDisk(parts); err != nil {
		return "", "", err
	}
	full := filepath.Join(append([]string{f.root}, parts...)...)
	// The deepest part that exists, resolved; the rest is appended as is
	// (it doesn't exist, so it holds no symlink).
	have, rest := full, ""
	for {
		if _, err := os.Lstat(have); err == nil {
			break
		}
		parent := filepath.Dir(have)
		if parent == have || !within(f.root, parent) {
			return "", "", fmt.Errorf("%s: the project's folder is gone", shown)
		}
		rest = filepath.Join(filepath.Base(have), rest)
		have = parent
	}
	r, err := filepath.EvalSymlinks(have)
	if err != nil {
		return "", "", fmt.Errorf("%s: a symlink that leads nowhere: %v", shown, unwrapPath(err))
	}
	if rest != "" {
		r = filepath.Join(r, rest)
	}
	if !within(f.root, r) {
		return "", "", fmt.Errorf("%s: a symlink leads out of the project's folder", shown)
	}
	out, err := filepath.Rel(f.top, r)
	if err != nil {
		return "", "", err
	}
	return out, shown, nil
}

// onDisk puts back names that aren't UTF-8 (Linux has them): JSON has no such
// bytes, so the app was given U+FFFD for each. Two that look the same are
// refused, so neither is taken for the other.
func (f *FS) onDisk(parts []string) ([]string, error) {
	at := f.root
	for i, p := range parts {
		if strings.ContainsRune(p, utf8.RuneError) {
			if _, err := os.Lstat(filepath.Join(at, p)); err != nil {
				in, err := filepath.EvalSymlinks(at)
				if err != nil || !within(f.root, in) {
					return parts, nil // what follows says it
				}
				des, err := os.ReadDir(in)
				if err != nil {
					return parts, nil
				}
				found := shownAs(des, p)
				if len(found) > 1 {
					return nil, fmt.Errorf("%d names show as %s: they aren't UTF-8. Use a terminal for them", len(found), path.Join(parts[:i+1]...))
				}
				if len(found) == 1 {
					parts = slices.Clone(parts)
					parts[i] = found[0]
				}
			}
		}
		at = filepath.Join(at, parts[i])
	}
	return parts, nil
}

// shownAs are the names that aren't UTF-8 which JSON makes name of.
func shownAs[E interface{ Name() string }](des []E, name string) (out []string) {
	for _, de := range des {
		if n := de.Name(); !utf8.ValidString(n) && string([]rune(n)) == name {
			out = append(out, n)
		}
	}
	return out
}

// unwrapPath is an fs error without the path (which may be outside).
func unwrapPath(err error) error {
	if errors.Is(err, sys.ErrInUse) {
		return sys.ErrInUse
	}
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}
	if le, ok := errors.AsType[*os.LinkError](err); ok {
		return le.Err
	}
	return err
}

func (f *FS) openRoot() (*os.Root, error) { return os.OpenRoot(f.top) }

// List lists a directory.
func (f *FS) List(rel string) (List, error) {
	real, shown, err := f.resolve(rel)
	if err != nil {
		return List{}, err
	}
	root, err := f.openRoot()
	if err != nil {
		return List{}, err
	}
	defer root.Close()
	d, err := root.OpenFile(real, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return List{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	defer d.Close()
	des, err := d.ReadDir(-1)
	if err != nil {
		return List{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	out := List{Path: shown, Entries: []Entry{}}
	for _, de := range des {
		name := de.Name()
		if name == ".git" {
			continue
		}
		e := Entry{Name: name, Dir: de.IsDir()}
		if fi, err := de.Info(); err == nil && fi.Mode().IsRegular() {
			e.Size = fi.Size()
		}
		if de.Type()&fs.ModeSymlink != 0 {
			e.Link = true
			// Where it leads, if that's inside the folder.
			// (Its target is resolved here: os.Root takes no absolute links.)
			if to, _, err := f.resolve(path.Join(shown, name)); err != nil {
				e.Outside = true
			} else if fi, err := root.Stat(to); err == nil {
				e.Dir = fi.IsDir()
				if fi.Mode().IsRegular() {
					e.Size = fi.Size()
				}
			} else {
				e.Outside = true
			}
		}
		out.Entries = append(out.Entries, e)
	}
	Sort(&out)
	return out, nil
}

// Sort puts a listing in its order, and cuts it to MaxEntries.
func Sort(out *List) {
	slices.SortFunc(out.Entries, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(out.Entries) > MaxEntries {
		out.Entries, out.Truncated = out.Entries[:MaxEntries], true
	}
}

// Stat is a file's size and mtime; one that isn't there has Exists false.
func (f *FS) Stat(rel string) (Stat, error) {
	real, shown, err := f.resolve(rel)
	if err != nil {
		return Stat{}, err
	}
	root, err := f.openRoot()
	if err != nil {
		return Stat{}, err
	}
	defer root.Close()
	fi, err := root.Stat(real)
	if errors.Is(err, fs.ErrNotExist) {
		return Stat{Path: shown}, nil
	}
	if err != nil {
		return Stat{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	return statOf(shown, fi), nil
}

func statOf(shown string, fi fs.FileInfo) Stat {
	return Stat{Path: shown, Exists: true, Size: fi.Size(), Mtime: fi.ModTime().UTC()}
}

// Read reads a text file: one that fits in MaxEncoded once encoded, with
// no NUL bytes, UTF-8.
func (f *FS) Read(rel string) (File, error) {
	real, shown, err := f.resolve(rel)
	if err != nil {
		return File{}, err
	}
	root, err := f.openRoot()
	if err != nil {
		return File{}, err
	}
	defer root.Close()
	// Opening a named pipe would wait for its writer, for ever.
	if fi, err := root.Stat(real); err == nil && !fi.IsDir() && !fi.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s isn't a regular file", shown)
	}
	fh, err := root.OpenFile(real, os.O_RDONLY|nonblock, 0) // it may have become one since
	if err != nil {
		return File{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	defer fh.Close()
	fi, err := fh.Stat()
	if err != nil {
		return File{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	if fi.IsDir() {
		return File{}, fmt.Errorf("%s is a folder", shown)
	}
	if !fi.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s isn't a regular file", shown)
	}
	// Encoding never shrinks a file, so one over MaxEncoded can't fit.
	if err := Fits(shown, fi.Size()); err != nil {
		return File{}, err
	}
	data, err := io.ReadAll(io.LimitReader(fh, MaxEncoded+1)) // it may grow as it's read
	if err != nil {
		return File{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	if len(data) > MaxEncoded {
		return File{}, fmt.Errorf("%s is too large to open here (over %s)", shown, size(MaxEncoded))
	}
	if err := Text(shown, data); err != nil {
		return File{}, err
	}
	st := statOf(shown, fi)
	st.Size = int64(len(data))
	return File{Stat: st, Content: string(data)}, nil
}

// Fits says why a file of n bytes isn't opened, if it's for its size.
func Fits(shown string, n int64) error {
	if n > MaxEncoded {
		return fmt.Errorf("%s is too large to open here (%s; the editor opens files up to %s)", shown, size(n), size(MaxEncoded))
	}
	return nil
}

// Text says why a file's content isn't opened as text, if it isn't.
func Text(shown string, data []byte) error {
	if bytes.IndexByte(data, 0) >= 0 {
		return fmt.Errorf("%s looks binary (it has NUL bytes), so it isn't opened as text", shown)
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("%s isn't UTF-8 text, so it isn't opened (saving it would change it)", shown)
	}
	if why := TooLarge(string(data)); why != "" {
		return fmt.Errorf("%s is %s: it has many characters that are escaped when sent", shown, why)
	}
	return nil
}

// Write replaces a file's content, keeping its mode (a new file is
// 0644, in a folder that must exist). With base set (Exists), the file
// must still have base's size and mtime, else ErrConflict: it changed on
// disk since the editor read it. With one that didn't exist, it still
// mustn't. A file its owner may not write isn't written: replacing it in
// one step would pass over that.
func (f *FS) Write(rel string, content []byte, base *Stat) (Stat, error) {
	real, shown, err := f.resolve(rel)
	if err != nil {
		return Stat{}, err
	}
	if real == "." {
		return Stat{}, errors.New("that's the project's folder, not a file")
	}
	root, err := f.openRoot()
	if err != nil {
		return Stat{}, err
	}
	defer root.Close()
	mode := fs.FileMode(0o644)
	fi, err := root.Stat(real)
	switch {
	case err == nil:
		if !fi.Mode().IsRegular() {
			return Stat{}, fmt.Errorf("%s isn't a regular file", shown)
		}
		mode = fi.Mode().Perm()
		if base != nil && (!base.Exists || fi.Size() != base.Size || !fi.ModTime().Equal(base.Mtime)) {
			return statOf(shown, fi), ErrConflict
		}
		if mode&0o200 == 0 {
			return Stat{}, fmt.Errorf("%s is read-only: make it writable first", shown)
		}
	case errors.Is(err, fs.ErrNotExist):
		if base != nil && base.Exists {
			return Stat{Path: shown}, ErrConflict // deleted since
		}
		if d, err := root.Stat(filepath.Dir(real)); err != nil || !d.IsDir() {
			return Stat{}, fmt.Errorf("%s: its folder isn't there", shown)
		}
	default:
		return Stat{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	if err := sys.WriteAtomicIn(root, real, content, mode); err != nil {
		return Stat{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	fi, err = root.Stat(real)
	if err != nil {
		return Stat{}, fmt.Errorf("%s: %v", shown, unwrapPath(err))
	}
	return statOf(shown, fi), nil
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
