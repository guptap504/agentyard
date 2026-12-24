package detect

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestScanGo(t *testing.T) {
	for _, tc := range []struct {
		mod, want, from string
	}{
		{"module x\n\ngo 1.27\n", "1.27.5", "go.mod go 1.27"},
		{"module x\n\ngo 1.27.1\n", "1.27.5", "go.mod go 1.27.1"},
		{"module x\n\ngo 1.26.0\n\ntoolchain go1.26.3\n", "1.26.3", "go.mod toolchain line"},
		{"module x\n\ngo 1.22\n", "1.22.0", "go.mod go 1.22"},
		{"module x\n\ngo 1.20\n", "1.20", "go.mod go 1.20"},
		{"module x\n", GoDefault, "go.mod"},
	} {
		fs := Scan(project(t, map[string]string{"go.mod": tc.mod}))
		if len(fs) != 1 || fs[0].Title != "Go "+tc.want || fs[0].From != tc.from {
			t.Errorf("%q: %+v", tc.mod, fs)
			continue
		}
		if want := "curl -fsSL https://go.dev/dl/go" + tc.want + ".linux-$(dpkg --print-architecture).tar.gz | tar -C /usr/local -xz"; fs[0].Init[0] != want {
			t.Errorf("init = %q", fs[0].Init[0])
		}
	}
	// Go is a layer, so the template build fetches nothing for it; the
	// e2e mesh's defaults list the same layer.
	p := Propose(Scan(project(t, map[string]string{"go.mod": "module x\ngo 1.27\n"})))
	if !reflect.DeepEqual(p.Layers, []string{"go@1.27.5"}) || len(p.Init) != 0 || len(p.Build) != 0 ||
		!reflect.DeepEqual(p.EgressNames(), []string{"proxy.golang.org", "sum.golang.org"}) {
		t.Errorf("proposal = %+v", p)
	}
	b, _ := os.ReadFile("../../e2e/mesh.yaml")
	if !strings.Contains(string(b), "layers: [go@1.27.5]") {
		t.Error("e2e/mesh.yaml lacks layers: [go@1.27.5]")
	}
}

func TestScanNode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  map[string]string
		tools  []string // titles
		init   []string // substrings, in order
		hosts  []string
		layers []string
	}{
		{"npm, engines range", map[string]string{"package.json": `{"engines":{"node":">=20"}}`, "package-lock.json": "{}"},
			[]string{"Node 26.15.1"}, nil, []string{"registry.npmjs.org"}, []string{"node@26.15.1"}},
		{"nvmrc exact + pnpm packageManager", map[string]string{"package.json": `{"packageManager":"pnpm@9.12.0+sha512.abc"}`, ".nvmrc": "v22.11.0\n", "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"},
			[]string{"Node 22.11.0", "pnpm 9.12.0"}, nil, []string{"registry.npmjs.org"}, []string{"node@22.11.0", "pnpm@9.12.0"}},
		{"pnpm from the lockfile", map[string]string{"package.json": `{}`, "pnpm-lock.yaml": "lockfileVersion: '6.0'\n"},
			[]string{"Node 26.15.1", "pnpm 8"}, nil, []string{"registry.npmjs.org"}, []string{"node@26.15.1", "pnpm@8"}},
		{"yarn classic", map[string]string{"package.json": `{"engines":{"node":"^20.1"}}`, "yarn.lock": "# yarn lockfile v1\n"},
			[]string{"Node 20.20.2", "yarn 1.22.22"}, nil, []string{"registry.npmjs.org", "registry.yarnpkg.com"}, []string{"node@20.20.2", "yarn@1.22.22"}},
		{"yarn berry", map[string]string{"package.json": `{"packageManager":"yarn@4.5.1"}`, "yarn.lock": "__metadata:\n  version: 8\n"},
			[]string{"Node 26.15.1", "yarn 4.5.1"}, nil, []string{"registry.npmjs.org", "registry.yarnpkg.com"}, []string{"node@26.15.1", "yarn@4.5.1"}},
		{"bun", map[string]string{"package.json": `{}`, "bun.lock": "{}"},
			[]string{"Node 26.15.1", "bun 1.4.5"}, []string{AptPrefix + "unzip", "bun-v1.4.5/bun-linux-$(uname -m | sed s/x86_64/x64-baseline/).zip"}, []string{"registry.npmjs.org"}, []string{"node@26.15.1"}},
	} {
		fs := Scan(project(t, tc.files))
		var titles []string
		for _, f := range fs {
			titles = append(titles, f.Title)
		}
		if !reflect.DeepEqual(titles, tc.tools) {
			t.Errorf("%s: titles %v", tc.name, titles)
		}
		p := Propose(fs)
		joined := strings.Join(p.Init, "\n")
		at := 0
		for _, sub := range tc.init {
			i := strings.Index(joined[at:], sub)
			if i < 0 {
				t.Errorf("%s: init lacks %q (in order):\n%s", tc.name, sub, joined)
				break
			}
			at += i
		}
		if !reflect.DeepEqual(p.EgressNames(), tc.hosts) {
			t.Errorf("%s: egress %v", tc.name, p.EgressNames())
		}
		if !reflect.DeepEqual(p.Layers, tc.layers) {
			t.Errorf("%s: layers %v, want %v", tc.name, p.Layers, tc.layers)
		}
		for _, l := range p.Init {
			if !Owns(l) {
				t.Errorf("%s: Owns(%q) = false", tc.name, l)
			}
		}
	}
}

func TestScanOthers(t *testing.T) {
	// Python with uv and a .python-version: both are layers, so the
	// template gets nothing.
	p := Propose(Scan(project(t, map[string]string{"pyproject.toml": "[project]\nname='x'\n", "uv.lock": "", ".python-version": "3.12\n"})))
	if len(p.Init) != 0 || !reflect.DeepEqual(p.Layers, []string{"uv@" + UVVersion, "python@3.12"}) {
		t.Errorf("uv: init %q, layers %v", p.Init, p.Layers)
	}
	// No version asked for: Debian's minor, as a layer.
	if p := Propose(Scan(project(t, map[string]string{"requirements.txt": "flask\n"}))); !reflect.DeepEqual(p.Layers, []string{"uv@" + UVVersion, "python@" + DebianPy}) || len(p.Init) != 0 {
		t.Errorf("pip: init %q, layers %v", p.Init, p.Layers)
	}
	// Not a CPython version: Debian's python3 and a note, as before.
	if p := Propose(Scan(project(t, map[string]string{"requirements.txt": "", ".python-version": "pypy3.10\n"}))); len(p.Layers) != 0 || p.Init[0] != AptPrefix+"python3-pip >/dev/null" {
		t.Errorf("pypy: init %q, layers %v", p.Init, p.Layers)
	}
	if !reflect.DeepEqual(p.EgressNames(), []string{"pypi.org", "files.pythonhosted.org"}) {
		t.Errorf("uv egress %v", p.EgressNames())
	}
	// An exact .python-version is the layer's version.
	fs := Scan(project(t, map[string]string{"requirements.txt": "flask\n", ".python-version": "3.11.4\n"}))
	if len(fs) != 2 || fs[1].Tool != "python" || fs[1].Layer != "python@3.11.4" || fs[1].Note != "" {
		t.Errorf("pip: %+v", fs)
	}
	// Rust: a layer at the pinned version; a toolchain file's channel wins.
	p = Propose(Scan(project(t, map[string]string{"Cargo.toml": "[package]\n"})))
	if len(p.Init) != 0 || !reflect.DeepEqual(p.Layers, []string{"rust@" + RustDefault}) {
		t.Errorf("rust: init %q, layers %v", p.Init, p.Layers)
	}
	if !reflect.DeepEqual(p.EgressNames(), []string{"index.crates.io", "static.crates.io", "crates.io"}) {
		t.Errorf("rust egress %v", p.EgressNames())
	}
	fs = Scan(project(t, map[string]string{"Cargo.toml": "", "rust-toolchain.toml": "[toolchain]\nchannel = \"nightly-2026-01-01\"\n"}))
	if fs[0].Pinned || !strings.Contains(fs[0].Init[0], "nightly-2026-01-01") || fs[0].Runtime[len(fs[0].Runtime)-1].Name != "static.rust-lang.org" {
		t.Errorf("rust-toolchain.toml: %+v", fs[0])
	}
	// Ruby, Java, make: Debian packages in one apt line, less the base's
	// (make, build-essential).
	p = Propose(Scan(project(t, map[string]string{"Gemfile": "", "pom.xml": "", "Makefile": ""})))
	if want := AptPrefix + "default-jdk-headless maven ruby-full >/dev/null"; len(p.Init) != 1 || p.Init[0] != want {
		t.Errorf("apt: %q", p.Init)
	}
	// A Makefile alone needs nothing the base lacks.
	if m := Propose(Scan(project(t, map[string]string{"Makefile": ""}))); len(m.Init) != 0 || len(m.Findings) != 1 {
		t.Errorf("make alone: %q", m.Init)
	}
	if !reflect.DeepEqual(p.Build, []string{"deb.debian.org"}) || !KnownHost("rubygems.org") || !KnownHost("repo.maven.apache.org") || KnownHost("example.com") {
		t.Errorf("build %v", p.Build)
	}
	// Nothing to find.
	if fs := Scan(project(t, map[string]string{"README.md": "hi"})); len(fs) != 0 {
		t.Errorf("empty: %+v", fs)
	}
	if p := Propose(nil); len(p.Init) != 0 || p.Egress == nil {
		t.Errorf("empty proposal %+v", p)
	}
}

func TestCovered(t *testing.T) {
	fs := Scan(project(t, map[string]string{"go.mod": "module x\ngo 1.27\n"}))
	if !fs[0].Covered("curl -fsSL https://go.dev/dl/go1.26.1.linux-arm64.tar.gz | tar -C /usr/local -xz") || !fs[0].Covered("apt-get install -y golang") ||
		fs[0].Covered("apt-get install -y neovim") {
		t.Error("Covered")
	}
}

// pnpm needs a node layer to be one; without it (node installed by other
// init lines) it falls back to its init line.
func TestPnpmWithoutNodeLayer(t *testing.T) {
	fs := Scan(project(t, map[string]string{"package.json": `{"packageManager":"pnpm@9.12.0"}`}))
	var noNode []Finding
	for _, f := range fs {
		if f.Tool != "node" {
			noNode = append(noNode, f)
		}
	}
	p := Propose(noNode)
	if len(p.Layers) != 0 || len(p.Init) != 1 || !strings.Contains(p.Init[0], "pnpm@9.12.0") {
		t.Errorf("proposal = %+v", p)
	}
}

// Python's environment: uv unless the project has an environment.yml
// (conda), or whichever the user picks; each is a layer.
func TestPythonEnvironments(t *testing.T) {
	req := map[string]string{"requirements.txt": "flask\n", ".python-version": "3.12\n"}
	cases := []struct {
		name   string
		files  map[string]string
		python string
		layers []string
		egress []string
	}{
		{"auto: uv", req, "", []string{"uv@" + UVVersion, "python@3.12"}, []string{"pypi.org", "files.pythonhosted.org"}},
		{"pyenv", req, PyPyenv, []string{"pyenv@3.12"}, []string{"pypi.org", "files.pythonhosted.org"}},
		{"conda", req, PyConda, []string{"conda@" + MiniforgeVersion}, []string{"conda.anaconda.org", "pypi.org", "files.pythonhosted.org"}},
		{"auto: conda for environment.yml", map[string]string{"environment.yml": "name: x\n"}, "", []string{"conda@" + MiniforgeVersion}, []string{"conda.anaconda.org", "pypi.org", "files.pythonhosted.org"}},
		{"uv over environment.yml", map[string]string{"environment.yml": "name: x\n"}, PyUV, []string{"uv@" + UVVersion, "python@" + DebianPy}, []string{"pypi.org", "files.pythonhosted.org"}},
	}
	for _, tc := range cases {
		p := Propose(ScanWith(project(t, tc.files), Options{Python: tc.python}))
		if !reflect.DeepEqual(p.Layers, tc.layers) || len(p.Init) != 0 || !reflect.DeepEqual(p.EgressNames(), tc.egress) {
			t.Errorf("%s: layers %v, init %q, egress %v", tc.name, p.Layers, p.Init, p.EgressNames())
		}
	}
	// pyenv for a version no layer has falls back to Debian's python3.
	if p := Propose(ScanWith(project(t, map[string]string{"requirements.txt": "", ".python-version": "pypy3.10\n"}), Options{Python: PyPyenv})); len(p.Layers) != 0 || len(p.Init) != 1 {
		t.Errorf("pyenv pypy: layers %v, init %q", p.Layers, p.Init)
	}
	if PyFlavorProblem("poetry") == "" || PyFlavorProblem("conda") != "" || PyFlavorProblem("") != "" {
		t.Error("PyFlavorProblem")
	}
}

// Chosen toolchains: exactly those, at the folder's version when it names
// one, else the pinned default; what the folder has but wasn't chosen is
// left out, and an empty choice gives nothing.
func TestChosenToolchains(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\ngo 1.26\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"x"}`), 0o644)

	tools := func(fs []Finding) (out []string) {
		for _, f := range fs {
			out = append(out, f.Tool+" "+f.Layer+" "+f.From)
		}
		return out
	}
	got := tools(ScanWith(dir, Options{Want: []string{"go", "python"}}))
	want := []string{"go go@" + GoLatest["1.26"] + " go.mod go 1.26", "uv uv@" + UVVersion + " the uv Python environment", "python python@" + DebianPy + " chosen"}
	if !slices.Equal(got, want) {
		t.Errorf("go+python:\n got %q\nwant %q", got, want)
	}
	if got := tools(ScanWith(dir, Options{Want: []string{"rust", "node"}})); !slices.Equal(got, []string{"node node@" + NodeLatest[NodeDefault] + " package.json", "rust rust@" + RustDefault + " chosen"}) {
		t.Errorf("node+rust: %q", got)
	}
	if got := ScanWith(dir, Options{Want: []string{}}); len(got) != 0 {
		t.Errorf("none chosen: %q", tools(got))
	}
	if got := tools(ScanWith(t.TempDir(), Options{Want: []string{"go", "java", "cmake"}})); len(got) != 3 || !strings.HasPrefix(got[0], "go go@"+GoDefault+" chosen") {
		t.Errorf("empty folder: %q", got)
	}
	if got := FoundIn(dir); len(got) != 2 || got[0] != (Found{"go", "go.mod"}) || got[1] != (Found{"node", "package.json"}) {
		t.Errorf("found: %v", got)
	}
	if got := ToolchainsOf([]string{"go@1.27.5", "uv@0.13.17", "python@3.13"}, []string{AptPrefix + "ruby-full build-essential"}); !slices.Equal(got, []string{"go", "python", "ruby"}) {
		t.Errorf("of an entry: %v", got)
	}
	if ToolchainProblem([]string{"go", "zig"}) == "" || ToolchainProblem([]string{"go", "node"}) != "" {
		t.Error("toolchain names aren't checked")
	}
}
