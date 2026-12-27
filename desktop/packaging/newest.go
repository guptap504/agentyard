package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// toNewest moves what's built into agentyard to its newest releases: Go, the
// Go modules (not MyGo, which is ours: third_party/mygo) and the actions that
// GitHub runs. Everything else looks after itself on each machine
// (internal/versions). It only changes files: `make update` tests them too.
func toNewest(root string, get func(url string) ([]byte, error)) error {
	b, err := get("https://go.dev/dl/?mode=json")
	if err != nil {
		return err
	}
	version, err := newestGo(b)
	if err != nil {
		return err
	}
	minor := version[:strings.LastIndex(version, ".")]
	for _, m := range []struct{ dir, version string }{{root, minor}, {filepath.Join(root, "desktop"), version}} {
		cmd := sys.Command("go", "mod", "edit", "-json")
		cmd.Dir = m.dir
		mod, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("reading go.mod in %s: %w", m.dir, err)
		}
		gets, err := direct(mod)
		if err != nil {
			return err
		}
		for _, args := range [][]string{{"mod", "edit", "-go=" + m.version}, append([]string{"get"}, gets...), {"mod", "tidy"}} {
			fmt.Println("in " + m.dir + ": go " + strings.Join(args, " "))
			cmd := sys.Command("go", args...)
			cmd.Dir, cmd.Stdout, cmd.Stderr = m.dir, os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("go %s in %s: %w", strings.Join(args, " "), m.dir, err)
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(root, ".github", "workflows", "*.yml"))
	if len(files) == 0 {
		return errors.New("no workflows in " + root)
	}
	seen := map[string]action{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		out, err := newestActions(string(b), func(name string) (action, error) {
			if a, ok := seen[name]; ok {
				return a, nil
			}
			a, err := newestAction(name, get)
			seen[name] = a
			return a, err
		})
		if err != nil {
			return err
		}
		if out != string(b) {
			fmt.Println("newer actions in " + f)
			if err := os.WriteFile(f, []byte(out), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// direct are the modules that a go.mod (as JSON) asks for itself, at their
// newest, without those it has a copy of (MyGo). What they need in turn
// follows at the version they were tested with: SQLite's works with only one
// of modernc.org/libc.
func direct(mod []byte) (gets []string, err error) {
	var m struct {
		Require []struct {
			Path     string
			Indirect bool
		}
		Replace []struct{ Old struct{ Path string } }
	}
	if err := json.Unmarshal(mod, &m); err != nil {
		return nil, fmt.Errorf("go.mod: %w", err)
	}
	ours := map[string]bool{}
	for _, r := range m.Replace {
		ours[r.Old.Path] = true
	}
	for _, r := range m.Require {
		if !r.Indirect && !ours[r.Path] {
			gets = append(gets, r.Path+"@latest")
		}
	}
	if len(gets) == 0 {
		return nil, errors.New("go.mod asks for no module")
	}
	return gets, nil
}

var goVersionRE = regexp.MustCompile(`^go([0-9]+\.[0-9]+\.[0-9]+)$`)

// newestGo reads go.dev's list of releases, the newest first.
func newestGo(list []byte) (string, error) {
	var all []struct {
		Version string
		Stable  bool
	}
	if err := json.Unmarshal(list, &all); err != nil {
		return "", fmt.Errorf("Go's releases: %w", err)
	}
	for _, r := range all {
		if m := goVersionRE.FindStringSubmatch(r.Version); m != nil && r.Stable {
			return m[1], nil
		}
	}
	return "", errors.New("Go's releases have no stable one")
}

// action is a release of a GitHub action: its tag, and the commit of that.
type action struct{ tag, commit string }

var (
	usesRE   = regexp.MustCompile(`(?m)(uses: )([\w.-]+/[\w.-]+)@(v[0-9]+|[0-9a-f]{40})( # v[0-9.]+)?$`)
	tagRE    = regexp.MustCompile(`^v[0-9]+(\.[0-9]+)*$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// newestActions moves a workflow's actions to their newest releases, each
// named as it was: by its major version, or by its commit.
func newestActions(workflow string, newest func(name string) (action, error)) (string, error) {
	var failed error
	out := usesRE.ReplaceAllStringFunc(workflow, func(s string) string {
		m := usesRE.FindStringSubmatch(s)
		a, err := newest(m[2])
		if err != nil {
			failed = errors.Join(failed, err)
			return s
		}
		if commitRE.MatchString(m[3]) {
			return m[1] + m[2] + "@" + a.commit + " # " + a.tag
		}
		major, _, _ := strings.Cut(a.tag, ".")
		return m[1] + m[2] + "@" + major
	})
	return out, failed
}

func newestAction(name string, get func(url string) ([]byte, error)) (action, error) {
	var rel struct {
		Tag string `json:"tag_name"`
	}
	var commit struct{ SHA string }
	b, err := get("https://api.github.com/repos/" + name + "/releases/latest")
	if err == nil {
		err = json.Unmarshal(b, &rel)
	}
	if err == nil && !tagRE.MatchString(rel.Tag) {
		err = fmt.Errorf("%q isn't a version", rel.Tag)
	}
	if err == nil {
		b, err = get("https://api.github.com/repos/" + name + "/commits/" + rel.Tag)
	}
	if err == nil {
		err = json.Unmarshal(b, &commit)
	}
	if err == nil && !commitRE.MatchString(commit.SHA) {
		err = fmt.Errorf("%q isn't a commit", commit.SHA)
	}
	if err != nil {
		return action{}, fmt.Errorf("the newest %s: %w", name, err)
	}
	return action{rel.Tag, commit.SHA}, nil
}

func fetch(url string) ([]byte, error) {
	c := http.Client{Timeout: 30 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}
