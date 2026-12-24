// Package gitguard watches what in a project's .git can make the user's own
// git run a command on the host (PLAN.md §11 decision 8). An agent writes
// its project's .git (it commits there), so it can set core.fsmonitor, a
// filter driver or core.hooksPath, or add a hook, and the next git command
// the user runs in that folder on the Mac runs it. Read-only mounts can't
// stop that (spike P11): smolvm mounts only folders, and the agent
// can rename .git or write .git/commondir around any folder mount.
//
// Snapshot records the command-running config keys (from the repo's own
// config files and every file they include) and the hooks (name, mode,
// sha256) in the hooks folder and in core.hooksPath. Diff says what changed
// since an accepted snapshot. Neither ever runs a command the repo
// controls: config files are read with `git config --file … --no-includes`
// from outside any repo, with the system and global config turned off, and
// includes are followed here (all of them, whatever their condition).
package gitguard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/projectfs"
)

// State is one snapshot of a project folder's .git.
type State struct {
	Dir   string    `json:"dir"`
	Taken time.Time `json:"taken"`
	// Where git finds the repo. Each is something an agent can write to
	// point the user's git at config and hooks of its choosing.
	GitDir    string  `json:"git_dir,omitempty"`    // "" = no .git
	GitFile   string  `json:"git_file,omitempty"`   // .git is a file (or a link): what it says
	CommonDir string  `json:"common_dir,omitempty"` // .git/commondir: what it says
	Config    []Entry `json:"config"`
	Hooks     []Hook  `json:"hooks"`
	// Notes are things that couldn't be read. They aren't compared.
	Notes []string `json:"notes,omitempty"`
}

// Entry is one value of a watched config key.
type Entry struct {
	Key   string `json:"key"`   // as git names it: section and key lower-case, the subsection as written
	Value string `json:"value"` // "(unreadable: …)" for a file git can't parse
	File  string `json:"file"`  // the file it's in, relative to the project folder when inside it
}

// Hook is one entry in a hooks folder.
type Hook struct {
	Path   string `json:"path"`             // hooks/pre-commit (the repo's own), or the hooksPath folder's path
	Kind   string `json:"kind"`             // file, dir, symlink or other
	Mode   string `json:"mode"`             // permission bits, octal (0755)
	Exec   bool   `json:"exec"`             // git runs it (a file, executable)
	Target string `json:"target,omitempty"` // a symlink's target
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"` // the content (a symlink's target's)
}

// Runs reports whether git would run the hook: an executable file whose
// name is a hook name. No hook name has a dot, so pre-commit.sample and
// the like never run, executable or not.
func (h Hook) Runs() bool {
	return h.Exec && !strings.Contains(filepath.Base(h.Path), ".")
}

// executable reports whether git treats a hook file as executable. NTFS
// keeps no execute bit: Git for Windows runs any hook file there, and
// smolvm shows a Windows folder's files to a VM as mode 755, so on
// Windows every file is.
func executable(fi fs.FileInfo) bool {
	return runtime.GOOS == "windows" || fi.Mode().Perm()&0o111 != 0
}

// Options are Snapshot's settings.
type Options struct {
	Home string    // for ~/ in include paths and core.hooksPath ("": $HOME)
	Now  time.Time // the snapshot's time (zero: time.Now)
	Git  string    // the git binary ("": git)
	// Cache, if set, skips re-reading files that haven't changed since
	// the last snapshot that used it.
	Cache *Cache
}

// maxIncludeDepth is git's own limit on nested includes.
const maxIncludeDepth = 10

// maxModuleDepth is how deep .git/modules is searched for submodule repos
// (nested submodules live at modules/a/modules/b).
const maxModuleDepth = 6

// Snapshot records dir's .git with default options.
func Snapshot(ctx context.Context, dir string) (*State, error) {
	return SnapshotWith(ctx, dir, Options{})
}

// SnapshotWith records dir's .git: where the repo is, every watched config
// key in the repo's config files and their includes, and every hook. A
// folder with no .git is an empty snapshot, not an error: an agent's git
// init then shows up as a change.
func SnapshotWith(ctx context.Context, dir string, o Options) (*State, error) {
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.Git == "" {
		o.Git = "git"
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(abs); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("gitguard: %s is not a folder", abs)
	}
	s := &State{Dir: abs, Taken: o.Now, Config: []Entry{}, Hooks: []Hook{}}
	r := reader{ctx: ctx, o: o, s: s, seen: map[string]bool{}}
	gitDir, ok := r.gitDir()
	if !ok {
		return s, nil
	}
	common := gitDir
	if raw, err := projectfs.ReadSmallAt(filepath.Join(gitDir, "commondir"), 64<<10); err == nil {
		s.CommonDir = strings.TrimSpace(string(raw))
		common = resolve(gitDir, s.CommonDir, o.Home)
	}
	r.repo(gitDir, common, true)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	sortState(s)
	return s, nil
}

type reader struct {
	ctx  context.Context
	o    Options
	s    *State
	seen map[string]bool // config files read, so an include loop ends
}

// gitDir finds the repo's git dir: .git as a folder, or what a .git file
// (gitdir: X) or link names.
func (r *reader) gitDir() (string, bool) {
	p := filepath.Join(r.s.Dir, ".git")
	fi, err := os.Lstat(p)
	if err != nil {
		return "", false
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		t, _ := os.Readlink(p)
		r.s.GitFile = "link → " + t
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() {
			r.note(".git is a link to nothing usable: %s", t)
			return "", false
		}
		r.s.GitDir = r.show(p)
		return p, true
	case fi.IsDir():
		r.s.GitDir = ".git"
		return p, true
	case fi.Mode().IsRegular():
		raw, err := readSmall(p)
		if err != nil {
			r.note(".git: %v", err)
			return "", false
		}
		line := strings.TrimSpace(string(raw))
		r.s.GitFile = line
		target, ok := strings.CutPrefix(line, "gitdir:")
		if !ok {
			return "", false
		}
		gd := resolve(r.s.Dir, strings.TrimSpace(target), r.o.Home)
		r.s.GitDir = r.show(gd)
		return gd, true
	}
	return "", false
}

// repo reads one repo's config files and hooks: the hooks folder, and the
// core.hooksPath folder its config names. The main repo also has its
// config.worktree and its submodules under modules/ (git status in the
// project runs git in every submodule, which reads that submodule's config).
func (r *reader) repo(gitDir, common string, top bool) {
	from := len(r.s.Config)
	r.configFile(filepath.Join(common, "config"), 0)
	if top {
		// Read it whatever extensions.worktreeConfig says: an agent can set both.
		r.configFile(filepath.Join(gitDir, "config.worktree"), 0)
	}
	r.hooks(filepath.Join(common, "hooks"))
	// A relative hooksPath is relative to where hooks run: the work tree's
	// top (a submodule's is somewhere under the project; its own folder is
	// the closest guess that stays inside it).
	base := r.s.Dir
	if !top {
		base = common
	}
	for _, e := range r.s.Config[from:] {
		if e.Key == "core.hookspath" && e.Value != "" {
			r.hooks(resolve(base, e.Value, r.o.Home))
		}
	}
	if top {
		r.modules(filepath.Join(common, "modules"), 0)
	}
}

// modules reads every submodule repo under dir.
func (r *reader) modules(dir string, depth int) {
	if depth >= maxModuleDepth {
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if _, err := os.Stat(filepath.Join(p, "HEAD")); err == nil {
			r.repo(p, p, false)
			r.modules(filepath.Join(p, "modules"), depth+1)
			continue
		}
		r.modules(p, depth+1) // a submodule named a/b
	}
}

// configFile reads one config file's watched keys, then the files it
// includes, conditional or not.
func (r *reader) configFile(path string, depth int) {
	if depth > maxIncludeDepth || r.seen[path] {
		return
	}
	r.seen[path] = true
	fi, err := os.Stat(path)
	if err != nil {
		return // git skips a missing include too
	}
	show := r.show(path)
	if !fi.Mode().IsRegular() { // git would wait for a named pipe
		r.s.Config = append(r.s.Config, Entry{Key: "(unreadable)", Value: "not a regular file", File: show})
		r.note("%s: not a regular file", show)
		return
	}
	id, idOK := idOf(path)
	kvs, hit := r.o.Cache.getConfig(path, id)
	if !hit || !idOK {
		kvs, err = r.list(path)
		if err == nil && idOK {
			r.o.Cache.putConfig(path, id, kvs)
		}
	}
	if err != nil {
		r.s.Config = append(r.s.Config, Entry{Key: "(unreadable)", Value: err.Error(), File: show})
		r.note("%s: %v", show, err)
		return
	}
	var includes []string
	for _, kv := range kvs {
		if Watched(kv.Key, kv.Value) {
			r.s.Config = append(r.s.Config, Entry{Key: kv.Key, Value: kv.Value, File: show})
		}
		if isInclude(kv.Key) && kv.Value != "" {
			includes = append(includes, resolve(filepath.Dir(path), kv.Value, r.o.Home))
		}
	}
	for _, inc := range includes {
		r.configFile(inc, depth+1)
	}
}

type keyValue struct{ Key, Value string }

// list runs git config --list on one file, without includes, from outside
// any repo and with no system or global config: it only reads that file.
func (r *reader) list(path string) ([]keyValue, error) {
	cmd := proc.CommandContext(r.ctx, r.o.Git, "config", "--file", path, "--no-includes", "--list", "-z")
	cmd.Dir = "/"
	cmd.Env = cleanEnv()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(strings.TrimPrefix(msg, "fatal: "))
	}
	var kvs []keyValue
	for rec := range strings.SplitSeq(out.String(), "\x00") {
		if rec == "" {
			continue
		}
		k, v, _ := strings.Cut(rec, "\n") // a key with no value (a bare "key") has no newline
		kvs = append(kvs, keyValue{Key: k, Value: v})
	}
	return kvs, nil
}

// cleanEnv is the environment for git config: no GIT_* variables (they
// could point it at another repo or add config), no system or global
// config.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CEILING_DIRECTORIES=/")
}

// hooks records every entry of one hooks folder (not its subfolders: git
// doesn't look there).
func (r *reader) hooks(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			r.note("%s: %v", r.show(dir), err)
		}
		return
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		h := Hook{Path: r.show(p)}
		if r.hasHook(h.Path) {
			continue
		}
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		h.Mode = fmt.Sprintf("%04o", fi.Mode().Perm())
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			h.Kind = "symlink"
			h.Target, _ = os.Readlink(p)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				h.Size, h.Exec = st.Size(), executable(st)
				h.SHA256 = r.hash(p)
			}
		case fi.IsDir():
			h.Kind = "dir"
		case fi.Mode().IsRegular():
			h.Kind = "file"
			h.Size, h.Exec = fi.Size(), executable(fi)
			h.SHA256 = r.hash(p)
		default:
			h.Kind = "other"
		}
		r.s.Hooks = append(r.s.Hooks, h)
	}
}

func (r *reader) hasHook(path string) bool {
	for _, h := range r.s.Hooks {
		if h.Path == path {
			return true
		}
	}
	return false
}

func (r *reader) note(format string, args ...any) {
	r.s.Notes = append(r.s.Notes, fmt.Sprintf(format, args...))
}

// show is how a path is named: relative to the project folder when inside
// it, with ~ for the home folder otherwise.
func (r *reader) show(p string) string {
	if rel, err := filepath.Rel(r.s.Dir, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return underHome(p, r.o.Home)
}

// underHome is p with ~/ for the home folder, when it's in it (~/ on
// Windows too).
func underHome(p, home string) string {
	sep := string(filepath.Separator)
	if h := strings.TrimSuffix(home, sep); h != "" {
		if rest, ok := strings.CutPrefix(p, h+sep); ok {
			return "~/" + filepath.ToSlash(rest)
		}
	}
	return p
}

// resolve is a path as git reads it in a config value or a .git file: ~/
// is the home folder, a relative path is relative to base.
func resolve(base, p, home string) string {
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

func readSmall(p string) ([]byte, error) { return projectfs.ReadSmallAt(p, 64<<10) }

// hash is hashFile through the cache.
func (r *reader) hash(p string) string {
	id, ok := idOf(p)
	if h, hit := r.o.Cache.getHash(p, id); hit && ok {
		return h
	}
	h := hashFile(p)
	if ok && h != "" {
		r.o.Cache.putHash(p, id, h)
	}
	return h
}

// hashFile is a file's sha256 (of its first 64 MiB: hooks are small).
func hashFile(p string) string {
	f, err := projectfs.OpenRegular(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, 64<<20)); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sortState(s *State) {
	// Config keeps git's order within a file (it matters for multi-valued
	// keys); files are in the order they were read.
	sort.SliceStable(s.Hooks, func(i, j int) bool { return s.Hooks[i].Path < s.Hooks[j].Path })
}

// Fingerprint identifies what a snapshot says (not when it was taken):
// equal fingerprints, nothing to report.
func (s *State) Fingerprint() string {
	if s == nil {
		return ""
	}
	raw, _ := json.Marshal(struct {
		GitDir, GitFile, CommonDir string
		Config                     []Entry
		Hooks                      []Hook
	}{s.GitDir, s.GitFile, s.CommonDir, s.Config, s.Hooks})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

// Count is a one-line account of what a snapshot holds.
func (s *State) Count() string {
	if s == nil || s.GitDir == "" {
		return "no .git"
	}
	run := 0
	for _, h := range s.Hooks {
		if h.Runs() {
			run++
		}
	}
	return fmt.Sprintf("%d command-running config value(s), %d hook(s) git would run", len(s.Config), run)
}

// Truncate cuts s to n runes on one line, ending in … when cut.
func Truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:max(n-1, 0)]) + "…"
}
