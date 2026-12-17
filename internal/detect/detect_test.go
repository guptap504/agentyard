package detect

import (
	"os"
	"path/filepath"
	"reflect"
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
		if want := "curl -fsSL https://go.dev/dl/go" + tc.want + ".linux-arm64.tar.gz | tar -C /usr/local -xz"; fs[0].Init[0] != want {
			t.Errorf("init = %q", fs[0].Init[0])
		}
	}
	// The e2e mesh's lines, exactly: a project detected as Go 1.27 shares
	// its template with a mesh whose defaults install Go the same way.
	p := Propose(Scan(project(t, map[string]string{"go.mod": "module x\ngo 1.27\n"})))
	want := []string{
		"curl -fsSL https://go.dev/dl/go1.27.5.linux-arm64.tar.gz | tar -C /usr/local -xz",
		"ln -sf /usr/local/go/bin/go /usr/local/bin/go && ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt",
	}
	if !reflect.DeepEqual(p.Init, want) || !reflect.DeepEqual(p.EgressNames(), []string{"proxy.golang.org", "sum.golang.org"}) ||
		!reflect.DeepEqual(p.Build, []string{"dl.google.com", "go.dev"}) {
		t.Errorf("proposal = %+v", p)
	}
	b, _ := os.ReadFile("../../e2e/mesh.yaml")
	for _, l := range want {
		if !strings.Contains(string(b), l) {
			t.Errorf("e2e/mesh.yaml lacks %q", l)
		}
	}
}

func TestScanNode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		tools []string // titles
		init  []string // substrings, in order
		hosts []string
	}{
		{"npm, engines range", map[string]string{"package.json": `{"engines":{"node":">=20"}}`, "package-lock.json": "{}"},
			[]string{"Node 26.15.1"}, []string{"nodejs.org/dist/v26.15.1/node-v26.15.1-linux-arm64.tar.gz"}, []string{"registry.npmjs.org"}},
		{"nvmrc exact + pnpm packageManager", map[string]string{"package.json": `{"packageManager":"pnpm@9.12.0+sha512.abc"}`, ".nvmrc": "v22.11.0\n", "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"},
			[]string{"Node 22.11.0", "pnpm 9.12.0"}, []string{"node-v22.11.0", "npm install -g --no-fund pnpm@9.12.0"}, []string{"registry.npmjs.org"}},
		{"pnpm from the lockfile", map[string]string{"package.json": `{}`, "pnpm-lock.yaml": "lockfileVersion: '6.0'\n"},
			[]string{"Node 26.15.1", "pnpm 8"}, []string{"pnpm@8"}, []string{"registry.npmjs.org"}},
		{"yarn classic", map[string]string{"package.json": `{"engines":{"node":"^20.1"}}`, "yarn.lock": "# yarn lockfile v1\n"},
			[]string{"Node 20.20.2", "yarn 1.22.22"}, []string{"node-v20.20.2", "yarn@1.22.22"}, []string{"registry.npmjs.org", "registry.yarnpkg.com"}},
		{"yarn berry", map[string]string{"package.json": `{"packageManager":"yarn@4.5.1"}`, "yarn.lock": "__metadata:\n  version: 8\n"},
			[]string{"Node 26.15.1", "yarn 4.5.1"}, []string{"@yarnpkg/cli-dist@4.5.1"}, []string{"registry.npmjs.org", "registry.yarnpkg.com"}},
		{"bun", map[string]string{"package.json": `{}`, "bun.lock": "{}"},
			[]string{"Node 26.15.1", "bun 1.4.5"}, []string{AptPrefix + "unzip", "bun-v1.4.5/bun-linux-aarch64.zip"}, []string{"registry.npmjs.org"}},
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
		for _, l := range p.Init {
			if !Owns(l) {
				t.Errorf("%s: Owns(%q) = false", tc.name, l)
			}
		}
	}
}

func TestScanOthers(t *testing.T) {
	// Python with uv and a .python-version Debian doesn't have.
	p := Propose(Scan(project(t, map[string]string{"pyproject.toml": "[project]\nname='x'\n", "uv.lock": "", ".python-version": "3.12\n"})))
	if p.Init[0] != AptPrefix+"python3 python3-pip python3-venv >/dev/null" || !strings.Contains(p.Init[1], "astral-sh/uv/releases/download/"+UVVersion) ||
		p.Init[2] != "su - agent -c 'uv python install 3.12'" {
		t.Errorf("uv: %q", p.Init)
	}
	if !reflect.DeepEqual(p.EgressNames(), []string{"pypi.org", "files.pythonhosted.org"}) {
		t.Errorf("uv egress %v", p.EgressNames())
	}
	// Plain requirements.txt: Debian's python, and a note on the version.
	fs := Scan(project(t, map[string]string{"requirements.txt": "flask\n", ".python-version": "3.11.4\n"}))
	if len(fs) != 1 || fs[0].Tool != "python" || !strings.Contains(fs[0].Note, "asks for Python 3.11.4") {
		t.Errorf("pip: %+v", fs)
	}
	// Rust: rustup minimal, pinned; a toolchain file's channel wins.
	p = Propose(Scan(project(t, map[string]string{"Cargo.toml": "[package]\n"})))
	if p.Init[0] != AptPrefix+"build-essential >/dev/null" || !strings.Contains(p.Init[1], "--profile minimal") || !strings.Contains(p.Init[1], "--default-toolchain "+RustDefault+"'") {
		t.Errorf("rust: %q", p.Init)
	}
	if !reflect.DeepEqual(p.EgressNames(), []string{"index.crates.io", "static.crates.io", "crates.io"}) {
		t.Errorf("rust egress %v", p.EgressNames())
	}
	fs = Scan(project(t, map[string]string{"Cargo.toml": "", "rust-toolchain.toml": "[toolchain]\nchannel = \"nightly-2026-01-01\"\n"}))
	if fs[0].Pinned || !strings.Contains(fs[0].Init[0], "nightly-2026-01-01") || fs[0].Runtime[len(fs[0].Runtime)-1].Name != "static.rust-lang.org" {
		t.Errorf("rust-toolchain.toml: %+v", fs[0])
	}
	// Ruby, Java, make: Debian packages in one apt line.
	p = Propose(Scan(project(t, map[string]string{"Gemfile": "", "pom.xml": "", "Makefile": ""})))
	if want := AptPrefix + "build-essential default-jdk-headless make maven ruby-full >/dev/null"; len(p.Init) != 1 || p.Init[0] != want {
		t.Errorf("apt: %q", p.Init)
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
