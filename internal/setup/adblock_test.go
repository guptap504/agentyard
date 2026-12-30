package setup

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/adblock"
	"github.com/guptap504/agentyard/internal/harness"
)

func TestNewestAdBlocker(t *testing.T) {
	const page = "https://api.github.com/repos/uBlockOrigin/uBOL-home/releases/latest"
	sum := strings.Repeat("b", 64)
	of := func(tag, name, digest string) map[string]string {
		return map[string]string{page: `{"tag_name":"` + tag + `","assets":[{"name":"uBOLite_` + tag + `.firefox.xpi","digest":"sha256:` + strings.Repeat("c", 64) + `"},{"name":"` + name + `","digest":"` + digest + `"}]}`}
	}
	r, err := newestAdBlocker(t.Context(), pages(of("2027.101.5", "uBOLite_2027.101.5.chromium.zip", "sha256:"+sum)))
	if err != nil || r.Version != "2027.101.5" || r.Sums["linux/arm64"] != sum || len(r.Sums) != len(browserPlatforms) || !harness.Older(AdBlockerVersion, r.Version) {
		t.Errorf("%+v %v", r, err)
	}
	if err := adBlockerRelease(AdBlockerVersion, adBlockerSum).Check(); err != nil {
		t.Error(err)
	}
	for what, ps := range map[string]map[string]string{
		"no page": {}, "no json": {page: "<html>"}, "nothing": {page: "{}"},
		"a strange version": of("../../x", "uBOLite_../../x.chromium.zip", "sha256:"+sum),
		"no build":          of("2027.101.5", "uBOLite_2027.101.5.edge.zip", "sha256:"+sum),
		"no sum":            of("2027.101.5", "uBOLite_2027.101.5.chromium.zip", ""),
		"a sum that isn't":  of("2027.101.5", "uBOLite_2027.101.5.chromium.zip", "sha256:abc"),
	} {
		if r, err := newestAdBlocker(t.Context(), pages(ps)); err == nil {
			t.Errorf("%s: %+v", what, r)
		}
	}
}

func TestAdBlocker(t *testing.T) {
	works := zipOf(t, map[string]string{"manifest.json": `{"name":"uBO Lite","manifest_version":3,"version":"1"}`, "js/background.js": "x", "rulesets/main/easylist.json": "[]"})
	files := map[string][]byte{}
	put := func(v string, b []byte) {
		files[adBlockerURL(v)] = b
		harness.Know(AdBlocker, adBlockerRelease(v, shaOf(b)))
	}
	put("2027.101.1", works)
	put("2027.102.1", works)
	put("2027.103.1", zipOf(t, map[string]string{"readme.txt": "x"}))
	put("2027.104.1", zipOf(t, map[string]string{"manifest.json": "{}", "../../out": "x"}))
	t.Cleanup(func() { harness.Use(AdBlocker, ""); harness.Avoid(AdBlocker, "") })
	n := 0
	o := Options{Home: t.TempDir(), GOOS: "darwin", GOARCH: "arm64", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		n++
		if b, ok := files[r.URL.String()]; ok {
			return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(b))}, nil
		}
		return nil, errors.New("offline")
	})}}
	dir, err := InstallAdBlocker(t.Context(), o, nil, "2027.101.1")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Name, Key string
		V         int `json:"manifest_version"`
	}
	b, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err := json.Unmarshal(b, &m); err != nil || m.Name != "uBO Lite" || m.V != 3 || m.Key != adblock.Key {
		t.Errorf("%s %v", b, err)
	}
	// It isn't used before it passed its check.
	if _, v, ok := AdBlockerInstalled(o.Home); ok {
		t.Errorf("%s is used unchecked", v)
	}
	if err := PassAdBlocker(dir); err != nil {
		t.Fatal(err)
	}
	harness.Use(AdBlocker, "2027.102.1") // which isn't here yet
	if d, v, _ := AdBlockerInstalled(o.Home); d != dir || v != "2027.101.1" {
		t.Errorf("starts with %s", v)
	}
	if _, err := InstallAdBlocker(t.Context(), o, nil, "2027.101.1"); err != nil || n != 1 {
		t.Errorf("again: %v, %d downloads", err, n)
	}
	for v, what := range map[string]string{"2027.103.1": "no extension", "2027.104.1": "a file outside", "2027.105.1": "an unknown one", "../x": "no version"} {
		if d, err := InstallAdBlocker(t.Context(), o, nil, v); err == nil {
			t.Errorf("%s was installed in %s", what, d)
		}
	}
	files[adBlockerURL("2027.102.1")] = []byte("another file")
	if _, err := InstallAdBlocker(t.Context(), o, nil, "2027.102.1"); err == nil {
		t.Error("a file with another sum was installed")
	}
	if fileExists(filepath.Join(o.Home, "out")) || fileExists(filepath.Join(Dir(o.Home), "out")) {
		t.Error("it wrote outside its folder")
	}
	files[adBlockerURL("2027.102.1")] = works
	if dir, err = InstallAdBlocker(t.Context(), o, nil, "2027.102.1"); err != nil {
		t.Fatal(err)
	}
	_ = PassAdBlocker(dir)
	RemoveAdBlockers(t.Context(), o, nil)
	if got, _ := filepath.Glob(filepath.Join(adBlockerDirs(o.Home), "*")); len(got) != 2 || got[0] != dir || got[1] != dir+".passed" {
		t.Errorf("left: %q", got)
	}
	if err := DropAdBlocker(t.Context(), o); err != nil || dirExists(adBlockerDirs(o.Home)) {
		t.Error("it wasn't removed:", err)
	}
}

// The name that Chromium gives an extension is of its key's SHA-256.
func TestAdBlockerID(t *testing.T) {
	if got := extensionID(t, adblock.Key); got != adblock.ID {
		t.Errorf("the key's is %s, not %s", got, adblock.ID)
	}
}

func extensionID(t *testing.T, key string) string {
	der, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}
	id := []byte(shaOf(der)[:32])
	for i, c := range id {
		n, _ := strconv.ParseUint(string(c), 16, 8)
		id[i] = 'a' + byte(n)
	}
	return string(id)
}
