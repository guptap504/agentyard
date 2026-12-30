package setup

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

// Devcontainer and Node are the devcontainer CLI's name, and that of the
// Node.js agentyard gets for it, where versions are looked after
// (internal/versions; internal/devcheck tries them).
const (
	Devcontainer = "devcontainer"
	Node         = "node"
)

// anyPlatform is a Release's key for a build that's the same everywhere.
const anyPlatform = "any"

// DevcontainerBuiltIn and NodeBuiltIn are the releases built into agentyard.
func DevcontainerBuiltIn() harness.Release {
	return harness.Release{Version: DevcontainerCLIVersion, Sums: map[string]string{anyPlatform: cliSum}}
}

func NodeBuiltIn() harness.Release {
	r := harness.Release{Version: NodeVersion, Sums: map[string]string{}}
	for p, a := range nodeAssets {
		r.Sums[p] = a.SHA
	}
	return r
}

// NewestDevcontainer asks npm for the devcontainer CLI's newest release.
func NewestDevcontainer(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	b, err := get(ctx, "https://registry.npmjs.org/@devcontainers/cli/latest")
	if err != nil {
		return harness.Release{}, err
	}
	var page struct {
		Version string
		Dist    struct{ Integrity string }
	}
	if err := json.Unmarshal(b, &page); err != nil {
		return harness.Release{}, fmt.Errorf("the devcontainer CLI's newest release: %w", err)
	}
	b64, ok := strings.CutPrefix(page.Dist.Integrity, "sha512-")
	sum, err := base64.StdEncoding.DecodeString(b64)
	if !ok || err != nil {
		return harness.Release{}, fmt.Errorf("the devcontainer CLI's newest release has no SHA-512")
	}
	r := harness.Release{Version: page.Version, Sums: map[string]string{anyPlatform: hex.EncodeToString(sum)}}
	return r, r.Check()
}

// NewestNode asks nodejs.org for the newest release with long-term support:
// the others end within a year.
func NewestNode(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	b, err := get(ctx, "https://nodejs.org/dist/index.json")
	if err != nil {
		return harness.Release{}, err
	}
	var page []struct {
		Version string
		LTS     any // its name, or false
	}
	if err := json.Unmarshal(b, &page); err != nil {
		return harness.Release{}, fmt.Errorf("Node.js's releases: %w", err)
	}
	r := harness.Release{Sums: map[string]string{}}
	for _, p := range page {
		v := strings.TrimPrefix(p.Version, "v")
		if name, _ := p.LTS.(string); name != "" && (r.Version == "" || harness.Older(r.Version, v)) {
			r.Version = v
		}
	}
	if err := harness.CheckVersion(r.Version); err != nil {
		return harness.Release{}, fmt.Errorf("Node.js's releases: %w", err)
	}
	if b, err = get(ctx, "https://nodejs.org/dist/v"+r.Version+"/SHASUMS256.txt"); err != nil {
		return harness.Release{}, err
	}
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		for p := range nodeAssets {
			if len(f) == 2 && f[1] == filepath.Base(nodeURL(r.Version, p)) {
				r.Sums[p] = f[0]
			}
		}
	}
	return r, r.Check()
}

func devcontainerInUse() string { return harness.InUse(Devcontainer, DevcontainerCLIVersion) }
func nodeInUse() string         { return harness.InUse(Node, NodeVersion) }

// sumOf is version's checksum: a release's this machine knows of, or the
// built-in one's.
func sumOf(name string, builtIn harness.Release, version, platform string) string {
	return harness.SumOf(name, map[string]map[string]string{builtIn.Version: builtIn.Sums}, version, platform)
}

func cliDirs(home string) string  { return filepath.Join(Dir(home), "devcontainer") }
func nodeDirs(home string) string { return filepath.Join(Dir(home), "node") }

// cliScript is where version of the devcontainer CLI is installed.
func cliScript(home, version string) string {
	return filepath.Join(cliDirs(home), version, "devcontainer.js")
}

func nodeBin(home, version string) string { return filepath.Join(nodeDirs(home), version, "node") }

// InstallDevcontainer gets version of the devcontainer CLI into the home,
// beside the one in use, and returns its script.
func InstallDevcontainer(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	o.fill()
	done, err := oneInstall(ctx, o.Home, Devcontainer)
	if err != nil {
		return "", err
	}
	defer done()
	script := cliScript(o.Home, version)
	if _, err := os.Stat(script); err == nil {
		return script, nil
	}
	sum := sumOf(Devcontainer, DevcontainerBuiltIn(), version, anyPlatform)
	if sum == "" {
		return "", fmt.Errorf("agentyard knows no devcontainer CLI %s", version)
	}
	a := asset{URL: "https://registry.npmjs.org/@devcontainers/cli/-/cli-" + version + ".tgz", SHA: sum, Size: cliSize}
	rep.Start(StepContainer, "installing the devcontainer CLI "+version+" ("+mb(a.Size)+"), as you, into "+filepath.Dir(script), nil)
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepContainer, "downloading the devcontainer CLI "+version, a.Size, nil))
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	if err := untarGz(file, filepath.Dir(script), 1); err != nil { // package/…
		return "", err
	}
	if _, err := os.Stat(script); err != nil {
		return "", errors.New("the CLI tarball has no devcontainer.js")
	}
	return script, nil
}

// InstallNode gets version of Node.js into the home, only its program, and
// returns that.
func InstallNode(ctx context.Context, o Options, rep *progress.Reporter, version string) (string, error) {
	o.fill()
	done, err := oneInstall(ctx, o.Home, Node)
	if err != nil {
		return "", err
	}
	defer done()
	bin := nodeBin(o.Home, version)
	if nodeOK(ctx, o, bin) {
		return bin, nil
	}
	a, ok := nodeAssets[o.platform()]
	a.URL, a.SHA = nodeURL(version, o.platform()), sumOf(Node, NodeBuiltIn(), version, o.platform())
	if !ok || a.SHA == "" {
		return "", fmt.Errorf("no Node.js %s for %s", version, o.platform())
	}
	rep.Start(StepContainer, "fetching Node.js "+version+" for the devcontainer CLI ("+mb(a.Size)+", only its node binary is kept)", nil)
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepContainer, "downloading Node.js "+version, a.Size, nil))
	if err != nil {
		return "", err
	}
	defer os.Remove(file)
	if err := untarGzWith(file, filepath.Dir(bin), func(name string) string {
		if strings.HasSuffix(name, "/bin/node") && strings.Count(name, "/") == 2 {
			return "node"
		}
		return ""
	}); err != nil {
		return "", err
	}
	if !nodeOK(ctx, o, bin) {
		return "", errors.New("the fetched node doesn't run")
	}
	return bin, nil
}

// DevcontainerTool is what makes a dev container on this machine.
type DevcontainerTool struct {
	Node, Script string
	// Version is the CLI's, NodeVersion the Node.js's ("": it's the
	// machine's own, as agentyard's couldn't be had).
	Version, NodeVersion string
}

// EnsureDevcontainer is the devcontainer CLI in use, installed if it isn't
// here, and recorded in the manifest, with agentyard's own Node.js. When
// they can't be had, ones that are here go on being used.
func EnsureDevcontainer(ctx context.Context, o Options, rep *progress.Reporter) (DevcontainerTool, error) {
	o.fill()
	t, err := ensureDevcontainer(ctx, o, rep, "")
	if m, ok := o.load(); err == nil && ok && m.Container != nil && (m.Container.CLI != t.Script || m.Container.Node != t.Node) {
		err = o.record(func(m *Manifest) { m.Container.CLI, m.Container.Node = t.Script, t.Node })
	}
	return t, err
}

// ensureDevcontainer is EnsureDevcontainer without the record; node, if it's
// given, is what runs the CLI, and none is installed.
func ensureDevcontainer(ctx context.Context, o Options, rep *progress.Reporter, node string) (DevcontainerTool, error) {
	t := DevcontainerTool{Version: devcontainerInUse()}
	var err error
	if t.Script, err = InstallDevcontainer(ctx, o, rep, t.Version); err != nil {
		if t.Version, t.Script = lastHere(o, Devcontainer, "devcontainer.js"); t.Script == "" {
			return t, err
		}
		rep.Warn(StepContainer, fmt.Sprintf("%s: agents go on with the devcontainer CLI %s", err, t.Version), nil)
	}
	if t.Node = node; node != "" {
		return t, nil
	}
	t.NodeVersion = nodeInUse()
	if t.Node, err = InstallNode(ctx, o, rep, t.NodeVersion); err != nil {
		if ctx.Err() != nil {
			return t, err
		}
		what := ""
		if t.NodeVersion, t.Node = lastHere(o, Node, "node"); t.Node != "" {
			what = t.NodeVersion
		} else if t.Node = theirNode(ctx, o); t.Node != "" {
			what = "at " + t.Node
		} else {
			return t, fmt.Errorf("agentyard's Node.js couldn't be installed, and this machine's is missing or older than 22.12: %w", err)
		}
		rep.Warn(StepContainer, fmt.Sprintf("%s: agents go on with Node.js %s", err, what), nil)
	}
	return t, nil
}

// lastHere is the version of name that's installed and ran last, else the
// newest that's installed and didn't fail here, and its file.
func lastHere(o Options, name, file string) (version, path string) {
	all, _ := filepath.Glob(filepath.Join(Dir(o.Home), name, "*", file))
	m, _ := o.load()
	for _, p := range all {
		v := filepath.Base(filepath.Dir(p))
		if harness.CheckVersion(v) != nil || harness.Avoided(name, v) {
			continue
		}
		if m.Container != nil && (p == m.Container.CLI || p == m.Container.Node) {
			return v, p
		}
		if version == "" || harness.Older(version, v) {
			version, path = v, p
		}
	}
	return version, path
}

// RunsOwnNode reports whether the devcontainer CLI last ran on agentyard's
// own Node.js in home: it does from the first container made here.
func RunsOwnNode(home string) bool {
	m, ok := Load(home)
	return ok && m.Container != nil && strings.HasPrefix(m.Container.Node, nodeDirs(home)+string(filepath.Separator))
}

// RemoveDevcontainers removes the versions of name (Devcontainer or Node) in
// the home that aren't one of keep.
func RemoveDevcontainers(ctx context.Context, o Options, name string, keep []string) {
	done, err := oneInstall(ctx, o.Home, name)
	if err != nil {
		return
	}
	defer done()
	dirs, _ := filepath.Glob(filepath.Join(Dir(o.Home), name, "*"))
	for _, d := range dirs {
		if v := filepath.Base(d); harness.CheckVersion(v) == nil && !slices.Contains(keep, v) {
			_ = os.RemoveAll(d)
		}
	}
}
