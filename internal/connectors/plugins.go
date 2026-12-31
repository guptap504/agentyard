package connectors

// The connectors people share: a git repository with a folder for each, which
// agentyard has a clone of. One is used once the user added it, which copies
// its script to theirs; a newer one in the repository changes nothing until
// they take it.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// PluginsRepo is where they are, unless AGENTYARD_PLUGINS names another
// repository, or a folder: one's own clone, to write plugins in.
const PluginsRepo = "https://github.com/guptap504/agentyard-plugins"

const (
	pluginsFresh = time.Hour // how long a clone does without a look for a newer one
	cloneFor     = 2 * time.Minute
)

// Plugins is what the repository has.
type Plugins struct {
	From    string      `json:"from"` // the repository, or the folder
	List    []Connector `json:"list,omitempty"`
	Broken  []string    `json:"broken,omitempty"` // why some of them can't be used
	Checked time.Time   `json:"checked,omitzero"` // when it was last looked at
	Error   string      `json:"error,omitempty"`  // why it couldn't be now: List is what there was
}

func pluginsFrom() string {
	if at := strings.TrimSpace(os.Getenv("AGENTYARD_PLUGINS")); at != "" {
		return at
	}
	return PluginsRepo
}

// pluginsDir is where they're read, and whether that's a clone of ours.
func (s *Set) pluginsDir() (dir string, clone bool) {
	if at := pluginsFrom(); filepath.IsAbs(at) {
		return at, false
	}
	return filepath.Join(s.home, "plugins"), true
}

// Plugins lists them. The repository is looked at if that was a while ago, or
// now.
func (s *Set) Plugins(ctx context.Context, now bool) Plugins {
	p := Plugins{From: pluginsFrom()}
	dir, clone := s.pluginsDir()
	if clone {
		if err := s.fetch(ctx, dir, p.From, now); err != nil {
			p.Error = err.Error()
		}
		if fi, err := os.Stat(filepath.Join(dir, ".git", stamp)); err == nil {
			p.Checked = fi.ModTime()
		}
	}
	des, err := os.ReadDir(dir)
	if err != nil && p.Error == "" {
		p.Error = err.Error()
	}
	for _, de := range des {
		name := de.Name()
		src, ok := s.plugin(name)
		if !ok {
			continue
		}
		c, err := s.parse(src)
		if err == nil && c.Name != name {
			err = fmt.Errorf("it calls itself %s", c.Name)
		}
		if err != nil {
			p.Broken = append(p.Broken, name+": "+err.Error())
			continue
		}
		p.List = append(p.List, *c)
	}
	return p
}

// plugin is the script of one, as the repository has it. What's in it is
// somebody else's: a link in it isn't followed out of it.
func (s *Set) plugin(name string) (string, bool) {
	if !nameRE.MatchString(name) {
		return "", false
	}
	dir, _ := s.pluginsDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", false
	}
	defer root.Close()
	at := filepath.Join(name, name+".lua")
	if fi, err := root.Stat(at); err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	f, err := root.Open(at)
	if err != nil {
		return "", false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSource+1)) // Load says that it's too long
	return string(b), err == nil
}

// stamp is a file in the clone's .git, as old as the last look.
const stamp = "agentyard-checked"

// fetch makes the clone what the repository is. A new one takes the place of
// the old: whatever was wrong with that is gone with it.
func (s *Set) fetch(ctx context.Context, dir, from string, now bool) error {
	s.fetching.Lock()
	defer s.fetching.Unlock()
	was := filepath.Join(dir, ".git", stamp)
	if b, err := os.ReadFile(was); err == nil && string(b) == from && !now {
		if fi, err := os.Stat(was); err == nil && time.Since(fi.ModTime()).Abs() < pluginsFresh {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, cloneFor)
	defer cancel()
	next := dir + ".new"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	defer os.RemoveAll(next)
	cmd := sys.CommandContext(ctx, "git", "-c", "core.hooksPath="+os.DevNull, "clone", "--quiet", "--depth=1", "--no-tags", "--template=",
		"-c", "core.autocrlf=false", "-c", "core.symlinks=false", "--", from, next)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	out, err := cmd.CombinedOutput()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return errors.New("git isn't installed, and plugins are got with it")
	case ctx.Err() != nil:
		return errors.New("the plugins repository didn't answer in time")
	case err != nil:
		return fmt.Errorf("the plugins couldn't be got from %s: %s", from, oneLine(cmp.Or(strings.TrimSpace(string(out)), err.Error())))
	}
	if err := os.WriteFile(filepath.Join(next, ".git", stamp), []byte(from), 0o600); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(next, dir)
}

// ReviewPlugin is Review of one of the repository's, with its text.
func (s *Set) ReviewPlugin(name string) (c *Connector, source string, replaces bool, err error) {
	source, ok := s.plugin(name)
	if !ok {
		return nil, "", false, fmt.Errorf("the plugins repository has no %s", name)
	}
	if c, replaces, err = s.Review(source); err == nil && c.Name != name {
		err = fmt.Errorf("the plugin %s calls itself %s", name, c.Name)
	}
	return c, source, replaces, err
}

// ---- which of the user's came from it

// Origin is what a connector has to do with the plugin it came from.
type Origin struct {
	Plugin  bool `json:"plugin,omitempty"`  // it came from the repository, which still has it
	Changed bool `json:"changed,omitempty"` // the user changed it since
	Update  bool `json:"update,omitempty"`  // the repository has a newer one, and the user didn't change theirs
}

func hash(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}

func (s *Set) addedFile() string { return filepath.Join(s.dir(), "added.json") }

// added is the hash of each text that was taken from the repository, by name.
func (s *Set) added() map[string]string {
	all := map[string]string{}
	if b, err := sys.ReadAtomic(s.addedFile()); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	return all
}

// note keeps that the text of name is the repository's, or, with "", that it
// has nothing to do with it.
func (s *Set) note(name, sum string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.added()
	if all[name] == sum {
		return nil
	}
	if all[name] = sum; sum == "" {
		delete(all, name)
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return sys.WriteAtomic(s.addedFile(), append(b, '\n'), 0o600)
}

func (s *Set) origin(name, source string, added map[string]string) (o Origin) {
	base := added[name]
	if base == "" {
		return o
	}
	src, ok := s.plugin(name)
	if !ok {
		return o
	}
	o.Plugin = true
	if src != source {
		o.Changed = hash(source) != base
		o.Update = !o.Changed
	}
	return o
}

func (s *Set) exists(name string) bool {
	_, err := os.Lstat(s.file(name))
	return !errors.Is(err, fs.ErrNotExist)
}
