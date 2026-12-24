package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/guptap504/agentyard/internal/update"
)

const notesDir = ".github/release-notes"

// writeChangelog writes what the update window shows: every version's
// hand-written notes, newest first, a "## <version>" section each, which
// mygo build wants of the version it builds.
func writeChangelog(repo, ver, out string) error {
	text, err := changelog(os.DirFS(repo), ver)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	return os.WriteFile(out, []byte(text), 0o644)
}

func changelog(repo fs.FS, ver string) (string, error) {
	files, err := fs.Glob(repo, notesDir+"/v*.md")
	if err != nil {
		return "", err
	}
	notes := map[string]string{ver: "See https://github.com/" + update.Repo + "/releases/tag/v" + ver}
	for _, f := range files {
		b, err := fs.ReadFile(repo, f)
		if err != nil {
			return "", err
		}
		v := strings.TrimSuffix(strings.TrimPrefix(path.Base(f), "v"), ".md")
		notes[v] = strings.TrimSpace(string(b))
	}
	var versions []string
	for v := range notes {
		versions = append(versions, v)
	}
	slices.SortFunc(versions, func(a, b string) int { return mygo.CompareUpdateVersions(b, a) })
	var out strings.Builder
	for _, v := range versions {
		fmt.Fprintf(&out, "## %s\n\n%s\n\n", v, notes[v])
	}
	return out.String(), nil
}

// checkVersion refuses a tag that no release may have: one that isn't a
// version, or whose notes have a heading that would end their section of the
// changelog.
func checkVersion(tag string, repo fs.FS) error {
	v, ok := strings.CutPrefix(tag, "v")
	if !ok || !update.IsRelease(v) || strings.HasPrefix(v, "v") {
		return fmt.Errorf("the tag %q isn't v and a version, as v0.9.0", tag)
	}
	b, err := fs.ReadFile(repo, notesDir+"/"+tag+".md")
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the commits are its notes
	} else if err != nil {
		return err
	}
	if strings.Contains("\n"+string(b), "\n## ") {
		return fmt.Errorf("%s/%s.md: headings start at ###", notesDir, tag)
	}
	return nil
}
