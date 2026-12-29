package detect

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestLoadReleases(t *testing.T) {
	load := func(content string) *Releases {
		t.Helper()
		home := t.TempDir()
		if content != "" {
			if err := os.WriteFile(filepath.Join(home, ReleasesFile), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return LoadReleases(home)
	}
	for name, content := range map[string]string{
		"none": "", "damaged": `{"go":`, "another shape": `[1]`,
		"older": `{"go":{"1.27":"1.27.1"},"node":{"26":"26.0.0"},"node_default":24,"rust":"1.90.0","uv":"0.9.0","miniforge":"26.9.4-1"}`,
		"hostile": `{"go":{"1.27":"1.27.9; rm -rf /","1.28":"1.29.1","9":"9.9.9","1.30":"1.30.0/../../x"},"node":{"26":"27.0.0","28":"$(id).1.1"},"node_default":28,
			"rust":"nightly","uv":"9.9.9-1","miniforge":"27.1.1-0\n"}`,
	} {
		if r := load(content); !reflect.DeepEqual(r, builtIn()) {
			t.Errorf("%s: %+v", name, r)
		}
	}

	r := load(`{"go":{"1.27":"1.27.10","1.28":"1.28.0"},"node":{"24":"24.99.0","28":"28.1.0"},"node_default":28,"rust":"1.200.0","uv":"0.99.0","miniforge":"26.11.0-10"}`)
	layers := func(files map[string]string, o Options) []string {
		o.Releases = r
		return Propose(ScanWith(project(t, files), o)).Layers
	}
	for _, c := range []struct {
		files map[string]string
		o     Options
		want  []string
	}{
		{map[string]string{"go.mod": "module x\n"}, Options{}, []string{"go@1.28.0"}},
		{map[string]string{"go.mod": "module x\n\ngo 1.27\n"}, Options{}, []string{"go@1.27.10"}},
		{map[string]string{"go.mod": "module x\n\ngo 1.26.1\n\ntoolchain go1.26.3\n"}, Options{}, []string{"go@1.26.3"}},
		{map[string]string{"package.json": "{}"}, Options{}, []string{"node@28.1.0"}},
		{map[string]string{"package.json": "{}", ".nvmrc": "24"}, Options{}, []string{"node@24.99.0"}},
		{map[string]string{"package.json": "{}", ".nvmrc": "v24.1.0"}, Options{}, []string{"node@24.1.0"}},
		{map[string]string{"Cargo.toml": ""}, Options{}, []string{"rust@1.200.0"}},
		{map[string]string{"requirements.txt": ""}, Options{}, []string{"uv@0.99.0", "python@" + DebianPy}},
		{map[string]string{"requirements.txt": ""}, Options{Python: PyConda}, []string{"conda@26.11.0-10"}},
	} {
		if got := layers(c.files, c.o); !slices.Equal(got, c.want) {
			t.Errorf("%v: %v, not %v", c.files, got, c.want)
		}
	}
	if NodeLatest[28] != "" || GoLatest["1.28"] != "" {
		t.Error("what was found got into the built-in ones, which agents' own Node layer uses")
	}
}
