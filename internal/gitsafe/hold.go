package gitsafe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var errCantKeep = errors.New("files can't be kept from changing here")

// maxHeld is how many config files a repo may spread over.
const maxHeld = 100

// hold is a view with no links: git reads the repo's own config files, each
// open here so that nobody can write, replace or move it (Windows' sharing
// modes; nor can a folder be moved that holds an open file) until git is done.
// What they say is read once they're held, each by itself: an include whose
// condition doesn't hold now may hold by the time git looks.
func hold(ctx context.Context, v *view, top, gitDir, common string, es []entry) (_ *view, err error) {
	v.es = nil
	for _, e := range es {
		if e.mine() {
			v.es = append(v.es, e)
		}
	}
	defer func() {
		if err != nil {
			v.close()
		}
	}()
	v.env = append(v.env, "GIT_COMMON_DIR="+common)
	type file struct {
		path string
		ours bool // git's own, which is made when it isn't there
	}
	main, tree := filepath.Join(common, "config"), filepath.Join(gitDir, "config.worktree")
	todo, seen := []file{{main, true}}, map[string]bool{}
	for len(todo) > 0 {
		f := todo[0]
		todo = todo[1:]
		if seen[f.path] {
			continue
		}
		seen[f.path] = true
		if len(seen) > maxHeld {
			return nil, fmt.Errorf("the repo's config includes more than %d files, so agentyard runs no git here", maxHeld)
		}
		c, err := keep(ctx, top, f.path, f.ours)
		if errors.Is(err, errCantKeep) {
			v.es = es
			return v, nil
		}
		if err != nil {
			return nil, fmt.Errorf("agentyard runs no git here: the repo's config %s: %w", f.path, err)
		}
		v.held = append(v.held, c)
		found, err := list(ctx, top, "--no-includes", "--file", f.path)
		if err != nil {
			return nil, err
		}
		for _, e := range found {
			e.scope = "local"
			v.es = append(v.es, e)
			switch {
			case e.Section == "extensions" && e.Name == "worktreeconfig":
				todo = append(todo, file{tree, true})
			case (e.Section == "include" || e.Section == "includeif") && e.Name == "path":
				to, err := included(f.path, e.value)
				if err != nil {
					return nil, err
				}
				todo = append(todo, file{to, false})
			}
		}
	}
	// The repo may have been another when it was looked at.
	if !belongs(top, gitDir, common, v.es) {
		return nil, ErrElsewhere
	}
	return v, nil
}

// included is the file an include in the config file from names.
func included(from, value string) (string, error) {
	p := filepath.FromSlash(value)
	if rest, ok := strings.CutPrefix(value, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, filepath.FromSlash(rest))
	} else if value == "" || strings.HasPrefix(value, "~") || strings.HasPrefix(value, "%(") {
		return "", fmt.Errorf("agentyard runs no git here: the repo's config includes %q, which it can't follow", value)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(from), p)
	}
	return filepath.Clean(p), nil
}
