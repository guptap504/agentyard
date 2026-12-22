package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/guptap504/agentyard/internal/testpath"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// testKey swaps the built-in release key for one made here, and returns
// its seed for Sign.
func testKey(t *testing.T) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	old := publicKey
	publicKey = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { publicKey = old })
	return base64.StdEncoding.EncodeToString(priv.Seed())
}

// server serves files by name, as a release's download folder does.
func server(t *testing.T, files map[string][]byte) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestFetchVerifies(t *testing.T) {
	seed := testKey(t)
	body, _ := json.Marshal(Manifest{Version: "0.2.0", Assets: map[string]Asset{}})
	sig, err := Sign(body, seed)
	if err != nil {
		t.Fatal(err)
	}
	s := server(t, map[string][]byte{"latest.json": body, "latest.json.sig": []byte(sig + "\n")})
	m, err := Fetch(context.Background(), s.Client(), s.URL)
	if err != nil || m.Version != "0.2.0" {
		t.Fatalf("Fetch = %+v, %v", m, err)
	}
	// The same signature over a changed manifest doesn't verify.
	evil, _ := json.Marshal(Manifest{Version: "9.9.9", Assets: map[string]Asset{}})
	s2 := server(t, map[string][]byte{"latest.json": evil, "latest.json.sig": []byte(sig)})
	if _, err := Fetch(context.Background(), s2.Client(), s2.URL); !errors.Is(err, ErrSignature) {
		t.Fatalf("tampered manifest: %v, want ErrSignature", err)
	}
	// Nor does one by another key.
	other := testKey(t)
	sig3, _ := Sign(body, other)
	publicKey = base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(mustSeed(t, seed)).Public().(ed25519.PublicKey))
	s3 := server(t, map[string][]byte{"latest.json": body, "latest.json.sig": []byte(sig3)})
	if _, err := Fetch(context.Background(), s3.Client(), s3.URL); !errors.Is(err, ErrSignature) {
		t.Fatalf("another key's signature: %v, want ErrSignature", err)
	}
}

func mustSeed(t *testing.T, s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{
		{"0.2.0", "0.1.0", true},
		{"0.10.0", "0.9.3", true},
		{"1.0.0", "1.0.0-rc.1", true},
		{"0.1.0", "0.1.0", false},
		{"0.1.0", "0.2.0", false},
		{"1.0.0-rc.1", "1.0.0", false},
		{"0.2.0", "20261219-dev", false}, // a development build never updates
		{"v0.2.0", "0.1.0", true},
		{"junk", "0.1.0", false},
	} {
		if got := Newer(c.latest, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestDownloadChecksHash(t *testing.T) {
	data := []byte("the archive")
	sum := sha256.Sum256(data)
	s := server(t, map[string][]byte{"a.zip": data})
	dir := t.TempDir()
	a := Asset{Name: "a.zip", URL: s.URL + "/a.zip", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	var counted bytes.Buffer
	p, err := Download(context.Background(), s.Client(), a, dir, &counted)
	if err != nil {
		t.Fatal(err)
	}
	if counted.String() != string(data) {
		t.Errorf("counted %q", counted.String())
	}
	if b, _ := os.ReadFile(p); string(b) != string(data) {
		t.Fatalf("downloaded %q", b)
	}
	bad := a
	bad.Name, bad.SHA256 = "b.zip", strings.Repeat("0", 64)
	bad.URL = s.URL + "/a.zip"
	if _, err := Download(context.Background(), s.Client(), bad, dir, nil); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("wrong hash: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.zip")); !os.IsNotExist(err) {
		t.Fatal("a download with the wrong hash was kept")
	}
	short := a
	short.Name, short.Size = "c.zip", a.Size+5
	if _, err := Download(context.Background(), s.Client(), short, dir, nil); err == nil {
		t.Fatal("a short download passed")
	}
	traversal := a
	traversal.Name = "../x.zip"
	if _, err := Download(context.Background(), s.Client(), traversal, dir, nil); err == nil {
		t.Fatal("an asset name with a path passed")
	}
}

// install makes a fake installed app of version v: on macOS a bundle,
// elsewhere a folder, with release.json and its executable. It returns
// the root and the executable's path.
func install(t *testing.T, parent, v, content string) (root, exe string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		root = filepath.Join(parent, "agentyard.app")
		exe = filepath.Join(root, "Contents", "MacOS", "agentyard-gui")
	} else {
		root = filepath.Join(parent, "agentyard")
		exe = filepath.Join(root, "agentyard-gui")
	}
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte(content), 0o755)
	os.MkdirAll(filepath.Dir(releaseFile(root)), 0o755)
	b, _ := json.Marshal(Release{Version: v, Platform: Platform()})
	os.WriteFile(releaseFile(root), b, 0o644)
	return root, exe
}

func TestStageAndSwap(t *testing.T) {
	work := t.TempDir()
	// The release archive of 0.2.0, packed as the release workflow does.
	newRoot, _ := install(t, filepath.Join(work, "build"), "0.2.0", "new app")
	os.MkdirAll(filepath.Join(newRoot, "linux-arm64"), 0o755)
	os.WriteFile(filepath.Join(newRoot, "linux-arm64", "agentyard"), []byte("guest"), 0o755)
	archive := filepath.Join(work, "agentyard.zip")
	if err := Pack(newRoot, archive); err != nil {
		t.Fatal(err)
	}
	// The installed 0.1.0.
	apps := filepath.Join(work, "Applications")
	root, exe := install(t, apps, "0.1.0", "old app")
	root, _ = filepath.EvalSymlinks(root) // macOS: /var is /private/var
	got, r, err := Root(exe)
	if err != nil || got != root || r.Version != "0.1.0" {
		t.Fatalf("Root = %s, %+v, %v", got, r, err)
	}
	if _, err := Stage(archive, root, "0.3.0"); err == nil {
		t.Fatal("staged an archive of another version")
	}
	staged, err := Stage(archive, root, "0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old app" {
		t.Fatal("staging changed the installed app")
	}
	if err := Swap(root, staged); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new app" {
		t.Fatalf("after the swap the app is %q", b)
	}
	if fi, err := os.Stat(exe); err != nil || (testpath.UnixModes && fi.Mode().Perm()&0o100 == 0) {
		t.Fatalf("the new app isn't executable: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "linux-arm64", "agentyard")); string(b) != "guest" {
		t.Fatal("the guest build didn't come along")
	}
	if _, r, _ := Root(exe); r.Version != "0.2.0" {
		t.Fatalf("installed version %s after the swap", r.Version)
	}
	left, _ := filepath.Glob(filepath.Join(apps, ".*"))
	if len(left) != 1 || !strings.Contains(left[0], ".old-") {
		t.Fatalf("beside the app after the swap: %v (want just the old app)", left)
	}
	Cleanup(root)
	if left, _ := filepath.Glob(filepath.Join(apps, ".*")); len(left) != 0 {
		t.Fatalf("Cleanup left %v", left)
	}
}

func TestRootNeedsARelease(t *testing.T) {
	dir := t.TempDir()
	root, exe := install(t, dir, "0.1.0", "x")
	os.Remove(releaseFile(root))
	if _, _, err := Root(exe); !errors.Is(err, ErrNotRelease) {
		t.Fatalf("Root of a build with no release.json: %v", err)
	}
}

func TestUnzipStaysInside(t *testing.T) {
	for name, entries := range map[string][]string{
		"dot-dot":  {"agentyard/", "../evil"},
		"absolute": {"/etc/evil"},
		"two tops": {"a/x", "b/y"},
	} {
		dir := t.TempDir()
		p := filepath.Join(dir, "a.zip")
		f, _ := os.Create(p)
		zw := zip.NewWriter(f)
		for _, e := range entries {
			w, _ := zw.Create(e)
			w.Write([]byte("x"))
		}
		zw.Close()
		f.Close()
		out := filepath.Join(dir, "out")
		os.Mkdir(out, 0o755)
		if _, err := unzip(p, out); err == nil {
			t.Errorf("%s: unzipped", name)
		}
		if _, err := os.Stat(filepath.Join(dir, "evil")); err == nil {
			t.Errorf("%s: wrote outside", name)
		}
	}
}
