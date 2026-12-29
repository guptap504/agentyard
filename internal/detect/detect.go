// Package detect finds the language toolchains a project folder needs, from
// the files at its top level (go.mod, package.json and its lockfile,
// pyproject.toml, Cargo.toml, Gemfile, …), and proposes what the agent's
// template needs to run them: toolchain.init commands for the Debian trixie
// base image, pinned where the project or this package names a version; the
// hosts those commands fetch from while the template builds; and the hosts
// the toolchain's package manager needs at run time (the agent's egress).
//
// It only reads files. Nothing here runs a command or touches the network.
package detect

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/projectfs"
)

// Pinned versions for toolchains whose project files don't name an exact
// one (checked against the upstream release indexes on 2026-12-29), where the
// daemon hasn't found newer ones (Releases). Projects already written to
// mesh.yaml keep theirs.
var (
	GoLatest = map[string]string{ // Go minor → its latest patch release
		"1.27": "1.27.5",
		"1.26": "1.26.12",
	}
	GoDefault   = "1.27.5"
	NodeLatest  = map[int]string{20: "20.20.2", 22: "22.24.0", 24: "24.24.0", 26: "26.15.1"} // major → latest release
	NodeDefault = 26                                                                         // the current LTS line
	RustDefault = "1.101.0"
	UVVersion   = "0.14.0"
	// MiniforgeVersion is the Miniforge release a conda layer installs
	// (github.com/conda-forge/miniforge, latest on 2026-12-29).
	MiniforgeVersion = "26.11.0-0"
	Yarn1            = "1.22.22"
	DebianPy         = "3.13" // python3 in Debian trixie
)

// Host is a host a toolchain needs at run time, and why.
type Host struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

// Finding is one toolchain the project needs.
type Finding struct {
	Tool   string   `json:"tool"`  // go, node, npm, pnpm, yarn, bun, python, uv, rust, ruby, java, make, cmake
	Title  string   `json:"title"` // e.g. "Go 1.27.5"
	From   string   `json:"from"`  // the files that said so, e.g. "go.mod"
	Pinned bool     `json:"pinned"`
	Note   string   `json:"note,omitempty"`
	Apt    []string `json:"apt,omitempty"`  // Debian packages
	Init   []string `json:"init,omitempty"` // commands after the apt line, in order
	// Layer is the tool layer (name@version) that installs it instead of
	// Init, when agentyard has one (P14): shared, read-only, filled once.
	// Init stays as the fallback (e.g. pnpm with no node layer).
	Layer   string   `json:"layer,omitempty"`
	Build   []string `json:"build"`   // hosts the init commands fetch from
	Runtime []Host   `json:"runtime"` // hosts its package manager needs at run time
	// markers: substrings of an init line that already installs this
	// toolchain (in mesh defaults or a repo spec), so it isn't proposed twice.
	markers []string
}

// Covered reports whether an existing init line already installs this
// toolchain.
func (f Finding) Covered(line string) bool {
	for _, m := range f.markers {
		if strings.Contains(line, m) {
			return true
		}
	}
	return false
}

// Proposal is what the findings add up to.
type Proposal struct {
	Findings []Finding `json:"findings"`
	Init     []string  `json:"init"`   // the apt line (if any) first, then each finding's commands
	Layers   []string  `json:"layers"` // tool layers, in finding order
	Build    []string  `json:"build"`  // hosts the template build fetches from, sorted
	Egress   []Host    `json:"egress"` // run-time hosts, deduplicated, in finding order
}

// AptPrefix starts the one apt-get line a proposal installs its Debian
// packages with. Init's base packages are installed before it, and the
// package lists are still there.
const AptPrefix = "apt-get install -yqq --no-install-recommends "

// Propose joins findings into one set of init commands and hosts.
func Propose(findings []Finding) Proposal {
	p := Proposal{Findings: findings, Init: []string{}, Layers: []string{}, Build: []string{}, Egress: []Host{}}
	var apt []string
	build := map[string]bool{}
	seen := map[string]bool{}
	node := false
	for _, f := range findings {
		node = node || (f.Tool == "node" && f.Layer != "")
	}
	// A layer that needs node (pnpm, yarn) only works with a node layer.
	layered := func(f Finding) bool { return f.Layer != "" && (node || (f.Tool != "pnpm" && f.Tool != "yarn")) }
	for _, f := range findings {
		if layered(f) {
			p.Layers = append(p.Layers, f.Layer)
		}
	}
	for _, f := range findings {
		for _, h := range f.Runtime {
			if !seen[h.Name] {
				seen[h.Name] = true
				p.Egress = append(p.Egress, h)
			}
		}
		if layered(f) {
			continue
		}
		for _, a := range f.Apt {
			if !layer.InBase(a) { // every template has it
				apt = append(apt, a)
			}
		}
		for _, h := range f.Build {
			build[h] = true
		}
	}
	if apt = uniqSorted(apt); len(apt) > 0 {
		p.Init = append(p.Init, AptPrefix+strings.Join(apt, " ")+" >/dev/null")
		build["deb.debian.org"] = true
	}
	for _, f := range findings {
		if layered(f) {
			continue
		}
		for _, c := range f.Init {
			if !contains(p.Init, c) {
				p.Init = append(p.Init, c)
			}
		}
	}
	for h := range build {
		p.Build = append(p.Build, h)
	}
	sort.Strings(p.Build)
	return p
}

// EgressNames is the proposal's run-time hosts.
func (p Proposal) EgressNames() []string {
	out := make([]string, len(p.Egress))
	for i, h := range p.Egress {
		out[i] = h.Name
	}
	return out
}

// Titles is "Go 1.27.5 (go.mod), Node 26.15.1 (package.json)".
func (p Proposal) Titles() string {
	var parts []string
	for _, f := range p.Findings {
		parts = append(parts, f.Title+" ("+f.From+")")
	}
	return strings.Join(parts, ", ")
}

// owned are the starts of every init line this package writes, so a later
// `agentyard detect` can tell its own lines (which it may replace) from
// yours (which it never touches).
var owned = []string{
	AptPrefix,
	"curl -fsSL https://go.dev/dl/go",
	"ln -sf /usr/local/go/bin/go ",
	"curl -fsSL https://nodejs.org/dist/",
	"npm install -g --no-fund pnpm@",
	"npm install -g --no-fund yarn@",
	"npm install -g --no-fund @yarnpkg/cli-dist@",
	"curl -fsSL https://github.com/oven-sh/bun/releases/download/",
	"curl -fsSL https://github.com/astral-sh/uv/releases/download/",
	"su - agent -c 'uv python install ",
	"su - agent -c 'curl --proto =https --tlsv1.2 -sSf https://sh.rustup.rs",
	"ln -sf /home/agent/.cargo/bin/",
}

// Owns reports whether an init line is one this package writes.
func Owns(line string) bool {
	for _, p := range owned {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

// knownHosts are every run-time host a finding can propose.
var knownHosts = map[string]bool{}

func init() {
	for _, hs := range [][]Host{goHosts, npmHosts, yarnHosts, pyHosts, rustHosts, rubyHosts, mavenHosts, gradleHosts} {
		for _, h := range hs {
			knownHosts[h.Name] = true
		}
	}
	knownHosts["static.rust-lang.org"] = true
}

// KnownHost reports whether h is a run-time host this package proposes.
func KnownHost(h string) bool { return knownHosts[h] }

var (
	goHosts     = []Host{{"proxy.golang.org", "Go module downloads"}, {"sum.golang.org", "Go checksum database"}}
	npmHosts    = []Host{{"registry.npmjs.org", "npm packages"}}
	yarnHosts   = []Host{{"registry.yarnpkg.com", "yarn packages"}}
	condaHosts  = []Host{{"conda.anaconda.org", "conda-forge packages"}}
	pyHosts     = []Host{{"pypi.org", "Python package index"}, {"files.pythonhosted.org", "Python package downloads"}}
	rustHosts   = []Host{{"index.crates.io", "crates.io index"}, {"static.crates.io", "crate downloads"}, {"crates.io", "crates.io API"}}
	rubyHosts   = []Host{{"rubygems.org", "gems"}, {"index.rubygems.org", "gem index"}}
	mavenHosts  = []Host{{"repo.maven.apache.org", "Maven Central"}}
	gradleHosts = []Host{{"services.gradle.org", "the Gradle wrapper's distribution"}, {"downloads.gradle.org", "Gradle downloads"}, {"plugins.gradle.org", "Gradle plugins"}}
)

// Scan looks at dir's top level and returns what it needs, in a fixed
// order (Go, Node and its package manager, Python, Rust, Ruby, Java, make).
func Scan(dir string) []Finding { return ScanWith(dir, Options{}) }

// Options are the choices detection leaves to the user.
type Options struct {
	// Python is where a Python project's Python comes from: PyUV, PyPyenv
	// or PyConda; "" picks (conda for an environment.yml, else uv).
	Python string
	// Want, when not nil, is exactly the toolchains to give the agent
	// (Toolchains' keys), whatever the folder has: each at the version
	// its files name, else the pinned default. nil: what the folder has.
	Want []string
	// Releases are the newest toolchains known here (LoadReleases); none:
	// those above.
	Releases *Releases
}

// Toolchain is one the user can choose for an agent.
type Toolchain struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// Markers are the files that show a folder uses it.
	Markers []string `json:"markers"`
}

// Toolchains are the ones the user can choose, in the order offered. make
// and a C compiler are in every template already.
var Toolchains = []Toolchain{
	{"go", "Go", []string{"go.mod"}},
	{"node", "Node.js", []string{"package.json"}},
	{"python", "Python", []string{"pyproject.toml", "requirements.txt", "uv.lock", "setup.py", "Pipfile", "environment.yml", "environment.yaml"}},
	{"rust", "Rust", []string{"Cargo.toml"}},
	{"ruby", "Ruby", []string{"Gemfile"}},
	{"java", "Java", []string{"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle.kts"}},
	{"cmake", "CMake", []string{"CMakeLists.txt"}},
}

// ToolchainProblem says what's wrong with a list of toolchain keys.
func ToolchainProblem(keys []string) string {
	for _, k := range keys {
		if !slices.ContainsFunc(Toolchains, func(t Toolchain) bool { return t.Key == k }) {
			var all []string
			for _, t := range Toolchains {
				all = append(all, t.Key)
			}
			return fmt.Sprintf("toolchain %q: one of %s", k, strings.Join(all, ", "))
		}
	}
	return ""
}

// Found is a toolchain the folder uses, and the file that says so.
type Found struct {
	Key  string `json:"key"`
	From string `json:"from"`
}

// FoundIn are the toolchains dir's files show it uses.
func FoundIn(dir string) []Found {
	s := scanner{dir: dir}
	var out []Found
	for _, t := range Toolchains {
		for _, m := range t.Markers {
			if s.has(m) {
				out = append(out, Found{t.Key, m})
				break
			}
		}
	}
	return out
}

// ToolchainsOf are the toolchains an entry's layers and init lines give
// (what detection wrote for it), in Toolchains' order.
func ToolchainsOf(layers, init []string) []string {
	has := map[string]bool{}
	for _, r := range layers {
		switch n, _, _ := strings.Cut(strings.TrimSpace(r), "@"); n {
		case "go":
			has["go"] = true
		case "node", "pnpm", "yarn":
			has["node"] = true
		case "python", "uv", "pyenv", "conda":
			has["python"] = true
		case "rust":
			has["rust"] = true
		}
	}
	for _, l := range init {
		for key, marks := range map[string][]string{
			"go": {"go.dev/dl/go"}, "node": {"nodejs.org/dist", "oven-sh/bun"}, "python": {"python3", "astral-sh/uv"},
			"rust": {"sh.rustup.rs"}, "ruby": {"ruby-full"}, "java": {"default-jdk"}, "cmake": {" cmake"},
		} {
			for _, m := range marks {
				if strings.Contains(l, m) {
					has[key] = true
				}
			}
		}
	}
	var out []string
	for _, t := range Toolchains {
		if has[t.Key] {
			out = append(out, t.Key)
		}
	}
	return out
}

// The Python environments a project can have, each a tool layer.
const (
	PyUV    = "uv"    // a standalone CPython (python@) and uv (uv@)
	PyPyenv = "pyenv" // pyenv, with CPython built by it (pyenv@)
	PyConda = "conda" // Miniforge: conda and mamba, conda-forge (conda@)
)

// PyFlavors are the Python environments, in the order offered.
var PyFlavors = []string{PyUV, PyPyenv, PyConda}

// PyFlavorProblem says what's wrong with a Python environment's name.
func PyFlavorProblem(f string) string {
	if f == "" || contains(PyFlavors, f) {
		return ""
	}
	return fmt.Sprintf("python %q: one of %s", f, strings.Join(PyFlavors, ", "))
}

// PyFlavorOf is the Python environment a list of layers gives, or "".
func PyFlavorOf(layers []string) string {
	for _, r := range layers {
		switch n, _, _ := strings.Cut(strings.TrimSpace(r), "@"); n {
		case "conda":
			return PyConda
		case "pyenv":
			return PyPyenv
		case "python":
			return PyUV
		}
	}
	return ""
}

// ScanWith is Scan with the user's choices.
func ScanWith(dir string, o Options) []Finding {
	s := scanner{dir: dir, tools: toolVersions(dir), opts: o, newest: cmp.Or(o.Releases, builtIn())}
	var out []Finding
	for _, fn := range []func() []Finding{s.golang, s.node, s.python, s.rust, s.ruby, s.java, s.make} {
		out = append(out, fn()...)
	}
	return out
}

// wants reports whether the scan gives toolchain key: the user chose it,
// or (with no choice) the folder has one of its files.
func (s scanner) wants(key string, files ...string) bool {
	if s.opts.Want != nil {
		return slices.Contains(s.opts.Want, key)
	}
	return slices.ContainsFunc(files, s.has)
}

// chosen: the user chose it and the folder has none of its files.
func (s scanner) chosen(files ...string) bool {
	if slices.ContainsFunc(files, s.has) {
		return false
	}
	return s.opts.Want != nil
}

type scanner struct {
	dir    string
	tools  map[string]string // .tool-versions (asdf, mise): tool → version
	opts   Options
	newest *Releases
}

func (s scanner) has(name string) bool {
	_, err := os.Stat(filepath.Join(s.dir, name))
	return err == nil
}

func (s scanner) read(name string) string {
	b, err := projectfs.ReadSmall(s.dir, filepath.ToSlash(name), 4<<20)
	if err != nil {
		return ""
	}
	return string(b)
}

// firstLine is the first non-empty, non-comment line of a version file.
func (s scanner) firstLine(name string) string {
	sc := bufio.NewScanner(strings.NewReader(s.read(name)))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
			return l
		}
	}
	return ""
}

func toolVersions(dir string) map[string]string {
	out := map[string]string{}
	b, err := projectfs.ReadSmall(dir, ".tool-versions", 1<<20)
	if err != nil {
		return out
	}
	for l := range strings.SplitSeq(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && !strings.HasPrefix(f[0], "#") {
			out[f[0]] = f[1]
		}
	}
	return out
}

var (
	goLine        = regexp.MustCompile(`(?m)^go\s+(\d+\.\d+(?:\.\d+)?)\s*$`)
	toolchainLine = regexp.MustCompile(`(?m)^toolchain\s+go(\d+\.\d+(?:\.\d+)?)\s*$`)
	exactVersion  = regexp.MustCompile(`^v?(\d+\.\d+\.\d+)$`)
	firstNumber   = regexp.MustCompile(`(\d+)(?:\.(\d+))?`)
)

func (s scanner) golang() []Finding {
	if !s.wants("go", "go.mod") {
		return nil
	}
	mod := s.read("go.mod")
	from, v := "go.mod", ""
	if s.chosen("go.mod") {
		from = "chosen"
	}
	if m := toolchainLine.FindStringSubmatch(mod); m != nil {
		v, from = m[1], "go.mod toolchain line"
	} else if m := goLine.FindStringSubmatch(mod); m != nil {
		v, from = s.newest.goPatch(m[1]), "go.mod go "+m[1]
	} else if tv := s.tools["golang"]; tv != "" {
		v, from = s.newest.goPatch(tv), ".tool-versions"
	}
	note := ""
	if v == "" {
		v = s.newest.goDefault()
		if from == "go.mod" {
			note = "go.mod names no Go version: pinned to " + v
		}
	}
	url := fmt.Sprintf("https://go.dev/dl/go%s.linux-$(dpkg --print-architecture).tar.gz", v)
	return []Finding{{
		Tool: "go", Title: "Go " + v, From: from, Pinned: true, Note: note,
		Init: []string{
			"curl -fsSL " + url + " | tar -C /usr/local -xz",
			"ln -sf /usr/local/go/bin/go /usr/local/bin/go && ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt",
		},
		Layer:   "go@" + v,
		Build:   []string{"go.dev", "dl.google.com"},
		Runtime: goHosts,
		markers: []string{"go.dev/dl/go", "golang", "/usr/local/go"},
	}}
}

// goPatch turns a go line's version into a release that exists: the latest
// patch this package knows of that minor, else minor.0 (since Go 1.21 the
// first release of a minor is x.y.0).
func (r *Releases) goPatch(v string) string {
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return v
	}
	minor := parts[0] + "." + parts[1]
	latest, ok := r.Go[minor]
	if len(parts) == 2 {
		if ok {
			return latest
		}
		if n, _ := strconv.Atoi(parts[1]); parts[0] == "1" && n < 21 {
			return minor // before 1.21 the first release had no .0
		}
		return minor + ".0"
	}
	if ok && versionLess(v, latest) {
		return latest // the go line is a minimum: the newest patch satisfies it
	}
	return v
}

func versionLess(a, b string) bool {
	parts := func(v string) []string {
		return strings.FieldsFunc(v, func(r rune) bool { return r == '.' || r == '-' })
	}
	pa, pb := parts(a), parts(b)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}

type packageJSON struct {
	Engines        map[string]string `json:"engines"`
	PackageManager string            `json:"packageManager"`
	Volta          map[string]string `json:"volta"`
}

func (s scanner) node() []Finding {
	if !s.wants("node", "package.json") {
		return nil
	}
	var pj packageJSON
	_ = json.Unmarshal([]byte(s.read("package.json")), &pj)

	// The Node version: an exact pin wins, then a major from a range.
	from, want := "package.json", ""
	for _, c := range []struct{ v, from string }{
		{s.firstLine(".nvmrc"), ".nvmrc"},
		{s.firstLine(".node-version"), ".node-version"},
		{s.tools["nodejs"], ".tool-versions"},
		{pj.Volta["node"], "package.json volta"},
		{pj.Engines["node"], "package.json engines"},
	} {
		if c.v != "" {
			want, from = c.v, c.from
			break
		}
	}
	v, note := s.newest.nodeVersion(want)
	if want != "" && note == "" && !exactVersion.MatchString(strings.TrimSpace(want)) {
		note = fmt.Sprintf("%s asks for %q: pinned to %s", from, want, v)
	}
	url := fmt.Sprintf("https://nodejs.org/dist/v%s/node-v%s-linux-$(dpkg --print-architecture | sed s/amd64/x64/).tar.gz", v, v)
	node := Finding{
		Tool: "node", Title: "Node " + v, From: from, Pinned: true, Note: note,
		Init:    []string{"curl -fsSL " + url + " | tar -C /usr/local --strip-components=1 --exclude='*.md' --exclude=LICENSE -xz"},
		Layer:   "node@" + v,
		Build:   []string{"nodejs.org"},
		Runtime: npmHosts,
		markers: []string{"nodejs", "node-v"},
	}
	out := []Finding{node}

	// The package manager: packageManager names it (and its version);
	// otherwise the lockfile does.
	pm, pmv := "", ""
	if name, ver, ok := strings.Cut(pj.PackageManager, "@"); ok {
		pm, pmv = name, strings.SplitN(ver, "+", 2)[0] // drop a +sha… integrity suffix
	}
	lock := ""
	switch {
	case s.has("pnpm-lock.yaml"):
		lock = "pnpm"
	case s.has("yarn.lock"):
		lock = "yarn"
	case s.has("bun.lock"), s.has("bun.lockb"):
		lock = "bun"
	case s.has("package-lock.json"), s.has("npm-shrinkwrap.json"):
		lock = "npm"
	}
	if pm == "" {
		pm = lock
	}
	pmFrom := "packageManager in package.json"
	if pmv == "" {
		pmFrom = map[string]string{"pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock", "bun": "bun.lock", "npm": "package-lock.json"}[pm]
	}
	switch pm {
	case "pnpm":
		ver, pinned := pmv, pmv != ""
		if !pinned {
			ver = pnpmMajor(s.read("pnpm-lock.yaml"))
		}
		f := Finding{Tool: "pnpm", Title: "pnpm " + ver, From: pmFrom, Pinned: pinned, Init: []string{"npm install -g --no-fund pnpm@" + ver}, Layer: layerRef("pnpm", ver), Build: []string{"registry.npmjs.org"}, Runtime: npmHosts, markers: []string{"pnpm"}}
		if !pinned {
			f.Note = "no packageManager in package.json: pnpm " + ver + " is the newest of the lockfile's major, at build time"
		}
		out = append(out, f)
	case "yarn":
		ver := pmv
		berry := strings.Contains(s.read("yarn.lock"), "__metadata:") || (ver != "" && !strings.HasPrefix(ver, "1."))
		pkg := "yarn@"
		switch {
		case berry && ver == "":
			ver, pkg = "4", "@yarnpkg/cli-dist@"
		case berry:
			pkg = "@yarnpkg/cli-dist@"
		case ver == "":
			ver = Yarn1
		}
		f := Finding{Tool: "yarn", Title: "yarn " + ver, From: pmFrom, Pinned: ver != "4", Init: []string{"npm install -g --no-fund " + pkg + ver}, Layer: layerRef("yarn", ver), Build: []string{"registry.npmjs.org"}, Runtime: yarnHosts, markers: []string{"yarn"}}
		if ver == "4" {
			f.Note = "no packageManager in package.json: yarn 4 is the newest 4.x at build time"
		}
		out = append(out, f)
	case "bun":
		ver := pmv
		tag := "bun-v" + ver
		if ver == "" {
			ver, tag = "1.4.5", "bun-v1.4.5"
		}
		out = append(out, Finding{
			Tool: "bun", Title: "bun " + ver, From: pmFrom, Pinned: true, Apt: []string{"unzip"},
			Init:  []string{"curl -fsSL https://github.com/oven-sh/bun/releases/download/" + tag + "/bun-linux-$(uname -m | sed s/x86_64/x64-baseline/).zip -o /tmp/bun.zip && unzip -qjo /tmp/bun.zip -d /usr/local/bin && rm /tmp/bun.zip"},
			Build: []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}, Runtime: npmHosts, markers: []string{"oven-sh/bun", "bun.sh"},
		})
	}
	return out
}

// nodeVersion picks a release for a version request: exact as written, else
// the latest known release of the major it names (for ">=" ranges, the
// default LTS when it satisfies them).
func (r *Releases) nodeVersion(want string) (v, note string) {
	want = strings.TrimSpace(want)
	if m := exactVersion.FindStringSubmatch(want); m != nil {
		return m[1], ""
	}
	if want == "" || strings.HasPrefix(want, "lts") || want == "node" || want == "latest" || want == "*" {
		return r.nodeDefault(), ""
	}
	m := firstNumber.FindStringSubmatch(want)
	if m == nil {
		return r.nodeDefault(), ""
	}
	major, _ := strconv.Atoi(m[1])
	if strings.HasPrefix(want, ">") && major <= r.NodeDefault {
		return r.nodeDefault(), ""
	}
	if v, ok := r.Node[major]; ok {
		return v, ""
	}
	return r.nodeDefault(), fmt.Sprintf("Node %d isn't a release agentyard knows: pinned to %s; set toolchain.init yourself for another", major, r.nodeDefault())
}

var lockfileVersion = regexp.MustCompile(`(?m)^lockfileVersion:\s*'?(\d+)`)

// pnpmMajor maps a pnpm lockfile version to the pnpm major that writes it.
func pnpmMajor(lock string) string {
	m := lockfileVersion.FindStringSubmatch(lock)
	if m == nil {
		return "latest"
	}
	switch m[1] {
	case "5":
		return "7"
	case "6":
		return "8"
	default:
		return "9" // lockfile 9.0 is written by pnpm 9 and later
	}
}

var requiresPython = regexp.MustCompile(`(?m)^requires-python\s*=\s*"([^"]*)"`)

func (s scanner) python() []Finding {
	files := []string{}
	pyFiles := []string{"pyproject.toml", "requirements.txt", "uv.lock", "setup.py", "Pipfile", "environment.yml", "environment.yaml"}
	for _, f := range pyFiles {
		if s.has(f) {
			files = append(files, f)
		}
	}
	if !s.wants("python", pyFiles...) {
		return nil
	}
	if len(files) == 0 {
		files = []string{"chosen"}
	}
	want, wantFrom := s.firstLine(".python-version"), ".python-version"
	if want == "" {
		want, wantFrom = s.tools["python"], ".tool-versions"
	}
	envFile := ""
	for _, f := range []string{"environment.yml", "environment.yaml"} {
		if s.has(f) && envFile == "" {
			envFile = f
		}
	}
	flavor := s.opts.Python
	if flavor == "" {
		flavor = PyUV
		if envFile != "" {
			flavor = PyConda
		}
	}
	from := strings.Join(files, ", ")
	uvProject := s.has("uv.lock") || strings.Contains(s.read("pyproject.toml"), "[tool.uv")
	// The version a layer gets: the one asked for, else Debian's minor.
	lv := DebianPy
	if want != "" {
		lv = want
	}
	reqNote := ""
	if m := requiresPython.FindStringSubmatch(s.read("pyproject.toml")); m != nil && want == "" {
		reqNote = "requires-python " + m[1] + "; the layer is Python " + lv + " (a .python-version picks another)"
	}

	switch flavor {
	case PyConda:
		note := "conda's base environment is read-only: make one with conda create (environments and packages go to the agent's ~/.conda)"
		if envFile != "" {
			note = "conda env create -f " + envFile + " makes its environment (in the agent's ~/.conda)"
		}
		return []Finding{{
			Tool: "python", Title: "conda (Miniforge " + s.newest.Miniforge + ")", From: from, Pinned: true, Note: note,
			Layer: layerRef("conda", s.newest.Miniforge), Build: []string{}, Runtime: append(append([]Host{}, condaHosts...), pyHosts...),
			markers: []string{"conda", "miniforge", "mamba"},
		}}
	case PyPyenv:
		if l := layerRef("pyenv", lv); l != "" {
			return []Finding{{
				Tool: "python", Title: "Python " + lv + " (pyenv)", From: from, Pinned: true, Note: reqNote,
				Layer: l, Build: []string{}, Runtime: pyHosts, markers: []string{"pyenv"},
			}}
		}
	}

	// uv, and the fallback for a version no layer has (pypy3.10…):
	// Debian's python3, with uv's own install of the version for a uv
	// project.
	py := Finding{
		Tool: "python", Title: "Python " + DebianPy, From: from, Pinned: true,
		Apt: []string{"python3", "python3-venv", "python3-pip"}, Build: []string{}, Runtime: pyHosts,
		markers: []string{"python3"},
	}
	if want != "" && !strings.HasPrefix(want, DebianPy) {
		if uvProject {
			py.Title = "Python " + want
			py.Init = []string{"su - agent -c 'uv python install " + want + "'"}
			py.Build = []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}
		} else {
			py.Note = fmt.Sprintf("%s asks for Python %s; Debian trixie's python3 is %s", wantFrom, want, DebianPy)
		}
	} else if reqNote != "" {
		py.Note = strings.Replace(reqNote, "the layer is Python "+lv+" (a .python-version picks another)", "Debian trixie's python3 is "+DebianPy, 1)
	}
	if py.Layer = layerRef("python", lv); py.Layer != "" {
		py.Title, py.Note, py.Build = "Python "+lv, reqNote, []string{}
	}
	if !uvProject && py.Layer == "" {
		return []Finding{py}
	}
	// uv comes with a layered Python (that's the uv environment), and
	// with any uv project.
	uvf := Finding{
		Tool: "uv", Title: "uv " + s.newest.UV, From: "uv.lock", Pinned: true, Layer: layerRef("uv", s.newest.UV),
		Init:  []string{"curl -fsSL https://github.com/astral-sh/uv/releases/download/" + s.newest.UV + "/uv-$(uname -m)-unknown-linux-gnu.tar.gz | tar -C /usr/local/bin --strip-components=1 -xz"},
		Build: []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}, Runtime: pyHosts,
		markers: []string{"astral-sh/uv", "astral.sh/uv"},
	}
	switch {
	case s.has("uv.lock"):
	case uvProject:
		uvf.From = "pyproject.toml [tool.uv]"
	default:
		uvf.From = "the uv Python environment"
	}
	// uv python install needs uv first.
	return []Finding{uvf, py}
}

var channelLine = regexp.MustCompile(`(?m)^\s*channel\s*=\s*"([^"]+)"`)

func (s scanner) rust() []Finding {
	if !s.wants("rust", "Cargo.toml") {
		return nil
	}
	v, from, pinned, note := s.newest.Rust, "Cargo.toml", true, ""
	if s.chosen("Cargo.toml") {
		from = "chosen"
	}
	runtime := rustHosts
	if m := channelLine.FindStringSubmatch(s.read("rust-toolchain.toml")); m != nil {
		v, from = m[1], "rust-toolchain.toml"
	} else if l := s.firstLine("rust-toolchain"); l != "" && !strings.HasPrefix(l, "[") {
		v, from = l, "rust-toolchain"
	} else if tv := s.tools["rust"]; tv != "" {
		v, from = tv, ".tool-versions"
	}
	if from == "rust-toolchain.toml" || from == "rust-toolchain" {
		// rustup reads the file at run time and fetches any component or
		// target it lists that the template lacks.
		runtime = append(append([]Host{}, rustHosts...), Host{"static.rust-lang.org", "rustup components " + from + " asks for"})
		if !exactVersion.MatchString(v) {
			pinned, note = false, fmt.Sprintf("%s names %q, not a version: the template gets whatever that is at build time", from, v)
		}
	}
	return []Finding{{
		Tool: "rust", Title: "Rust " + v, From: from, Pinned: pinned, Note: note,
		Layer: layerRef("rust", v),         // a channel (stable, nightly-…) isn't a layer: rustup installs it
		Apt:   []string{"build-essential"}, // cargo links with cc (in the base now)
		Init: []string{
			"su - agent -c 'curl --proto =https --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y --no-modify-path --profile minimal -c rustfmt -c clippy --default-toolchain " + v + "'",
			"ln -sf /home/agent/.cargo/bin/* /usr/local/bin/",
		},
		Build:   []string{"sh.rustup.rs", "static.rust-lang.org"},
		Runtime: runtime,
		markers: []string{"rustup", "cargo"},
	}}
}

func (s scanner) ruby() []Finding {
	if !s.wants("ruby", "Gemfile") {
		return nil
	}
	from := "Gemfile"
	if s.chosen("Gemfile") {
		from = "chosen"
	}
	f := Finding{
		Tool: "ruby", Title: "Ruby (Debian trixie's)", From: from, Pinned: true,
		Apt: []string{"ruby-full", "build-essential"}, Build: []string{}, Runtime: rubyHosts, markers: []string{"ruby"},
	}
	want := s.firstLine(".ruby-version")
	if want == "" {
		want = s.tools["ruby"]
	}
	if want != "" {
		f.Note = "the project asks for Ruby " + want + "; Debian trixie's ruby is 3.3"
	}
	return []Finding{f}
}

func (s scanner) java() []Finding {
	if !s.wants("java", "pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle.kts") {
		return nil
	}
	switch {
	case s.has("pom.xml"):
		return []Finding{{Tool: "java", Title: "Java 21 + Maven (Debian trixie's)", From: "pom.xml", Pinned: true,
			Apt: []string{"default-jdk-headless", "maven"}, Build: []string{}, Runtime: mavenHosts, markers: []string{"jdk"}}}
	case s.has("build.gradle"), s.has("build.gradle.kts"), s.has("settings.gradle.kts"):
		return []Finding{{Tool: "java", Title: "Java 21 (Debian trixie's) for Gradle", From: "build.gradle", Pinned: true,
			Apt: []string{"default-jdk-headless"}, Build: []string{}, Runtime: append(append([]Host{}, gradleHosts...), mavenHosts...), markers: []string{"jdk"}}}
	}
	return []Finding{{Tool: "java", Title: "Java 21 (Debian trixie's)", From: "chosen", Pinned: true,
		Apt: []string{"default-jdk-headless"}, Build: []string{}, Runtime: mavenHosts, markers: []string{"jdk"}}}
}

func (s scanner) make() []Finding {
	var out []Finding
	if s.wants("cmake", "CMakeLists.txt") {
		from := "CMakeLists.txt"
		if s.chosen("CMakeLists.txt") {
			from = "chosen"
		}
		out = append(out, Finding{Tool: "cmake", Title: "CMake and a C/C++ compiler", From: from, Pinned: true,
			Apt: []string{"build-essential", "cmake"}, Build: []string{}, Runtime: []Host{}, markers: []string{"cmake"}})
	}
	// make is in every template: only a scan of the folder lists it.
	if s.opts.Want == nil && (s.has("Makefile") || s.has("GNUmakefile") || s.has("makefile")) {
		out = append(out, Finding{Tool: "make", Title: "make", From: "Makefile", Pinned: true,
			Apt: []string{"make"}, Build: []string{}, Runtime: []Host{}, markers: []string{" make", "build-essential"}})
	}
	return out
}

func uniqSorted(list []string) []string {
	sort.Strings(list)
	out := list[:0]
	for i, v := range list {
		if i == 0 || v != list[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	return slices.Contains(list, s)
}

// layerRef is name@version when a layer can be cached by that version,
// else "" (the finding's init installs it).
func layerRef(name, version string) string {
	if !layer.Exact(name, version) {
		return ""
	}
	return name + "@" + version
}

// LayerTools are the tools detection installs as layers (when it can): a
// layer for one of them in a mesh entry is detection's to replace.
var LayerTools = []string{"go", "node", "pnpm", "yarn", "rust", "python", "uv", "pyenv", "conda"}
