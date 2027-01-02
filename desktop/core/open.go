package core

// What a click on a link or a path does, wherever it's shown: a terminal, a
// message, a result, a page. Agents write them, so a click opens and never
// runs; and a path is one of the place its agent runs in, which may be a
// sandbox or another machine: this computer's file of the same name is
// another file, and never opened for it.
//
//	web page, mail          the system's app for it
//	another scheme          that app too, after a question (Followed.Ask)
//	text of the project     the editor (Followed.Edit)
//	any other file, folder  the system's app for its kind
//	what would run          shown in its folder
//	not on this computer    a copy, of a project's file; else only a word
//
// Every click does one of these or says why not (Followed.Note).

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/projectfs"
)

// Link is what was clicked.
type Link struct {
	// Agent is whose text it's in, which says where its paths are; "" and
	// TheUser are this computer.
	Agent string
	// Text is the link or path as it's written, with a line (:12:5) or not.
	Text string
	// Or is what else may have been meant, where it can't be told from what's
	// on screen: the first path that's there counts.
	Or []string
	// Dir is the folder a relative path is of, "" for the project's own. One
	// in the project can be given as of /workspace, whatever it's called.
	Dir string
	// Look is the branch or worktree whose file it's in, when that's looked at
	// in the folder's place (vcs.Look): a path of the project is one there.
	Look string
}

// How is what to do with a path: a menu offers them all.
type How int

const (
	Click    How = iota // what's best for its kind
	InApp               // the system's app for its kind
	InEditor            // agentyard's editor
	InFolder            // show it in its folder
)

// Followed is what's left to do for the app once a link was followed.
type Followed struct {
	Edit *EditAt // show this file in the editor
	// Ask is a link that hands something to another app: ask the user, showing
	// it whole, and then call OpenAsked.
	Ask string
	// Note says why nothing opened, or what did in its place; Detail more.
	Note, Detail string

	missing bool // nothing is there
}

// EditAt is a place in a file of an agent's project.
type EditAt struct {
	Agent, Path string
	Line        int
	Look        string // as the link's
}

var (
	// scheme starts a link: two letters or more, so not a Windows drive,
	// before what isn't a :line.
	scheme = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+-]+):(?:[^0-9]|$)|^([A-Za-z][A-Za-z0-9+.-]+)://`)
	// server is this computer's address as a dev server prints it, without
	// its http://.
	server = regexp.MustCompile(`^(?:localhost|127\.0\.0\.1|\[::1\]):\d{2,5}(?:[/?#]|$)`)
)

func schemeOf(text string) string {
	m := scheme.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1] + m[2])
}

// IsPath says that a link is a path, or names one.
func IsPath(text string) bool {
	s := schemeOf(text)
	return text != "" && !strings.HasPrefix(text, "#") && (s == "" && !server.MatchString(text) || s == "file")
}

// WebLink is a link as its page's address, "" when it isn't one of the web.
func WebLink(text string) string {
	if server.MatchString(text) {
		text = "http://" + text
	}
	if !webURL(text) {
		return ""
	}
	return text
}

// maxAsk is the longest link that a question shows whole.
const maxAsk = 2048

// Follow does what a click on a link does, or a menu's item for it. It blocks.
func (c *Core) Follow(l Link, how How) (Followed, error) {
	l.Text = strings.TrimSpace(l.Text)
	if web := WebLink(l.Text); web != "" {
		return Followed{}, c.OpenURL(web)
	}
	if l.Text == "" || strings.ContainsFunc(l.Text, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return Followed{Note: "That isn't a link that opens"}, nil
	}
	switch s := schemeOf(l.Text); s {
	case "":
		return c.followPaths(l, "", how)
	case "file":
		path, host := fileURL(c.goos(), l.Text)
		l.Text = path
		return c.followPaths(l, host, how)
	case "http", "https", "javascript", "vbscript", "data", "blob", "about", "view-source":
		return Followed{Note: "That isn't a link that opens", Detail: l.Text}, nil
	case "mailto":
		return Followed{}, c.sys.OpenExternal(l.Text)
	}
	u, err := url.Parse(l.Text)
	if err != nil {
		return Followed{Note: "That isn't a link that opens", Detail: l.Text}, nil
	}
	if ask := u.String(); len(ask) <= maxAsk { // what isn't plain ASCII shows escaped
		return Followed{Ask: ask}, nil
	}
	return Followed{Note: "That link isn't opened", Detail: "It's for another app, and too long to show you whole first."}, nil
}

// OpenAsked opens a link that Follow had asked about, once the user said yes.
func (c *Core) OpenAsked(link string) error {
	switch schemeOf(link) {
	case "", "file", "javascript", "vbscript", "data", "blob", "about", "view-source":
		return errors.New("that isn't a link for another app")
	}
	return c.sys.OpenExternal(link)
}

// InProject says whether a path looks like one of its agent's project, which
// the editor may open: for a menu, so it looks at nothing.
func (c *Core) InProject(l Link) bool {
	snap := c.Now()
	x := snap.Agent(l.Agent)
	if x == nil || x.Kind != "project" || x.Path == nil || *x.Path == "" {
		return false
	}
	text := l.Text
	if schemeOf(text) == "file" {
		text, _ = fileURL(c.goos(), text)
	}
	home := ""
	if x.Host == nil {
		home, _ = os.UserHomeDir()
	}
	text, _ = cutLine(text)
	rel, in := projectFile(text, l.Dir, *x.Path, home)
	e := ext(rel)
	return in && rel != "" && (!inApps[e] || asText[e])
}

// asText are the kinds of inApps that are text, which the editor shows too.
var asText = set("html htm xhtml svg ps eps ics vcf eml ai rtf")

func (c *Core) goos() string { return c.Info().OS }

// sniffed is how much of a file is read to see whether it's text.
const sniffed = 8 << 10

// followPaths opens the first of a link's paths that's there, and says of its
// own that it isn't when none is.
func (c *Core) followPaths(l Link, host string, how How) (Followed, error) {
	first, err := c.followPath(l, host, how)
	for _, or := range l.Or {
		if !first.missing || err != nil {
			break
		}
		if !IsPath(or) {
			continue
		}
		l.Text = or
		if o, err := c.followPath(l, host, how); err == nil && !o.missing {
			return o, nil
		}
	}
	first.missing = false
	return first, err
}

// followPath opens a path; host is the one that a file:// link named.
func (c *Core) followPath(l Link, host string, how How) (Followed, error) {
	p, known, err := c.place(l.Agent)
	switch {
	case !known:
		return Followed{Note: l.Agent + " isn't here any more", Detail: "So agentyard can't tell which computer this is on: " + l.Text}, nil
	case err != nil:
		return Followed{}, err
	}
	text, line := cutLine(l.Text)
	if p.box == "" && p.host == "" && !ours(host) {
		// A shell may have gone to another machine, by SSH.
		return Followed{Note: "That's on " + host, Detail: text + " isn't on this computer, so it can't be opened from here."}, nil
	}
	away := "" // a share that isn't looked at
	for _, s := range p.spots(text, l.Dir) {
		if s.project && l.Look != "" {
			if st, err := c.b.FileStat(c.ctx, p.agent, l.Look, s.rel); err != nil {
				return Followed{}, err
			} else if !st.Exists {
				continue
			}
			if how == InApp || how == InFolder {
				return Followed{Note: "Only the editor shows that", Detail: s.rel + " is as another branch or worktree has it."}, nil
			}
			return Followed{Edit: &EditAt{p.agent, s.rel, line, l.Look}}, nil
		}
		if s.project {
			o, ok, err := c.openProjects(p, s, line, how)
			if ok || err != nil {
				return o, err
			}
			if p.host != "" || p.box != "" {
				continue
			}
		}
		if s.path == "" {
			continue
		}
		if at := share(p.goos, s.path); at != "" && share(p.goos, p.project) != at {
			away = at
			continue
		}
		if _, err := os.Lstat(s.path); err != nil {
			continue
		}
		if s.within != "" && !inside(s.within, s.path) {
			return Followed{Note: "That's a link out of the folder", Detail: "It leads to something that " + p.agent + "'s " + p.box + " doesn't have: " + text}, nil
		}
		if how == InEditor {
			return Followed{Note: "The editor opens files of the project only", Detail: s.path}, nil
		}
		return c.openHere(s.path, how)
	}
	switch {
	case away != "":
		return Followed{Note: "That's on " + away, Detail: "agentyard opens nothing from a network share: a look at it would sign you in there. " + text}, nil
	case p.box != "" || p.host != "":
		if len(p.at(text, l.Dir)) > 0 { // it's of a folder that is here, or can be asked for
			return Followed{Note: "That isn't there", Detail: text, missing: true}, nil
		}
		return Followed{Note: "That's " + p.in(), Detail: "It can't be opened from here: " + text, missing: true}, nil
	}
	return Followed{Note: "That isn't there", Detail: text, missing: true}, nil
}

// inside says that path, with its links followed, is in dir.
func inside(dir, path string) bool {
	d, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	q, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(d, q)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// openProjects opens what's at s in the project. ok is false when nothing is.
func (c *Core) openProjects(p place, s spot, line int, how How) (o Followed, ok bool, err error) {
	edit := Followed{Edit: &EditAt{p.agent, s.rel, line, ""}}
	first, err := c.b.FilePart(c.ctx, p.agent, s.rel, 0, sniffed)
	if err != nil {
		if old := errOld(err); old && !inApps[ext(s.rel)] && how != InApp && how != InFolder {
			return edit, true, nil // the editor says what it can't show
		} else if p.host != "" || old {
			return Followed{}, true, err
		}
		if p.box != "" { // such as a link out of the folder
			return Followed{Note: "That can't be opened", Detail: err.Error()}, true, nil
		}
		return Followed{}, false, nil // the agent has this computer's files: so has the click
	}
	if !first.Exists {
		return Followed{}, false, nil
	}
	text := !first.Dir && first.Size <= projectfs.MaxEncoded && isText(first.Data, first.Size > int64(len(first.Data)))
	switch {
	case how == InEditor && !text:
		return Followed{Note: "The editor can't show that", Detail: s.rel + " isn't text."}, true, nil
	case how == InEditor, how == Click && text && (line > 0 || !inApps[ext(s.rel)]):
		return edit, true, nil
	case s.path != "":
		o, err := c.openHere(s.path, how)
		return o, true, err
	case how == InFolder, first.Dir:
		return Followed{Note: "That's on " + p.host, Detail: "Its folder can't be shown from here: " + cmpOr(s.rel, p.project)}, true, nil
	case runs(p.goos, pathpkg.Base(s.rel), 0):
		return Followed{Note: pathpkg.Base(s.rel) + " would run, not open", Detail: "So no copy of it is fetched. It's on " + p.host + ": " + s.rel}, true, nil
	}
	o, err = c.openCopy(p, s.rel, first)
	return o, true, err
}

// errOld says that the daemon asked is from before FilePart.
func errOld(err error) bool {
	return strings.Contains(err.Error(), "older than this") || strings.Contains(err.Error(), "unknown method")
}

// isText says that a file's first bytes are text; cut: there are more, so that
// they may end in the middle of a character.
func isText(b []byte, cut bool) bool {
	if bytes.IndexByte(b, 0) >= 0 {
		return false
	}
	for i := 0; cut && i < utf8.UTFMax && len(b) > 0 && !utf8.Valid(b); i++ {
		b = b[:len(b)-1]
	}
	return utf8.Valid(b)
}

// openHere opens a file or folder of this computer in the app for its kind,
// or shows it in its folder: when that's asked for, or when it would run.
func (c *Core) openHere(path string, how How) (Followed, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Followed{Note: "That isn't there", Detail: path + " is a link that leads nowhere."}, nil
	}
	if err != nil {
		return Followed{}, err
	}
	if how == InFolder {
		return Followed{}, c.sys.Reveal(path)
	}
	// What's judged is what opens: a link's name says nothing of it.
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	name, goos := filepath.Base(path), c.goos()
	there := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	switch {
	case !fi.IsDir() && !fi.Mode().IsRegular():
		return Followed{Note: "That isn't a file", Detail: path + " is a device or a pipe."}, nil
	case share(goos, real) != "" && share(goos, path) == "":
		return Followed{Note: "That's on " + share(goos, real), Detail: "It's a link to a network share, which agentyard doesn't open: " + path}, nil
	case runs(goos, name, fi.Mode()), runs(goos, filepath.Base(real), fi.Mode()), twin(goos, real, there), isAlias(real):
		return Followed{Note: name + " could run something", Detail: "So it's shown in its folder, not opened."}, c.sys.Reveal(path)
	}
	if fi.IsDir() && goos == "windows" {
		real = strings.TrimRight(real, `\`) + `\` // not the program of that name beside it
	}
	if err := c.sys.OpenPath(real); err != nil {
		if fi.IsDir() {
			return Followed{}, err
		}
		return Followed{Note: "No app here opens " + name, Detail: "So it's shown in its folder."}, c.sys.Reveal(path)
	}
	return Followed{}, nil
}

const (
	// maxCopy is the largest file that a click fetches from another machine.
	maxCopy = 256 << 20
	// copiesStay is how long a copy is kept.
	copiesStay = 7 * 24 * time.Hour
)

// openCopy fetches a file of a project on another machine and opens the copy,
// which can't be written: nobody should take it for the file.
func (c *Core) openCopy(p place, rel string, first control.FilePart) (Followed, error) {
	if first.Size > maxCopy {
		return Followed{Note: "That's too large to fetch", Detail: fmt.Sprintf("%s is on %s and has %d MB; a click fetches up to %d.", rel, p.host, first.Size>>20, maxCopy>>20)}, nil
	}
	dir, err := c.copies()
	if err != nil {
		return Followed{}, err
	}
	if dir, err = os.MkdirTemp(dir, "copy-"); err != nil {
		return Followed{}, err
	}
	path := filepath.Join(dir, copyName(pathpkg.Base(rel)))
	if err := c.fetch(p.agent, rel, path, first.Stat); err != nil {
		_ = os.RemoveAll(dir) // made just now, with at most this file in it
		return Followed{}, err
	}
	o, err := c.openHere(path, InApp)
	if o.Note == "" && err == nil {
		o = Followed{Note: "That's a copy of " + pathpkg.Base(rel), Detail: "The file itself is on " + p.host + ": nothing you change here gets there."}
	}
	return o, err
}

func (c *Core) fetch(agent, rel, to string, was control.FileStat) error {
	f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	for got := int64(0); ; {
		part, err := c.b.FilePart(c.ctx, agent, rel, got, 0)
		if err != nil {
			return err
		}
		if part.Size != was.Size || !part.Mtime.Equal(was.Mtime) || len(part.Data) == 0 && got < was.Size {
			return fmt.Errorf("%s changed while it was fetched: click it again", rel)
		}
		if _, err := f.Write(part.Data); err != nil {
			return err
		}
		if got += int64(len(part.Data)); got >= was.Size {
			break
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chmod(to, 0o400)
}

// copies is the folder of the copies, without those of more than a week ago.
func (c *Core) copies() (string, error) {
	dir := c.opts.StateDir
	if dir == "" {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "opened-copies")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	old, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range old {
		if fi, err := e.Info(); err == nil && e.IsDir() && strings.HasPrefix(e.Name(), "copy-") && time.Since(fi.ModTime()) > copiesStay {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	return dir, nil
}

// devices are names that Windows keeps for itself, whatever their extension.
var devices = regexp.MustCompile(`(?i)^(?:con|prn|aux|nul|com\d|lpt\d)(?:\.|$)`)

// copyName is a file's name from another system as one that each has.
func copyName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(name, ". ")
	if name == "" || devices.MatchString(name) {
		name = "_" + name
	}
	return name
}
