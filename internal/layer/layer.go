// Package layer is agentyard's catalogue of tool layers (P13, P14): a
// harness or toolchain at one version, filled once into a folder under
// <home>/layers and mounted read-only at /opt/layers in every VM that
// lists it. A template then holds only the image and base packages, so
// agents with different toolchains share it, and a new combination of
// layers costs no build: just a different PATH.
//
// A layer is filled in a short-lived VM made from the agent's template
// (it has curl and tar): the recipe installs into a staging dir on the
// VM's own disk, which is then copied into the host folder and compared
// file by file. A host whose folders can't keep what Linux wrote (names
// that differ only in case, modes, links) fails the fill with what
// differs, instead of agents finding a broken tool later.
package layer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/harness"
)

// Format versions the layer layout and the fill script around the
// recipes. Bump it to refill every layer.
const Format = 1

// Mount is where <home>/layers is mounted, read-only, in every VM with a
// layer. Each layer is the folder Mount/<key>.
const Mount = "/opt/layers"

// Dir is the layers folder under the agentyard home.
const Dir = "layers"

// Layer is one tool at one version for one guest architecture.
type Layer struct {
	Name    string `json:"name"`    // "go", "node", a harness, …
	Version string `json:"version"` // exact: layers are cached by it
	Arch    string `json:"arch"`    // the guest's GOARCH: arm64 or amd64
	Title   string `json:"title"`   // "Go 1.27.5"
	// Fill is the recipe: sh, run as root in the fill VM with $L the
	// (empty) folder to install into and $ARCH the guest's GOARCH. Needs
	// are on the PATH.
	Fill string `json:"fill"`
	// Bin are folders under the layer that go on the agent's PATH.
	Bin []string `json:"bin"`
	// Env is KEY=VALUE set in the agent's VM; $LAYER is the layer's guest
	// folder.
	Env []string `json:"env,omitempty"`
	// Via is the guest folder that goes on the PATH instead of Bin ("":
	// Bin): one that stays the same whatever the version.
	Via string `json:"via,omitempty"`
	// Needs are layers (by ref) the recipe runs with, e.g. pnpm needs
	// node's npm. An agent listing this layer gets them too.
	Needs []string `json:"needs,omitempty"`
	// Hosts are where the recipe downloads from: the fill VM's egress
	// allowlist, nothing else.
	Hosts []string `json:"hosts"`
	// Fixed: the tool writes its own path into its files (pyenv's shims,
	// conda's prefix, scripts' #! lines), so the recipe installs at the
	// layer's guest path itself ($L is Guest()), on the fill VM's disk.
	// Such a layer can't have Needs: /opt/layers isn't mounted for it.
	Fixed bool `json:"fixed,omitempty"`
	// After: a layer agentyard adds by itself (node for an MCP server that
	// starts with npx), not one the spec lists. It goes on the PATH after
	// the image's own folders, so a tool the image brings (a dev
	// container's node) wins, and its Env isn't set. It's the same folder
	// as the listed layer of that ref.
	After bool `json:"after,omitempty"`
}

// Key names the layer's folder: name-version-arch-<recipe hash>, so a
// changed recipe (or Format) is a new folder, never a changed one.
func (l Layer) Key() string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s", Format, l.Fill, strings.Join(l.Env, "\x00"), strings.Join(l.Needs, "\x00"))))
	return fmt.Sprintf("%s-%s-%s-%s", l.Name, l.Version, l.Arch, hex.EncodeToString(h[:])[:8])
}

// Ref is "name@version".
func (l Layer) Ref() string { return l.Name + "@" + l.Version }

// Guest is the layer's folder in the VM.
func (l Layer) Guest() string { return Mount + "/" + l.Key() }

// PathDirs are the folders the layer puts on the PATH in the VM.
func (l Layer) PathDirs() []string {
	if l.Via != "" {
		return []string{l.Via}
	}
	out := make([]string, len(l.Bin))
	for i, b := range l.Bin {
		out[i] = l.Guest() + "/" + b
	}
	return out
}

// GuestEnv is Env with $LAYER replaced.
func (l Layer) GuestEnv() []string {
	out := make([]string, len(l.Env))
	for i, e := range l.Env {
		out[i] = strings.ReplaceAll(e, "$LAYER", l.Guest())
	}
	return out
}

// PathEnv is an agent's PATH for its layers: the listed layers' folders,
// BasePath, then the After layers'. front and after are what the profile
// hook puts back on a login shell's PATH (AGENTYARD_PATH and
// AGENTYARD_PATH_AFTER): "" when there are none.
func PathEnv(ls []Layer) (path, front, after string) {
	var f, a []string
	add := func(to []string, dirs []string) []string {
		for _, d := range dirs {
			if !slices.Contains(to, d) { // several harnesses' are in one folder (Via)
				to = append(to, d)
			}
		}
		return to
	}
	for _, l := range ls {
		if l.After {
			a = add(a, l.PathDirs())
		} else {
			f = add(f, l.PathDirs())
		}
	}
	front, after = strings.Join(f, ":"), strings.Join(a, ":")
	path = BasePath
	if front != "" {
		path = front + ":" + path
	}
	if after != "" {
		path += ":" + after
	}
	return path, front, after
}

// AgentEnv is the env an agent gets from its layers (an After layer's is
// left out).
func AgentEnv(ls []Layer) []string {
	var out []string
	for _, l := range ls {
		if !l.After {
			out = append(out, l.GuestEnv()...)
		}
	}
	return out
}

// GuestArch is the guest's architecture: smolvm runs guests of the host's
// own (arm64 on Apple Silicon, amd64 on x86_64 Linux and Windows). Tests
// pin it, so golden output is the same on every host.
var GuestArch = func() string { return runtime.GOARCH }

// recipe makes a layer of one tool at a version.
type recipe struct {
	title string
	// version checks a version (layers need an exact one).
	version *regexp.Regexp
	make    func(version, arch string) Layer
	known   func(version string) bool // which of those there are (nil: any)
}

func (r recipe) has(version string) bool {
	return r.version.MatchString(version) && (r.known == nil || r.known(version))
}

var (
	semver = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	// pnpm and yarn may be pinned to a major (the newest at fill time is
	// then cached under that major, like a template's init).
	npmVer = regexp.MustCompile(`^\d+(\.\d+){0,2}(-[0-9A-Za-z.]+)?$`)
	// Python may be pinned to a minor (3.13): its newest patch at fill
	// time is then cached under it.
	pyVer = regexp.MustCompile(`^3\.\d+(\.\d+)?$`)
	// Miniforge's releases: 26.9.4-2.
	condaVer = regexp.MustCompile(`^\d+\.\d+\.\d+(-\d+)?$`)
)

// PyenvTag is the pyenv release a pyenv layer clones.
const PyenvTag = "v2.9.1"

// PyenvBuildDeps are what pyenv needs to build CPython (its wiki's list,
// for Debian), in the fill VM only. Not tk-dev: _tkinter would link Tk,
// which agents' VMs don't have.
var PyenvBuildDeps = []string{"libssl-dev", "zlib1g-dev", "libbz2-dev", "libreadline-dev", "libsqlite3-dev", "libncurses-dev", "xz-utils", "libxml2-dev", "libxmlsec1-dev", "libffi-dev", "liblzma-dev", "uuid-dev"}

// uvFill is the uv that installs a python layer (not the agent's: that's
// the uv layer, at the project's version).
const uvFill = "0.14.0"

var recipes = map[string]recipe{
	"go": {title: "Go", version: semver, make: func(v, arch string) Layer {
		return Layer{
			Bin: []string{"bin"},
			Fill: fmt.Sprintf(`curl -fsSL https://go.dev/dl/go%s.linux-$ARCH.tar.gz | tar -C "$L" --strip-components=1 -xz
"$L/bin/go" version | grep -F go%s`, v, v),
			Env:   []string{"GOTOOLCHAIN=local"},
			Hosts: []string{"go.dev", "dl.google.com"},
		}
	}},
	"node": {title: "Node", version: semver, make: func(v, arch string) Layer {
		return Layer{
			Bin: []string{"bin"},
			Fill: fmt.Sprintf(`a=$ARCH; [ "$a" = amd64 ] && a=x64
curl -fsSL https://nodejs.org/dist/v%s/node-v%s-linux-$a.tar.gz | tar -C "$L" --strip-components=1 --exclude='*.md' --exclude=LICENSE -xz
"$L/bin/node" --version | grep -Fx v%s`, v, v, v),
			// The layer is read-only: global installs go to the agent's home.
			Env:   []string{"NPM_CONFIG_PREFIX=/home/agent/.npm-global"},
			Hosts: []string{"nodejs.org"},
		}
	}},
	"rust": {title: "Rust", version: semver, make: func(v, arch string) Layer {
		return Layer{
			Bin: []string{"rust/bin"},
			// rustup's minimal profile with rustfmt and clippy, into a
			// throwaway rustup home; the layer keeps the toolchain alone and
			// agents run its cargo and rustc directly (no rustup proxy to
			// write to a read-only folder). Crates go to the agent's own
			// ~/.cargo. It links with the base's cc.
			Fill: fmt.Sprintf(`export RUSTUP_HOME=/tmp/rustup CARGO_HOME=/tmp/cargo
curl --proto =https --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y --no-modify-path --profile minimal -c rustfmt -c clippy --default-toolchain %s
mv /tmp/rustup/toolchains/%s-* "$L/rust"
"$L/rust/bin/rustc" --version | grep -F 'rustc %s'
"$L/rust/bin/cargo" --version`, v, v, v),
			Hosts: []string{"sh.rustup.rs", "static.rust-lang.org"},
		}
	}},
	"python": {title: "Python", version: pyVer, make: func(v, arch string) Layer {
		return Layer{
			Bin: []string{"python/bin"},
			// A standalone CPython (python-build-standalone), installed by
			// uv. It's marked externally managed, so pip asks for a venv
			// instead of failing on the read-only layer.
			Fill: fmt.Sprintf(`t=x86_64; [ "$ARCH" = arm64 ] && t=aarch64
curl -fsSL https://github.com/astral-sh/uv/releases/download/%s/uv-$t-unknown-linux-gnu.tar.gz | tar -C /tmp --strip-components=1 -xz
UV_PYTHON_INSTALL_DIR=/tmp/py /tmp/uv python install --no-bin %s
mv "$(find /tmp/py -mindepth 1 -maxdepth 1 -type d -name 'cpython-*' | head -1)" "$L/python" # not uv's minor-version link
# Its terminfo has x and X: a case-insensitive host (macOS) can't keep
# both, and curses falls back to the system's.
rm -rf "$L/python/share/terminfo"
cd "$L/python/bin" && { [ -e python ] || ln -s python3 python; }
for d in "$L"/python/lib/python3.*/; do printf '[externally-managed]\nError=This Python is a read-only agentyard layer: make a venv first (python3 -m venv .venv), or use uv.\n' > "$d/EXTERNALLY-MANAGED"; done
"$L/python/bin/python3" --version | grep -F 'Python %s'`, uvFill, v, v),
			Hosts: []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"},
		}
	}},
	"pyenv": {title: "Python (pyenv)", version: pyVer, make: func(v, arch string) Layer {
		return Layer{
			Bin: []string{"pyenv/bin", "pyenv/shims"},
			Env: []string{"PYENV_ROOT=$LAYER/pyenv"},
			// pyenv at a pinned release, and CPython built from source by it
			// (a few minutes, once), set as pyenv's global version. Its build
			// deps are the fill VM's only; what it links at run time is in the
			// base packages. Marked externally managed, as python@ is.
			Fill: fmt.Sprintf(`export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -yqq --no-install-recommends %s >/dev/null
git clone -q --depth 1 --branch %s https://github.com/pyenv/pyenv "$L/pyenv"
rm -rf "$L/pyenv/.git"
export PYENV_ROOT="$L/pyenv"
"$PYENV_ROOT/bin/pyenv" install %s
"$PYENV_ROOT/bin/pyenv" versions --bare | head -1 > "$PYENV_ROOT/version"
"$PYENV_ROOT/bin/pyenv" rehash
for d in "$PYENV_ROOT"/versions/*/lib/python3.*/; do printf '[externally-managed]\nError=This Python is a read-only agentyard layer: make a venv first (python3 -m venv .venv).\n' > "$d/EXTERNALLY-MANAGED"; done
"$PYENV_ROOT/shims/python3" --version | grep -F 'Python %s'`, strings.Join(PyenvBuildDeps, " "), PyenvTag, v, v),
			Hosts: []string{"deb.debian.org", "github.com", "www.python.org"},
			Fixed: true,
		}
	}},
	"conda": {title: "conda (Miniforge)", version: condaVer, make: func(v, arch string) Layer {
		return Layer{
			Bin: []string{"conda/condabin"},
			// The base env is read-only: environments and the package cache
			// go to the agent's home.
			Env: []string{"CONDA_ENVS_PATH=/home/agent/.conda/envs", "CONDA_PKGS_DIRS=/home/agent/.conda/pkgs"},
			Fill: fmt.Sprintf(`t=x86_64; [ "$ARCH" = arm64 ] && t=aarch64
curl -fsSL -o /tmp/miniforge.sh https://github.com/conda-forge/miniforge/releases/download/%s/Miniforge3-%s-Linux-$t.sh
bash /tmp/miniforge.sh -b -p "$L/conda"
"$L/conda/bin/conda" clean -afy >/dev/null
# Its terminfo has x and X: a case-insensitive host can't keep both.
rm -rf "$L/conda/share/terminfo"
"$L/conda/condabin/conda" --version`, v, v),
			Hosts: []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"},
			Fixed: true,
		}
	}},
	"uv": {title: "uv", version: semver, make: func(v, arch string) Layer {
		return Layer{
			Bin: []string{"bin"},
			Fill: fmt.Sprintf(`t=x86_64; [ "$ARCH" = arm64 ] && t=aarch64
mkdir -p "$L/bin"
curl -fsSL https://github.com/astral-sh/uv/releases/download/%s/uv-$t-unknown-linux-gnu.tar.gz | tar -C "$L/bin" --strip-components=1 -xz
"$L/bin/uv" --version | grep -F %s`, v, v),
			Hosts: []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"},
		}
	}},
	"pnpm": {title: "pnpm", version: npmVer, make: func(v, arch string) Layer {
		return npmTool("pnpm", v)
	}},
	"yarn": {title: "yarn", version: npmVer, make: func(v, arch string) Layer {
		pkg := "yarn"
		if !strings.HasPrefix(v, "1.") && v != "1" {
			pkg = "@yarnpkg/cli-dist" // yarn 2 and later
		}
		return npmTool(pkg, v)
	}},
}

// npmTool installs an npm package's commands into the layer, with the
// node layer the agent lists (Needs is filled in by Resolve).
func npmTool(pkg, v string) Layer {
	cmd := "pnpm"
	if pkg != "pnpm" {
		cmd = "yarn"
	}
	return Layer{
		Bin: []string{"bin"},
		Fill: fmt.Sprintf(`npm install -g --no-fund --no-audit --prefix "$L" %s@%s >/dev/null
"$L/bin/%s" --version`, pkg, v, cmd),
		Hosts: []string{"registry.npmjs.org"},
	}
}

// catalogue is every recipe: agentyard's own, and each harness's whose
// exact versions are tool layers (harness.Install.Layer).
// It's asked for several times for each agent at each look at the mesh, and
// building it reads every harness's manifest: it's kept. Not to be changed.
func catalogue() map[string]recipe {
	n := harness.Registered()
	catalogued.Lock()
	defer catalogued.Unlock()
	if catalogued.of == nil || catalogued.n != n {
		catalogued.of, catalogued.n = buildCatalogue(), n
	}
	return catalogued.of
}

var catalogued struct {
	sync.Mutex
	n  int
	of map[string]recipe
}

func buildCatalogue() map[string]recipe {
	out := make(map[string]recipe, len(recipes)+2)
	for _, a := range harness.All() {
		ins, _ := a.Install(harness.InstallInput{})
		hl := ins.Layer
		if hl == nil {
			continue
		}
		ver := semver
		if hl.Version != semver.String() {
			ver = regexp.MustCompile(hl.Version)
		}
		out[a.Info().Name] = recipe{hl.Title, ver, func(v, arch string) Layer {
			return Layer{Bin: hl.Bin, Hosts: hl.Hosts, Fill: hl.Fill(v, arch)}
		}, hl.Known}
	}
	maps.Copy(out, recipes)
	return out
}

// Known lists the tools the catalogue has, sorted.
func Known() []string {
	recipes := catalogue()
	out := make([]string, 0, len(recipes))
	for n := range recipes {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Has reports whether the catalogue has a tool.
func Has(name string) bool { _, ok := catalogue()[name]; return ok }

// Exact reports whether version is one a layer of name can be cached by.
func Exact(name, version string) bool {
	r, ok := catalogue()[name]
	return ok && r.has(version)
}

// Parse splits "name@version".
func Parse(ref string) (name, version string, err error) {
	name, version, ok := strings.Cut(strings.TrimSpace(ref), "@")
	if !ok || name == "" || version == "" {
		return "", "", fmt.Errorf("layer %q: want name@version, e.g. go@1.27.5 (known: %s)", ref, strings.Join(Known(), ", "))
	}
	r, ok := catalogue()[name]
	if !ok {
		return "", "", fmt.Errorf("layer %q: agentyard has no %s layer (known: %s); install it with toolchain.init instead", ref, name, strings.Join(Known(), ", "))
	}
	if !r.version.MatchString(version) {
		return "", "", fmt.Errorf("layer %q: %s needs an exact version (like %s), since layers are cached by it", ref, name, map[bool]string{true: "1.27.5", false: "9"}[r.version == semver])
	}
	if !r.has(version) {
		return "", "", fmt.Errorf("layer %q: agentyard has no checksum of %s %s's builds, so it can't install it", ref, r.title, version)
	}
	return name, version, nil
}

// Resolve turns refs into layers for arch, in order, with each one's
// needs resolved against the others (pnpm needs a node in the list).
func Resolve(refs []string, arch string) ([]Layer, error) {
	byName := map[string]string{}
	for _, r := range refs {
		n, v, err := Parse(r)
		if err != nil {
			return nil, err
		}
		if old, dup := byName[n]; dup && old != v {
			return nil, fmt.Errorf("layers list %s twice (%s and %s)", n, old, v)
		}
		byName[n] = v
	}
	var out []Layer
	seen := map[string]bool{}
	for _, r := range refs {
		n, v, _ := Parse(r)
		if seen[n] {
			continue
		}
		seen[n] = true
		rc := catalogue()[n]
		l := rc.make(v, arch)
		l.Name, l.Version, l.Arch, l.Title = n, v, arch, rc.title+" "+v
		if n == "pnpm" || n == "yarn" {
			nv, ok := byName["node"]
			if !ok {
				return nil, fmt.Errorf("layer %s needs a node layer too (e.g. node@26.15.1)", r)
			}
			l.Needs = []string{"node@" + nv}
		}
		out = append(out, l)
	}
	return out, nil
}

// FillScript is the whole script a fill VM runs as root: the recipe into
// a staging folder on the VM's disk, then a copy into out (the host
// folder) that must match it file for file. needs are the guest PATH
// folders of the layers the recipe runs with.
func FillScript(l Layer, out string, needs []string) string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	stage := "/tmp/agentyard-layer"
	if l.Fixed {
		stage = l.Guest() // where agents will see it
	}
	fmt.Fprintf(&b, "L=%s ARCH=%s\nexport L ARCH\n", shQuote(stage), l.Arch)
	if len(needs) > 0 {
		fmt.Fprintf(&b, "export PATH=%s:$PATH\n", strings.Join(needs, ":"))
	}
	b.WriteString("rm -rf \"$L\" && mkdir -p \"$L\"\n")
	fmt.Fprintf(&b, "echo '== filling layer %s (%s)'\n", l.Key(), l.Title)
	b.WriteString(Retry)
	b.WriteString("(\nset -x\n" + l.Fill + "\n)\n")
	b.WriteString("chmod -R a+rX \"$L\"\n")
	// What Linux wrote: every path, with its type, mode, size and link target.
	b.WriteString(`manifest() { (cd "$1" && find . -mindepth 1 \( -type l -printf '%P l %l\n' \) -o \( -type f -printf '%P f %m %s\n' \) -o -printf '%P %y %m\n' | LC_ALL=C sort); }` + "\n")
	fmt.Fprintf(&b, "O=%s\n", shQuote(out))
	// No owners: on Linux the host folder is the user's, served by an
	// unprivileged virtiofs, so a chown to root fails (the manifest
	// doesn't compare owners).
	b.WriteString(`cp -a --no-preserve=ownership "$L/." "$O/"
manifest "$L" > /tmp/layer.want; manifest "$O" > /tmp/layer.got
if ! cmp -s /tmp/layer.want /tmp/layer.got; then
  echo "agentyard: this host's folder didn't keep the layer as Linux wrote it:" >&2
  dups=$(cut -d' ' -f1 /tmp/layer.want | LC_ALL=C sort -f | uniq -di | head -5)
  [ -z "$dups" ] || echo "  names that differ only in case (the host's disk is case-insensitive): $dups" >&2
  diff /tmp/layer.want /tmp/layer.got | head -10 >&2 || true
  exit 3
fi
echo "== layer ok: $(wc -l < /tmp/layer.want) paths, $(du -sh "$L" | cut -f1)"
`)
	return b.String()
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// ProfileHookFile is where the template has ProfileHook.
const ProfileHookFile = "/etc/profile.d/agentyard-layers.sh"

// ProfileHook is the template's /etc/profile.d script: login shells reset
// PATH, so they put the agent's layers (AGENTYARD_PATH, set at create)
// back in front, and the layers agentyard added by itself
// (AGENTYARD_PATH_AFTER) back at the end.
const ProfileHook = `# agentyard: the agent's tool layers (/opt/layers) stay on the PATH of login shells.
if [ -n "${AGENTYARD_PATH:-}" ]; then
  case ":$PATH:" in *":${AGENTYARD_PATH%%:*}:"*) ;; *) PATH="$AGENTYARD_PATH:$PATH"; export PATH ;; esac
fi
if [ -n "${AGENTYARD_PATH_AFTER:-}" ]; then
  case ":$PATH:" in *":${AGENTYARD_PATH_AFTER%%:*}:"*) ;; *) PATH="$PATH:$AGENTYARD_PATH_AFTER"; export PATH ;; esac
fi
`

// BasePath is the guest's default PATH, after the layers'.
const BasePath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
