package versions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/sys"
)

// LookToolchains looks up the newest toolchains for new projects, if that
// wasn't done in the last day, and writes them to home (detect.LoadReleases).
// What a publisher didn't answer for stays as it was, and is asked again at
// the next call.
func LookToolchains(ctx context.Context, home string, get harness.Fetch, now time.Time) error {
	r := detect.LoadReleases(home)
	if since := now.Sub(r.Looked); since >= 0 && since < 24*time.Hour {
		return nil
	}
	var found detect.Releases
	var errs []error
	for _, look := range []func(context.Context, harness.Fetch, *detect.Releases) error{newestGo, newestNode, newestRust, newestUV, newestMiniforge} {
		errs = append(errs, look(ctx, get, &found))
	}
	r.Merge(found)
	err := errors.Join(errs...)
	if err == nil {
		r.Looked = now
	}
	b, merr := json.MarshalIndent(r, "", "  ")
	if merr != nil {
		return merr
	}
	return errors.Join(err, sys.WriteAtomic(filepath.Join(home, detect.ReleasesFile), append(b, '\n'), 0o600))
}

func newestGo(ctx context.Context, get harness.Fetch, r *detect.Releases) error {
	var rels []struct {
		Version string
		Stable  bool
		Files   []struct{ Filename string }
	}
	if err := page(ctx, get, "https://go.dev/dl/?mode=json", &rels); err != nil {
		return err
	}
	r.Go = map[string]string{}
	for _, rel := range rels {
		v := strings.TrimPrefix(rel.Version, "go")
		has := func(arch string) bool {
			return slices.ContainsFunc(rel.Files, func(f struct{ Filename string }) bool {
				return f.Filename == "go"+v+".linux-"+arch+".tar.gz"
			})
		}
		p := strings.Split(v, ".")
		if !rel.Stable || len(p) != 3 || !has("amd64") || !has("arm64") {
			continue
		}
		if minor := p[0] + "." + p[1]; r.Go[minor] == "" || harness.Older(r.Go[minor], v) {
			r.Go[minor] = v
		}
	}
	if len(r.Go) == 0 {
		return errors.New("go.dev names no release for Linux")
	}
	return nil
}

func newestNode(ctx context.Context, get harness.Fetch, r *detect.Releases) error {
	var rels []struct {
		Version string
		LTS     any // false, or the line's name
		Files   []string
	}
	if err := page(ctx, get, "https://nodejs.org/dist/index.json", &rels); err != nil {
		return err
	}
	r.Node = map[int]string{}
	for _, rel := range rels {
		v := strings.TrimPrefix(rel.Version, "v")
		first, _, _ := strings.Cut(v, ".")
		major, err := strconv.Atoi(first)
		if name, _ := rel.LTS.(string); err != nil || name == "" || major < 20 || !slices.Contains(rel.Files, "linux-x64") || !slices.Contains(rel.Files, "linux-arm64") {
			continue
		}
		if r.Node[major] == "" || harness.Older(r.Node[major], v) {
			r.Node[major] = v
		}
		r.NodeDefault = max(r.NodeDefault, major)
	}
	if len(r.Node) == 0 {
		return errors.New("nodejs.org names no LTS release for Linux")
	}
	return nil
}

func newestRust(ctx context.Context, get harness.Fetch, r *detect.Releases) (err error) {
	r.Rust, err = newestTag(ctx, get, "rust-lang/rust")
	return err
}

func newestUV(ctx context.Context, get harness.Fetch, r *detect.Releases) (err error) {
	r.UV, err = newestTag(ctx, get, "astral-sh/uv", "uv-x86_64-unknown-linux-gnu.tar.gz", "uv-aarch64-unknown-linux-gnu.tar.gz")
	return err
}

func newestMiniforge(ctx context.Context, get harness.Fetch, r *detect.Releases) (err error) {
	r.Miniforge, err = newestTag(ctx, get, "conda-forge/miniforge", "Miniforge3-{}-Linux-x86_64.sh", "Miniforge3-{}-Linux-aarch64.sh")
	return err
}

// newestTag is the tag of repo's newest release, once it has these files
// ({}: the tag).
func newestTag(ctx context.Context, get harness.Fetch, repo string, files ...string) (string, error) {
	var rel struct {
		Tag    string `json:"tag_name"`
		Assets []struct{ Name string }
	}
	if err := page(ctx, get, "https://api.github.com/repos/"+repo+"/releases/latest", &rel); err != nil {
		return "", err
	}
	for _, f := range files {
		f = strings.ReplaceAll(f, "{}", rel.Tag)
		if !slices.ContainsFunc(rel.Assets, func(a struct{ Name string }) bool { return a.Name == f }) {
			return "", fmt.Errorf("%s's newest release has no %.80q", repo, f)
		}
	}
	return rel.Tag, nil
}

func page(ctx context.Context, get harness.Fetch, url string, into any) error {
	b, err := get(ctx, url)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, into); err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}
	return nil
}
