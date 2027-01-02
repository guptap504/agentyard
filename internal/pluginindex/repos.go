package pluginindex

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/sys"
)

// ReposFile, in an agentyard home, says which repositories the user gets
// plugins from besides agentyard's own.
const ReposFile = "repos.json"

// Repos are those for one kind of plugin. What's in several is the first
// one's, and agentyard's own comes last.
type Repos struct {
	Own []string `json:"own,omitempty"` // as Tidy gives them
	// NotOurs: what agentyard's own repository has isn't wanted.
	NotOurs bool `json:"not_ours,omitempty"`
}

type reposFile struct {
	Connectors Repos `json:"connectors,omitzero"`
	Harnesses  Repos `json:"harnesses,omitzero"`
	// Told are those of the computers that dial this machine, for the coding
	// agents that it has as they have them.
	Told map[string]Repos `json:"told,omitempty"`
}

func (f *reposFile) of(kind string) *Repos {
	if kind == Harness {
		return &f.Harnesses
	}
	return &f.Connectors
}

var reposMu sync.Mutex

func readRepos(home string) (f reposFile, err error) {
	if home == "" {
		return f, nil
	}
	b, err := sys.ReadAtomic(filepath.Join(home, ReposFile))
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	return f, err
}

func changeRepos(home string, change func(*reposFile) error) error {
	reposMu.Lock()
	defer reposMu.Unlock()
	f, err := readRepos(home)
	if err != nil {
		return fmt.Errorf("%s can't be read: %w", ReposFile, err)
	}
	if err := change(&f); err != nil {
		return err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return sys.WriteAtomic(filepath.Join(home, ReposFile), append(b, '\n'), 0o600)
}

// ReposOf are what the user chose for a kind in home.
func ReposOf(home, kind string) (Repos, error) {
	f, err := readRepos(home)
	return *f.of(kind), err
}

// SetRepos is ReposOf from now on.
func SetRepos(home, kind string, r Repos) error {
	return changeRepos(home, func(f *reposFile) error { *f.of(kind) = r; return nil })
}

// TellRepos has home also get coding agents from where the computer from does.
// A folder is only on that computer. It reports whether that's another than it
// was.
func TellRepos(home, from string, r Repos) (changed bool, err error) {
	r.Own = slices.DeleteFunc(slices.Clone(r.Own), func(at string) bool {
		t, err := Tidy(at)
		return err != nil || t != at || filepath.IsAbs(at)
	})
	if f, err := readRepos(home); err == nil {
		if was := f.Told[from]; was.NotOurs == r.NotOurs && slices.Equal(was.Own, r.Own) {
			return false, nil
		}
	}
	return true, changeRepos(home, func(f *reposFile) error {
		told := maps.Clone(f.Told)
		if told == nil {
			told = map[string]Repos{}
		}
		if told[from] = r; len(r.Own) == 0 && !r.NotOurs {
			delete(told, from)
		}
		f.Told = told
		return nil
	})
}

// Sources are the repositories that plugins of a kind come from in home, ours
// among them, in their order.
func Sources(home, kind, ours string) []string {
	f, err := readRepos(home)
	if err != nil {
		return []string{ours}
	}
	r := *f.of(kind)
	out, not := slices.Clone(r.Own), r.NotOurs
	if kind == Harness && len(f.Told) > 0 {
		all := true // who dials this machine and wants ours gets it
		for _, from := range slices.Sorted(maps.Keys(f.Told)) {
			out = append(out, f.Told[from].Own...)
			all = all && f.Told[from].NotOurs
		}
		not = not || all
	}
	if !not {
		out = append(out, ours)
	}
	seen := map[string]bool{}
	return slices.DeleteFunc(out, func(at string) bool {
		was := seen[at]
		seen[at] = true
		return was
	})
}

var (
	shortRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/\.?[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
	errRepo = errors.New("give a repository on GitHub, such as acme/agentyard-plugins, the https:// address of a list (index.json), or a folder")
)

const gitHub = "https://github.com/"

// Tidy is a repository as it's kept: https://github.com/owner/name, the address
// of a list, or the full path of a folder.
func Tidy(at string) (string, error) {
	at = strings.TrimSpace(at)
	if rest, ok := strings.CutPrefix(filepath.ToSlash(at), "~/"); ok {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		at = filepath.Join(user, filepath.FromSlash(rest))
	}
	if filepath.IsAbs(at) {
		return filepath.Clean(at), nil
	}
	short := at
	for _, p := range []string{gitHub, "http://github.com/", "https://www.github.com/", "www.github.com/", "github.com/", "git@github.com:", "ssh://git@github.com/"} {
		if rest, ok := strings.CutPrefix(at, p); ok { // what's after the name is a page of it
			if f := strings.SplitN(rest, "/", 3); len(f) > 1 {
				short = f[0] + "/" + f[1]
			}
			break
		}
	}
	if short = strings.TrimSuffix(strings.TrimRight(short, "/"), ".git"); shortRE.MatchString(short) {
		return gitHub + short, nil
	}
	u, err := url.Parse(at)
	if err != nil || !Secure(u) || u.User != nil || !strings.HasSuffix(u.Path, ".json") {
		return "", errRepo
	}
	return u.String(), nil
}

// ListOf is where the list of a repository is, as Tidy gives it: on GitHub, in
// the branch that its job publishes to. A folder's is the folder.
func ListOf(at string) string {
	if rest, ok := strings.CutPrefix(at, gitHub); ok && shortRE.MatchString(rest) {
		return "https://raw.githubusercontent.com/" + rest + "/published/" + Name
	}
	return at
}

// Called is how a repository is named to the user.
func Called(at string) string {
	if filepath.IsAbs(at) {
		return at
	}
	return strings.TrimPrefix(at, "https://")
}

// Repo is a repository and how it goes with it, for a UI.
type Repo struct {
	At    string `json:"at"`
	Ours  bool   `json:"ours,omitempty"` // agentyard's own
	Off   bool   `json:"off,omitempty"`  // of ours: NotOurs
	Has   int    `json:"has,omitempty"`
	Error string `json:"error,omitempty"`
}

// Explain says what to do about a repository whose list can't be got.
func Explain(at string, err error) error {
	if s, ok := errors.AsType[*StatusError](err); ok && strings.HasPrefix(s.Status, "404") && strings.HasPrefix(at, gitHub) {
		return fmt.Errorf("%s has published no list, or is private. Its job on GitHub makes the list, in a branch named published: in a copy of agentyard's repository, turn on Actions and run it once. For a private one, give the folder of your clone", Called(at))
	}
	return fmt.Errorf("%s: %w", Called(at), err)
}

// AddRepo has plugins of a kind come from at too, before those of agentyard's
// own repository, ours. check says what's wrong with it, by what it's kept as.
func AddRepo(home, kind, ours, at string, check func(at string) error) error {
	at, err := Tidy(at)
	if err != nil {
		return err
	}
	if at == ours {
		return changeRepos(home, func(f *reposFile) error { f.of(kind).NotOurs = false; return nil })
	}
	if r, err := ReposOf(home, kind); err == nil && slices.Contains(r.Own, at) {
		return fmt.Errorf("%s is there already", Called(at))
	}
	if err := check(at); err != nil {
		return err
	}
	return changeRepos(home, func(f *reposFile) error {
		if r := f.of(kind); !slices.Contains(r.Own, at) {
			r.Own = append(slices.Clone(r.Own), at)
		}
		return nil
	})
}

// DropRepo has none come from at any more. What the user has from it stays.
func DropRepo(home, kind, ours, at string) error {
	return changeRepos(home, func(f *reposFile) error {
		r := f.of(kind)
		if at == ours {
			r.NotOurs = true
			return nil
		}
		if !slices.Contains(r.Own, at) {
			return fmt.Errorf("%s isn't there", Called(at))
		}
		r.Own = slices.DeleteFunc(slices.Clone(r.Own), func(x string) bool { return x == at })
		return nil
	})
}

// All are those the user chose, in their order and ours with them, as now has
// those that were asked.
func (r Repos) All(ours string, now []Repo) (out []Repo) {
	for _, at := range append(slices.Clone(r.Own), ours) {
		x := Repo{At: at}
		if i := slices.IndexFunc(now, func(y Repo) bool { return y.At == at }); i >= 0 {
			x = now[i]
		}
		x.Ours = at == ours
		x.Off = x.Ours && r.NotOurs
		out = append(out, x)
	}
	return out
}
