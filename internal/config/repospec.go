package config

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/guptap504/agentyard/internal/projectfs"
)

// RepoSpec is a project's checked-in agent spec, <project>/.agentyard.yaml.
type RepoSpec struct {
	File     string // as shown in messages
	Layer    Layer
	Warnings []string
}

// maxRepoErr is the most that is said of what's wrong with a repo spec: the
// agent words it, and it shows wherever the daemon's state does.
const maxRepoErr = 1500

// LoadRepoSpec reads dir/.agentyard.yaml. A missing file is not an error:
// it returns (nil, nil). home is used only to shorten the file name in
// messages.
func LoadRepoSpec(dir, home string) (*RepoSpec, error) {
	path := filepath.Join(dir, SpecFileName)
	data, err := projectfs.ReadSmall(dir, SpecFileName, 1<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rs, err := ParseRepoSpec(AbbrevPath(path, home), data)
	if err != nil && len(err.Error()) > maxRepoErr { // a key may be as long as the file
		err = errors.New(strings.ToValidUTF8(err.Error()[:maxRepoErr], "") + "…")
	}
	return rs, err
}

var repoSections = map[string]string{
	"agent":     secAgent,
	"toolchain": secToolchain,
	"resources": secResources,
	"access":    secAccess,
}

// repoHints explain keys that look reasonable in a repo but belong in the
// personal mesh config.
var repoHints = map[string]string{
	"peers":    "peers come only from ~/.agentyard/mesh.yaml, so a cloned repo can't grant itself access",
	"auth":     "auth comes only from ~/.agentyard/mesh.yaml, so a cloned repo can't choose credentials",
	"projects": "projects are registered in ~/.agentyard/mesh.yaml (agentyard add <path>)",
}

// ParseRepoSpec parses the text of a .agentyard.yaml.
func ParseRepoSpec(file string, data []byte) (*RepoSpec, error) {
	root, err := parseDoc(file, data)
	if err != nil {
		return nil, err
	}
	d := &decoder{file: file}
	rs := &RepoSpec{File: file}
	top := []string{"version", "agent", "toolchain", "resources", "access", "windows"}
	d.mapping(root, "spec", func(key string, k, v *yaml.Node) {
		switch key {
		case "version":
			if ver, ok := d.int(v, "version", 1); ok && ver != 1 {
				d.errorf(v, "version: %d is not supported (expected 1)", ver)
			}
		case "windows":
			fieldByKey("windows").parse(d, v, "windows", &rs.Layer)
		case "agent", "toolchain", "resources", "access":
			d.section(v, key, repoSections[key], &rs.Layer)
		default:
			d.unknownKey(k, "spec", top, repoHints[key])
		}
	})
	if rs.Layer.Reads.Set {
		if len(rs.Layer.Reads.V) > 0 {
			d.warnf(nil, "access.reads is ignored: read-only mounts of other projects come only from ~/.agentyard/mesh.yaml (projects.<name>.reads), so a repo can't grant itself access")
		}
		rs.Layer.Reads = Opt[[]string]{}
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	rs.Warnings = d.warns
	return rs, nil
}

// section parses one repo spec section (agent, toolchain, resources or
// access).
func (d *decoder) section(n *yaml.Node, name, sec string, l *Layer) {
	var allowed []string
	for _, f := range fields {
		if f.section == sec {
			allowed = append(allowed, f.key)
		}
	}
	d.mapping(n, name, func(key string, k, v *yaml.Node) {
		f := fieldByKey(key)
		switch {
		case f != nil && f.section == sec:
			f.parse(d, v, name+"."+key, l)
		case f != nil && f.section == entryOnly:
			d.unknownKey(k, name, allowed, key+" is personal policy: set it in your ~/.agentyard/mesh.yaml entry for the project, not in the repo")
		case f != nil && f.section == meshOnly:
			d.unknownKey(k, name, allowed, key+" is personal policy: set it in ~/.agentyard/mesh.yaml (defaults or the project's entry), not in the repo")
		case f != nil:
			section := f.section
			if section == secTop {
				d.unknownKey(k, name, allowed, key+" is a top-level key, not part of "+name+":")
			} else {
				d.unknownKey(k, name, allowed, key+" belongs under "+section+":, not "+name+":")
			}
		default:
			d.unknownKey(k, name, allowed, repoHints[key])
		}
	})
}
