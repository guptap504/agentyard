package layer

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct{ ref, err string }{
		{"go@1.27.5", ""},
		{"node@26.15.1", ""},
		{"pnpm@9", ""},
		{"go", "want name@version"},
		{"go@1.27", "exact version"},
		{"go@latest", "exact version"},
		{"go@1.27.5; rm -rf /", "exact version"},
		{"ruby@3.4.1", "no ruby layer"},
		{"pnpm@9 && x", "exact version"},
	} {
		_, _, err := Parse(tc.ref)
		if (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("Parse(%q) = %v, want %q", tc.ref, err, tc.err)
		}
	}
}

func TestResolve(t *testing.T) {
	ls, err := Resolve([]string{"claude@2.1.351", "node@26.15.1", "pnpm@9.15.0"}, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 3 || ls[2].Needs[0] != "node@26.15.1" {
		t.Fatalf("layers = %+v", ls)
	}
	if !strings.HasPrefix(ls[0].Key(), "claude-2.1.351-arm64-") || ls[0].Guest() != Mount+"/"+ls[0].Key() {
		t.Errorf("key %q, guest %q", ls[0].Key(), ls[0].Guest())
	}
	if _, err := Resolve([]string{"pnpm@9"}, "arm64"); err == nil || !strings.Contains(err.Error(), "needs a node layer") {
		t.Errorf("pnpm without node: %v", err)
	}
	if _, err := Resolve([]string{"go@1.27.5", "go@1.26.0"}, "arm64"); err == nil {
		t.Error("two versions of go accepted")
	}
	if _, err := Resolve([]string{"go@1.27.5", "go@1.27.5"}, "arm64"); err != nil {
		t.Errorf("a repeated ref: %v", err)
	}
}

func TestKey(t *testing.T) {
	key := func(refs ...string) string {
		ls, err := Resolve(refs, "arm64")
		if err != nil {
			t.Fatal(err)
		}
		return ls[len(ls)-1].Key()
	}
	a := key("go@1.27.5")
	if a != key("go@1.27.5") {
		t.Error("key not stable")
	}
	if a == key("go@1.27.4") {
		t.Error("version not in key")
	}
	if ls, _ := Resolve([]string{"go@1.27.5"}, "amd64"); ls[0].Key() == a {
		t.Error("arch not in key")
	}
	if key("node@26.15.1", "pnpm@9") == key("node@26.15.0", "pnpm@9") {
		t.Error("a needed layer's version not in the key")
	}
}

func TestFillScript(t *testing.T) {
	ls, _ := Resolve([]string{"node@26.15.1", "pnpm@9"}, "amd64")
	s := FillScript(ls[1], "/out", ls[0].PathDirs())
	for _, want := range []string{
		"ARCH=amd64",
		"export PATH=" + ls[0].Guest() + "/bin:$PATH",
		`--prefix "$L" pnpm@9`,
		"O='/out'",
		`cp -a --no-preserve=ownership "$L/." "$O/"`,
		"names that differ only in case",
		"exit 3",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("fill script missing %q:\n%s", want, s)
		}
	}
	if _, err := exec.LookPath("sh"); err != nil {
		return // no sh to check the syntax with (Windows without Git)
	}
	if err := exec.Command("sh", "-n", "-c", s).Run(); err != nil {
		t.Errorf("fill script doesn't parse: %v\n%s", err, s)
	}
}

func TestProfileHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook runs in the Linux guest's login shell; Windows' sh (MSYS) rewrites PATH as it logs in")
	}
	run := func(path, layers string) string {
		c := exec.Command("sh", "-c", ProfileHook+`printf %s "$PATH"`)
		c.Env = []string{"PATH=" + path, "AGENTYARD_PATH=" + layers}
		out, err := c.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if got := run(BasePath, "/opt/layers/go/bin:/opt/layers/c/bin"); got != "/opt/layers/go/bin:/opt/layers/c/bin:"+BasePath {
		t.Errorf("login PATH = %q", got)
	}
	already := "/opt/layers/go/bin:/opt/layers/c/bin:" + BasePath
	if got := run(already, "/opt/layers/go/bin:/opt/layers/c/bin"); got != already {
		t.Errorf("added twice: %q", got)
	}
	if got := run(BasePath, ""); got != BasePath {
		t.Errorf("no layers: %q", got)
	}
}

// Asked for each agent at each look at the mesh, the catalogue is kept.
func TestCatalogueKept(t *testing.T) {
	Known()
	if n := testing.AllocsPerRun(10, func() { Has("go") }); n > 0 {
		t.Errorf("%v allocations a lookup", n)
	}
}
