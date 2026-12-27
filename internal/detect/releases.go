package detect

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Releases are the newest release of each toolchain, for projects whose
// files name none, or only a part of one ("1.27", ">=22").
type Releases struct {
	Go          map[string]string `json:"go,omitempty"`   // minor → its latest patch release
	Node        map[int]string    `json:"node,omitempty"` // major → its latest release, of the LTS lines
	NodeDefault int               `json:"node_default,omitempty"`
	Rust        string            `json:"rust,omitempty"`
	UV          string            `json:"uv,omitempty"`
	Miniforge   string            `json:"miniforge,omitempty"`
	// Looked is when all of them were last looked up.
	Looked time.Time `json:"looked,omitzero"`
}

// ReleasesFile is where the daemon writes what it found, in the agentyard
// home (versions.LookToolchains).
const ReleasesFile = "toolchains.json"

var releaseShape = regexp.MustCompile(`^\d{1,4}\.\d{1,4}\.\d{1,4}(-\d{1,4})?$`)

func builtIn() *Releases {
	return &Releases{Go: maps.Clone(GoLatest), Node: maps.Clone(NodeLatest), NodeDefault: NodeDefault,
		Rust: RustDefault, UV: UVVersion, Miniforge: MiniforgeVersion}
}

// LoadReleases are the newest releases known in home: for each toolchain
// what the daemon found, or the one built into agentyard if that's newer, or
// nothing was found.
func LoadReleases(home string) *Releases {
	r := builtIn()
	b, err := os.ReadFile(filepath.Join(home, ReleasesFile))
	if err != nil {
		return r
	}
	var f Releases
	if json.Unmarshal(b, &f) != nil {
		return r
	}
	r.Merge(f)
	r.Looked = f.Looked
	return r
}

// Merge takes over what's newer in f. The versions go into commands and
// URLs, so anything that isn't a plain version is left out.
func (r *Releases) Merge(f Releases) {
	newer := func(v, than string) bool { return releaseShape.MatchString(v) && versionLess(than, v) }
	for minor, v := range f.Go {
		if strings.HasPrefix(v, minor+".") && strings.Count(minor, ".") == 1 && !strings.Contains(v, "-") && newer(v, r.Go[minor]) {
			r.Go[minor] = v
		}
	}
	for major, v := range f.Node {
		if strings.HasPrefix(v, strconv.Itoa(major)+".") && !strings.Contains(v, "-") && newer(v, r.Node[major]) {
			r.Node[major] = v
		}
	}
	if f.NodeDefault > r.NodeDefault && r.Node[f.NodeDefault] != "" {
		r.NodeDefault = f.NodeDefault
	}
	for _, p := range []struct {
		to *string
		v  string
	}{{&r.Rust, f.Rust}, {&r.UV, f.UV}} {
		if !strings.Contains(p.v, "-") && newer(p.v, *p.to) {
			*p.to = p.v
		}
	}
	if newer(f.Miniforge, r.Miniforge) {
		r.Miniforge = f.Miniforge
	}
}

// goDefault is the newest Go.
func (r *Releases) goDefault() string {
	newest := GoDefault
	for _, v := range r.Go {
		if versionLess(newest, v) {
			newest = v
		}
	}
	return newest
}

func (r *Releases) nodeDefault() string { return r.Node[r.NodeDefault] }
