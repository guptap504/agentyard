package config

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/guptap504/agentyard/internal/sys"
)

// Spaces. On a machine you add, everything of yours is in one folder of the
// account there, ~/.agentyard-<id>: the binary, the daemon with its Rex
// server, the config, logins, agents' state and logs. ~/.agentyard there is
// the machine's owner's, and so is any other ~/.agentyard-<id>: two people
// who use one account, or an owner and someone who helps them, have a daemon
// each and see nothing of each other's agents. (They are kept apart, not
// protected from each other: whoever is logged in to the account can read
// all of it.)
//
// <id> is made once per agentyard home on your own computer and kept in
// <home>/id: random, short (a Unix socket's path is limited) and with
// nothing about you in it. The name to show people is in the folder's file.

// IDLen is how long an id is.
const IDLen = 6

const (
	idChars     = "abcdefghijklmnopqrstuvwxyz0123456789"
	spacePrefix = ".agentyard-"
	spaceFile   = "space.json"
	usedFile    = "used"
)

var (
	idPattern    = regexp.MustCompile(`^[a-z0-9]{6}$`)
	spacePattern = regexp.MustCompile(`^\.agentyard-[a-z0-9]{6}$`)
)

// ValidID reports whether s can be an id.
func ValidID(s string) bool { return idPattern.MatchString(s) }

// SpaceName is the name of id's folder, in the account's home folder.
func SpaceName(id string) string { return spacePrefix + id }

// ID is this agentyard home's id, made when it has none.
func ID(home string) (string, error) {
	file := filepath.Join(home, "id")
	read := func() (string, error) {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		s := strings.TrimSpace(string(b))
		if s != "" && !ValidID(s) {
			return "", fmt.Errorf("%s doesn't hold an id (%d lowercase letters and digits): put back what it held, or delete it for a new one", file, IDLen)
		}
		return s, nil
	}
	switch s, err := read(); {
	case s != "":
		return s, nil
	case err == nil: // empty: a disk that was full
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	id := newID()
	tmp, err := os.CreateTemp(home, ".id-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(id + "\n")
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", err
	}
	// The first of two that make one at once wins: a link doesn't replace.
	if err := os.Link(tmp.Name(), file); err != nil && !errors.Is(err, fs.ErrExist) {
		if err := os.Rename(tmp.Name(), file); err != nil { // no hard links on this disk
			return "", err
		}
	}
	s, err := read()
	if err == nil && s == "" {
		err = fmt.Errorf("%s is empty", file)
	}
	return s, err
}

func newID() string {
	b := make([]byte, IDLen)
	for i := range b {
		for {
			var r [1]byte
			_, _ = rand.Read(r[:])
			if int(r[0]) < 256/len(idChars)*len(idChars) { // every character as likely
				b[i] = idChars[int(r[0])%len(idChars)]
				break
			}
		}
	}
	return string(b)
}

// Space is what a space's own file says of it.
type Space struct {
	ID   string    `json:"id"`
	Made time.Time `json:"made"`
	// Computers are the ones that use it, its maker first.
	Computers []SpaceComputer `json:"computers"`
	// Leaving: its removal has begun. Nothing starts in it any more.
	Leaving bool `json:"leaving,omitempty"`
}

// SpaceComputer is a computer that uses a space.
type SpaceComputer struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"` // what it calls itself, for people
	Since time.Time `json:"since"`
}

// Names are the names of the computers that use it.
func (s Space) Names() []string {
	var out []string
	for _, c := range s.Computers {
		if !slices.Contains(out, c.Name) {
			out = append(out, c.Name)
		}
	}
	return out
}

// Uses reports whether the computer with id uses it.
func (s Space) Uses(id string) bool {
	return slices.ContainsFunc(s.Computers, func(c SpaceComputer) bool { return c.ID == id })
}

// SpaceID is the id of the space dir is ("" when it's none, as every
// agentyard home on one's own computer).
func SpaceID(dir string) string {
	name := filepath.Base(dir)
	if !spacePattern.MatchString(name) {
		return ""
	}
	if name == entered { // still so while it's deleted
		return strings.TrimPrefix(name, spacePrefix)
	}
	for _, f := range []string{spaceFile, filepath.Join("bin", binName())} {
		if fi, err := os.Lstat(filepath.Join(dir, f)); err == nil && fi.Mode().IsRegular() {
			return strings.TrimPrefix(name, spacePrefix)
		}
	}
	return ""
}

func binName() string {
	if runtime.GOOS == "windows" {
		return "agentyard.exe"
	}
	return "agentyard"
}

// SpaceOfBinary is the space whose agentyard exe is: one in
// ~/.agentyard-<id>/bin works on that folder and on no other.
func SpaceOfBinary(exe, userHome string) (dir string, ok bool) {
	at := func(p string) string {
		d := filepath.Dir(p)
		if n := filepath.Base(p); filepath.Base(d) != "bin" || n != binName() && !strings.HasPrefix(n, binName()+".old-") || !spacePattern.MatchString(filepath.Base(filepath.Dir(d))) {
			return ""
		}
		return filepath.Dir(d)
	}
	if exe == "" {
		return "", false
	}
	if dir = at(exe); dir == "" {
		r, err := filepath.EvalSymlinks(exe)
		if err != nil {
			return "", false
		}
		if dir = at(r); dir == "" {
			return "", false
		}
	}
	// As the account's own home folder spells it (/tmp and /private/tmp on
	// macOS): the sandboxes' names and the Rex server's go by the path.
	mine := filepath.Join(userHome, filepath.Base(dir))
	if a, err := os.Stat(mine); err == nil {
		if b, err := os.Stat(dir); err == nil && os.SameFile(a, b) {
			return mine, true
		}
	}
	return dir, true
}

// entered is the name of the space this process works on (EnterSpace).
var entered string

// EnterSpace makes this process work on the space its binary is in, if it's
// in one, whatever the account's own environment says: its shells may
// export AGENTYARD_HOME for the agentyard of its owner.
func EnterSpace(exe, userHome string) {
	dir, ok := SpaceOfBinary(exe, userHome)
	if !ok {
		return
	}
	entered = filepath.Base(dir)
	os.Setenv("AGENTYARD_HOME", dir)
	os.Unsetenv("AGENTYARD_REX_SERVER")
	os.Unsetenv("SMOLVM_DATA_DIR")
	if vms := SpaceVMs(dir); vms != "" {
		os.Setenv("SMOLVM_DATA_DIR", vms)
	}
	if runtime.GOOS == "linux" {
		// Rex's terminal descriptions, which setup puts in ~/.terminfo on
		// one's own computer. An empty entry is the system's own places.
		os.Setenv("TERMINFO_DIRS", SpaceTerminfo(dir)+":"+strings.TrimPrefix(os.Getenv("TERMINFO_DIRS"), SpaceTerminfo(dir)+":"))
	}
}

// SpaceVMs is where smolvm keeps a space's VMs, instead of in the account's
// cache folder. "": in that one after all, under names of the space's own,
// as the account's home folder has too long a path for the sockets below it.
func SpaceVMs(dir string) string {
	d := filepath.Join(dir, "vm")
	if runtime.GOOS != "windows" && len(d)+len("/Library/Caches/smolvm/vms/0123456789abcdef/credentials.sock") > 103 {
		return ""
	}
	return d
}

// SpaceTerminfo is where a space keeps Rex's terminal descriptions.
func SpaceTerminfo(dir string) string { return filepath.Join(dir, "runtime", "terminfo") }

// ToolsHome is the home folder that programs agentyard installs for its
// agents are installed in: the user's, or in a space its own.
func ToolsHome(dir, userHome string) string {
	if SpaceID(dir) == "" {
		return userHome
	}
	return filepath.Join(dir, "tools")
}

// InstallHome is the folder that agentyard's own copies of harnesses are
// installed in for this agentyard home's unisolated agents, a folder for
// each version: never the user's own, and no other home's agents use them.
func InstallHome(dir string) string { return filepath.Join(dir, "tools") }

// ReadSpace reads the file of the space dir is. It never follows a link: a
// folder or a file that is one isn't a space.
func ReadSpace(dir string) (Space, error) {
	var s Space
	name := filepath.Base(dir)
	if !spacePattern.MatchString(name) {
		return s, fmt.Errorf("%s isn't an agentyard folder of its own kind (%s…)", dir, spacePrefix)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return s, err
	}
	if !fi.IsDir() {
		return s, fmt.Errorf("%s isn't a folder but a link or a file", dir)
	}
	file := filepath.Join(dir, spaceFile)
	if fi, err = os.Lstat(file); err != nil {
		return s, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return s, fmt.Errorf("%s isn't a file agentyard wrote", file)
	}
	b, err := sys.ReadAtomic(file)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s: %w", file, err)
	}
	if spacePrefix+s.ID != name {
		return s, fmt.Errorf("%s is about another folder (%q)", file, spacePrefix+s.ID)
	}
	for i := range s.Computers {
		s.Computers[i].Name = CleanName(s.Computers[i].Name)
	}
	return s, nil
}

// WriteSpace writes the file of the space dir is.
func WriteSpace(dir string, s Space) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return sys.WriteAtomic(filepath.Join(dir, spaceFile), append(b, '\n'), 0o600)
}

// JoinSpace has the computer id, called name, use the space dir is, which
// is made if it isn't there.
func JoinSpace(dir, id, name string, now time.Time) (Space, error) {
	s, err := ReadSpace(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s = Space{ID: strings.TrimPrefix(filepath.Base(dir), spacePrefix), Made: now}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return s, err
		}
	case err != nil:
		return s, err
	case s.Leaving:
		return s, ErrLeaving
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return s, err
	}
	i := slices.IndexFunc(s.Computers, func(c SpaceComputer) bool { return c.ID == id })
	if i < 0 {
		s.Computers, i = append(s.Computers, SpaceComputer{ID: id, Since: now}), len(s.Computers)
	}
	s.Computers[i].Name = CleanName(name)
	return s, WriteSpace(dir, s)
}

// ErrLeaving: the space is being removed.
var ErrLeaving = errors.New("its removal was begun and didn't finish: remove the machine again to finish it, then add it")

// ErrNoSpace: the folder has a space's name and nothing says that it's one.
var ErrNoSpace = errors.New("it was removed from this machine: add the machine again")

// SpaceOpen says why no daemon may start in dir: a space that's being
// removed, or is gone. A program of it that still runs would make it again.
func SpaceOpen(dir string) error {
	if SpaceID(dir) == "" {
		return nil
	}
	switch s, err := ReadSpace(dir); {
	case errors.Is(err, fs.ErrNotExist):
		return ErrNoSpace
	case err == nil && s.Leaving:
		return ErrLeaving
	}
	return nil
}

// CleanName is a computer's name as it's shown: one line of it.
func CleanName(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "…"
	}
	if s == "" {
		s = "a computer without a name"
	}
	return s
}

// UseEvery is how often a space's daemon says that a computer is linked.
const UseEvery = 5 * time.Minute

// MarkUsed notes that dir, a space, is in use now, and whether a computer is
// linked to it.
func MarkUsed(dir string, linked bool) error {
	if SpaceID(dir) == "" {
		return nil
	}
	word := "away"
	if linked {
		word = "linked"
	}
	return sys.WriteAtomic(filepath.Join(dir, usedFile), []byte(word+"\n"), 0o600)
}

// LastUsed is when a space was last in use (its file's, when no daemon has
// said), and whether a computer is linked to it at now.
func LastUsed(dir string, now time.Time) (at time.Time, linked bool) {
	fi, err := os.Lstat(filepath.Join(dir, usedFile))
	if err != nil {
		if fi, err = os.Lstat(filepath.Join(dir, spaceFile)); err != nil {
			return time.Time{}, false
		}
		return fi.ModTime(), false
	}
	b, _ := sys.ReadAtomic(filepath.Join(dir, usedFile))
	return fi.ModTime(), strings.TrimSpace(string(b)) == "linked" && now.Sub(fi.ModTime()) < 2*UseEvery+time.Minute
}

// SpaceDirs are the folders in userHome named as spaces are.
func SpaceDirs(userHome string) []string {
	es, _ := os.ReadDir(userHome)
	var out []string
	for _, e := range es {
		if e.IsDir() && spacePattern.MatchString(e.Name()) {
			out = append(out, filepath.Join(userHome, e.Name()))
		}
	}
	return out
}

// RemoteSpaceID is the id of the space h's agentyard home is ("": the
// machine's own agentyard).
func (h Host) RemoteSpaceID() string {
	p := strings.TrimRight(strings.ReplaceAll(h.Home, `\`, "/"), "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		p = p[i+1:]
	}
	if !spacePattern.MatchString(p) {
		return ""
	}
	return strings.TrimPrefix(p, spacePrefix)
}

// SpaceSeen is a space on an account, as another agentyard there sees it:
// whose it is and when it was last in use, never what's in it.
type SpaceSeen struct {
	ID    string    `json:"id"`
	Names []string  `json:"names"` // of the computers that use it
	Used  time.Time `json:"used"`
	// Linked: a computer is linked to it now. Leaving: it's being removed.
	Linked  bool `json:"linked,omitempty"`
	Leaving bool `json:"leaving,omitempty"`
}

// SeeSpaces lists the spaces in userHome besides the one in except, the last
// used first.
func SeeSpaces(userHome, except string, now time.Time) []SpaceSeen {
	out := []SpaceSeen{}
	for _, d := range SpaceDirs(userHome) {
		s, err := ReadSpace(d)
		if err != nil || filepath.Base(d) == filepath.Base(except) {
			continue
		}
		at, linked := LastUsed(d, now)
		out = append(out, SpaceSeen{ID: s.ID, Names: s.Names(), Used: at, Linked: linked, Leaving: s.Leaving})
	}
	slices.SortStableFunc(out, func(a, b SpaceSeen) int { return b.Used.Compare(a.Used) })
	return out
}

// HasOwnHome reports whether the account has an agentyard of its owner's.
func HasOwnHome(userHome string) bool {
	_, err := os.Lstat(filepath.Join(userHome, ".agentyard", "mesh.yaml"))
	return err == nil
}

// LeaveSpace takes the computer id out of the space dir is, which stays, and
// returns the names of those that still use it.
func LeaveSpace(dir, id string) ([]string, error) {
	s, err := ReadSpace(dir)
	if err != nil {
		return nil, err
	}
	s.Computers = slices.DeleteFunc(s.Computers, func(c SpaceComputer) bool { return c.ID == id })
	return s.Names(), WriteSpace(dir, s)
}
