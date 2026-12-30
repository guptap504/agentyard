package setup

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"

	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/sys"
)

const cefIndex = "https://cef-builds.spotifycdn.com/index.json"

// cefPage is CEF's list, with each platform's builds: "channel version type".
func cefPage(of map[string][]string) string {
	var ps []string
	for p, builds := range of {
		var vs []string
		for _, b := range builds {
			f := strings.Fields(b)
			vs = append(vs, `{"cef_version":"`+f[1]+`","channel":"`+f[0]+`","files":[{"type":"standard","name":"x"},{"type":"`+f[2]+`","name":"cef_binary_`+f[1]+`_`+p+`_minimal.tar.xz"}]}`)
		}
		ps = append(ps, `"`+p+`":{"versions":[`+strings.Join(vs, ",")+`]}`)
	}
	return "{" + strings.Join(ps, ",") + "}"
}

func TestNewestBrowser(t *testing.T) {
	sum := strings.Repeat("a", 64)
	at := func(v, p string) string {
		return "https://cef-builds.spotifycdn.com/cef_binary_" + strings.ReplaceAll(v, "+", "%2B") + "_" + p + "_minimal.tar.xz.sha256"
	}
	const old, want = "150.0.26+g1111111+chromium-150.0.1.2", "156.0.35+g2222222+chromium-156.0.3.4"
	list := map[string][]string{
		"macosarm64": {"stable " + old + " minimal", "stable " + want + " minimal", "beta 157.0.1+g3+chromium-157.0.0.1 minimal",
			"stable 156.0.36+g4+chromium-156.0.3.5 standard", "stable 156.0.9+g4+chromium-156.0.3.1 minimal", "stable 158.0.1+g5+chromium-158.0.0.1 minimal", "stable ../../9+g6 minimal"},
		"macosx64":   {"stable " + old + " minimal", "stable " + want + " minimal", "stable 156.0.36+g4+chromium-156.0.3.5 minimal"},
		"windows64":  {"stable " + old + " minimal", "stable " + want + " minimal", "stable 199.0.1+g7 minimal"},
		"linux64":    {"stable " + old + " minimal", "stable " + want + " minimal", "stable 199.0.2+g7 minimal"},
		"linuxarm64": {"stable " + want + " minimal"},
	}
	r, err := NewestBrowser(t.Context(), pages(map[string]string{cefIndex: cefPage(list), at(want, "macosarm64"): sum + "\n", at(want, "macosx64"): sum, at(want, "windows64"): sum,
		at(want, "linux64"): sum, at(want, "linuxarm64"): sum}))
	if err != nil || r.Version != "156.0.35" || r.Build != "g2222222+chromium-156.0.3.4" || len(r.Sums) != 5 || r.Sums["darwin/arm64"] != sum {
		t.Errorf("%+v %v", r, err)
	}
	if err := browserBuiltIn().Check(); err != nil {
		t.Error(err)
	}
	for what, ps := range map[string]map[string]string{
		"no json":             {cefIndex: "<html>"},
		"nothing":             {cefIndex: "{}"},
		"one platform":        {cefIndex: cefPage(map[string][]string{"macosx64": list["macosx64"]})},
		"no sum":              {cefIndex: cefPage(list)},
		"a sum that's a page": {cefIndex: cefPage(list), at(want, "macosarm64"): "<html>", at(want, "macosx64"): sum, at(want, "windows64"): sum, at(want, "linux64"): sum, at(want, "linuxarm64"): sum},
		"a strange build": {cefIndex: cefPage(map[string][]string{"macosarm64": {"stable 1.2.3+a/../b minimal"}, "macosx64": {"stable 1.2.3+a/../b minimal"}, "windows64": {"stable 1.2.3+a/../b minimal"},
			"linux64": {"stable 1.2.3+a/../b minimal"}, "linuxarm64": {"stable 1.2.3+a/../b minimal"}}),
			at("1.2.3+a%2F..%2Fb", "macosarm64"): sum, at("1.2.3+a%2F..%2Fb", "macosx64"): sum, at("1.2.3+a%2F..%2Fb", "windows64"): sum,
			at("1.2.3+a%2F..%2Fb", "linux64"): sum, at("1.2.3+a%2F..%2Fb", "linuxarm64"): sum},
	} {
		if r, err := NewestBrowser(t.Context(), pages(ps)); err == nil {
			t.Errorf("%s: %+v", what, r)
		}
	}
}

func xzOf(t *testing.T, b []byte) []byte {
	var out bytes.Buffer
	w, err := xz.NewWriter(&out)
	if err == nil {
		_, err = w.Write(b)
	}
	if err = errors.Join(err, w.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// browserTar is a build of CEF's as it's for a system.
func browserTar(goos, version string) []entry {
	top := "cef_binary_" + version + "+gabc_" + goos + "_minimal/"
	list := []entry{
		{name: top + "LICENSE.txt", body: "BSD"}, {name: top + "CREDITS.html", body: "<p>"}, {name: top + "README.txt", body: "x"},
		{name: top + "include/cef_app.h", body: "x"},
	}
	if goos == "darwin" {
		fw := top + "Release/" + browsercheck.FrameworkOn(goos) + "/"
		return append(list, entry{name: top + "Release/cef_sandbox.a", body: "x"},
			entry{name: fw + "Chromium Embedded Framework", body: "engine " + version}, entry{name: fw + "Resources/en.lproj/locale.pak", body: "x"})
	}
	files := []string{"Release/chrome-sandbox", "Release/libcef.so", "Release/libvulkan.so.1", "Resources/icudtl.dat", "Resources/locales/en-US.pak"}
	if goos == "windows" {
		files = []string{"Release/bootstrap.exe", "Release/bootstrapc.exe", "Release/libcef.dll", "Release/libcef.lib", "Resources/icudtl.dat", "Resources/locales/en-US.pak"}
	}
	for _, f := range files {
		list = append(list, entry{name: top + f, body: "x"})
	}
	return list
}

// browserUnpacked is what's kept of it.
var browserUnpacked = map[string][]string{
	"darwin":  {"CREDITS.html", "Chromium Embedded Framework.framework/Chromium Embedded Framework", "Chromium Embedded Framework.framework/Resources/en.lproj/locale.pak", "LICENSE.txt"},
	"windows": {"CREDITS.html", "Chromium/bootstrap.exe", "Chromium/icudtl.dat", "Chromium/libcef.dll", "Chromium/locales/en-US.pak", "LICENSE.txt"},
	"linux":   {"CREDITS.html", "Chromium/icudtl.dat", "Chromium/libcef.so", "Chromium/libvulkan.so.1", "Chromium/locales/en-US.pak", "LICENSE.txt"},
}

func filesIn(dir string) (got []string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	return got
}

// browserHome is a home on a Mac or a Windows computer, and CEF's server with
// two versions. n is how many downloads there were.
func browserHome(t *testing.T, goos, goarch string) (o Options, files map[string][]byte, n *int) {
	files, n = map[string][]byte{}, new(int)
	for _, v := range []string{"9.8.6", "9.8.7"} {
		b := xzOf(t, tarOf(t, browserTar(goos, v)))
		files[browserURL(v, "gabc", goos+"/"+goarch)] = b
		harness.Know(Browser, harness.Release{Version: v, Build: "gabc", Sums: map[string]string{goos + "/" + goarch: shaOf(b)}})
	}
	t.Cleanup(func() {
		harness.Use(Browser, "")
		harness.Avoid(Browser, "")
	})
	o = Options{Home: t.TempDir(), GOOS: goos, GOARCH: goarch}
	o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		*n++
		b, ok := files[strings.ReplaceAll(r.URL.String(), "+", "%2B")]
		if !ok {
			return nil, errors.New("offline")
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(b))}, nil
	})}
	return o, files, n
}

// What's kept of a build, on every system.
func TestBrowserKeeps(t *testing.T) {
	for goos, want := range browserUnpacked {
		o, _, _ := browserHome(t, goos, "amd64")
		dir, err := InstallBrowser(t.Context(), o, nil, "9.8.7")
		if err != nil {
			t.Fatal(err)
		}
		if got := filesIn(dir); !slices.Equal(got, want) {
			t.Errorf("%s: unpacked %q", goos, got)
		}
	}
}

func TestInstallBrowser(t *testing.T) {
	goos := runtime.GOOS
	o, files, n := browserHome(t, goos, "amd64")
	if _, _, ok := BrowserInstalled(o.Home); ok {
		t.Error("installed in an empty home")
	}
	dir, err := InstallBrowser(t.Context(), o, nil, "9.8.7")
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(o.Home, "runtime", "browser", "9.8.7") {
		t.Error(dir)
	}
	if _, _, ok := BrowserInstalled(o.Home); ok {
		t.Error("used before its check")
	}
	if err := PassBrowser(dir); err != nil {
		t.Fatal(err)
	}
	is := func(want string) {
		t.Helper()
		d, v, ok := BrowserInstalled(o.Home)
		if v != want || ok != (want != "") || ok && d != filepath.Join(browserDirs(o.Home), want) {
			t.Errorf("%q %q %v, want %q", d, v, ok, want)
		}
	}
	is("9.8.7") // the built-in one isn't here
	if _, err := InstallBrowser(t.Context(), o, nil, "9.8.7"); err != nil || *n != 1 {
		t.Errorf("again: %v, %d downloads", err, *n)
	}
	old, err := InstallBrowser(t.Context(), o, nil, "9.8.6")
	if err != nil || PassBrowser(old) != nil {
		t.Fatal(err)
	}
	is("9.8.7")
	harness.Use(Browser, "9.8.6")
	is("9.8.6")
	harness.Use(Browser, "9.8.5")
	is("9.8.7")
	harness.Avoid(Browser, "9.8.7")
	is("9.8.6")
	harness.Avoid(Browser, "")

	// What can't be had, or isn't what was published, leaves nothing.
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}
	at := browserURL("9.8.6", "gabc", o.platform())
	good := files[at]
	files[at] = append(slices.Clone(good), 0)
	if _, err := InstallBrowser(t.Context(), o, nil, "9.8.6"); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("another file: %v", err)
	}
	for what, b := range map[string][]byte{"cut off": good[:len(good)/2], "no framework": xzOf(t, tarOf(t, []entry{{name: "x/LICENSE.txt", body: "x"}})),
		"one that leaves": xzOf(t, tarOf(t, []entry{{name: "x/Release/" + browsercheck.Framework + "/../../../../../y", body: "x"}}))} {
		files[at] = b
		harness.Know(Browser, harness.Release{Version: "9.8.6", Build: "gabc", Sums: map[string]string{o.platform(): shaOf(b)}})
		if d, err := InstallBrowser(t.Context(), o, nil, "9.8.6"); err == nil {
			t.Errorf("%s: %s", what, d)
		}
	}
	for _, v := range []string{"9.8.5", "../x", ""} {
		if d, err := InstallBrowser(t.Context(), o, nil, v); err == nil {
			t.Errorf("%q: %s", v, d)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(o.Home, "runtime", "*")); len(left) != 1 {
		t.Errorf("left %q", left)
	}
	if left, _ := filepath.Glob(filepath.Join(browserDirs(o.Home), "*")); len(left) != 1 {
		t.Errorf("left %q", left)
	}
	o.GOOS = "freebsd"
	if _, err := InstallBrowser(t.Context(), o, nil, "9.8.7"); !errors.Is(err, ErrNoBrowser) {
		t.Errorf("on FreeBSD: %v", err)
	}
}

// Of a library only what's loaded is kept, and it's still one.
func TestLoaded(t *testing.T) {
	le := binary.LittleEndian
	b := make([]byte, 64+2*56)
	copy(b, "\x7fELF\x02\x01")
	le.PutUint64(b[32:], 64)    // e_phoff
	le.PutUint64(b[40:], 5000)  // e_shoff
	le.PutUint16(b[54:], 56)    // e_phentsize
	le.PutUint16(b[56:], 2)     // e_phnum
	le.PutUint16(b[58:], 64)    // e_shentsize
	le.PutUint16(b[60:], 9)     // e_shnum
	le.PutUint16(b[62:], 8)     // e_shstrndx
	le.PutUint64(b[64+32:], 60) // p_filesz
	le.PutUint64(b[120+8:], 1000)
	le.PutUint64(b[120+32:], 500)
	whole := append(slices.Clone(b), bytes.Repeat([]byte("x"), 6000)...)
	got, err := io.ReadAll(loaded(bytes.NewReader(whole)))
	if err != nil || len(got) != 1500 || le.Uint64(got[40:]) != 0 || le.Uint32(got[60:]) != 0 || !bytes.Equal(got[64:], whole[64:1500]) {
		t.Errorf("%d bytes, %v", len(got), err)
	}
	for _, cut := range [][]byte{whole[:1200], whole[:100], whole[:20], nil, []byte(strings.Repeat("no library ", 20))} {
		if got, err := io.ReadAll(loaded(bytes.NewReader(cut))); err != nil || len(got) != len(cut) {
			t.Errorf("%d of %d bytes, %v", len(got), len(cut), err)
		}
	}
}

// Old versions go, but for those to keep, what the browser starts with now,
// and one that runs.
func TestRemoveBrowsers(t *testing.T) {
	o := Options{Home: t.TempDir()}
	t.Cleanup(func() { harness.Use(Browser, "") })
	for _, v := range []string{"1.0.0", "1.0.1", "1.0.2", "1.0.3", "1.0.4.new", "mine"} {
		if err := os.MkdirAll(filepath.Join(browserDir(o.Home, v), browsercheck.Framework), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	harness.Use(Browser, "1.0.2")
	if err := PassBrowser(browserDir(o.Home, "1.0.2")); err != nil {
		t.Fatal(err)
	}
	want := []string{"1.0.1", "1.0.2", "mine"}
	if runtime.GOOS != "windows" {
		// The engine program is another one, told which framework to load.
		cmd := sys.Command("/bin/sh", "-c", "read x", "sh", "--framework", filepath.Join(browserDir(o.Home, "1.0.3"), browsercheck.Framework))
		in, err := cmd.StdinPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			t.Fatal(err)
		}
		defer func() { in.Close(); _ = cmd.Wait() }()
		want = []string{"1.0.1", "1.0.2", "1.0.3", "mine"}
	}
	RemoveBrowsers(context.Background(), o, []string{"1.0.1"})
	var got []string
	all, _ := filepath.Glob(filepath.Join(browserDirs(o.Home), "*"))
	for _, d := range all {
		got = append(got, filepath.Base(d))
	}
	if !slices.Equal(got, want) {
		t.Errorf("%q are left, want %q", got, want)
	}
	if runtime.GOOS != "windows" {
		if err := DropBrowser(t.Context(), o); err == nil || !strings.Contains(err.Error(), "is running") || !dirExists(browserDir(o.Home, "1.0.1")) {
			t.Errorf("dropped while it runs: %v", err)
		}
	}
}

func TestDropBrowser(t *testing.T) {
	o := Options{Home: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(browserDir(o.Home, "1.0.0"), browsercheck.Framework), 0o755); err != nil {
		t.Fatal(err)
	}
	pages := filepath.Join(o.Home, "browser", "tabs.json") // the user's
	os.MkdirAll(filepath.Dir(pages), 0o755)
	os.WriteFile(pages, nil, 0o600)
	if err := PassBrowser(browserDir(o.Home, "1.0.0")); err != nil {
		t.Fatal(err)
	}
	if err := DropBrowser(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	if _, v, ok := BrowserInstalled(o.Home); ok {
		t.Errorf("%s is still here", v)
	}
	if !fileExists(pages) {
		t.Error("the user's pages went with it")
	}
}
