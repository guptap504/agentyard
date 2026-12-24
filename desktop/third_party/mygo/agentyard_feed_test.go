//go:build !js

package mygo

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/internal/update"
	"github.com/egoist/mygo/internal/updatehttp"
)

// A feed that's wrong, hostile or slow offers nothing, or an update that
// isn't installed, and leaves nothing beside the app.
func TestBadFeeds(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	key := base64.StdEncoding.EncodeToString(pub)
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "agentyard.app"), 0o755)
	os.WriteFile(filepath.Join(src, "agentyard.app", "x"), bytes.Repeat([]byte("new "), 1000), 0o644)
	var ar bytes.Buffer
	if err := update.WriteArchive(&ar, src, []string{"agentyard.app"}); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(ar.Bytes())
	var url string
	manifest := func(version, target, signedAs string) update.Manifest {
		f := update.File{App: packageIdentifier, Kind: "archive", Target: target, Version: signedAs}
		return update.Manifest{Version: version, URL: url + "/a", Size: int64(ar.Len()), Signature: update.Sign(priv, digest[:]), Signature2: update.SignFile(priv, f, digest[:])}
	}
	here := updateTarget()
	var feed, archive http.HandlerFunc
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			archive(w, r)
		} else {
			feed(w, r)
		}
	}))
	defer srv.Close()
	url = srv.URL
	says := func(v any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { json.NewEncoder(w).Encode(v) }
	}
	text := func(s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, s) }
	}
	whole := func(w http.ResponseWriter, _ *http.Request) { w.Write(ar.Bytes()) }
	slow := func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("{"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	big := manifest("9.0.0", here, "9.0.0")
	big.Size = 1 << 40
	for name, c := range map[string]struct {
		feed, archive http.HandlerFunc
		offered       bool
	}{
		"empty":            {text(""), whole, false},
		"garbage":          {text("<html>login</html>"), whole, false},
		"another's JSON":   {text(`{"version":{"a":1}}`), whole, false},
		"huge":             {text(`{"version":"9.0.0","notes":"` + strings.Repeat("x", 3<<20) + `"}`), whole, false},
		"no URL":           {text(`{"version":"9.0.0"}`), whole, false},
		"the same version": {says(manifest("1.0.0", here, "1.0.0")), whole, false},
		"a lower version":  {says(manifest("0.9.0", here, "0.9.0")), whole, false},
		"slow":             {slow, whole, false},
		"plain HTTP":       {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://example.invalid/", 302) }, whole, false},
		"in circles":       {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", 302) }, whole, false},
		"another platform": {says(manifest("9.0.0", "plan9-mips", "9.0.0")), whole, true},
		"an older archive": {says(manifest("9.0.0", here, "0.9.0")), whole, true},
		"a cut archive":    {says(manifest("9.0.0", here, "9.0.0")), func(w http.ResponseWriter, _ *http.Request) { w.Write(ar.Bytes()[:ar.Len()/2]) }, true},
		"a longer archive": {says(manifest("9.0.0", here, "9.0.0")), func(w http.ResponseWriter, _ *http.Request) { w.Write(append(bytes.Clone(ar.Bytes()), 1)) }, true},
		"another archive":  {says(manifest("9.0.0", here, "9.0.0")), func(w http.ResponseWriter, _ *http.Request) { w.Write(bytes.Repeat([]byte{7}, ar.Len())) }, true},
		"a size too large": {says(big), whole, true},
		"a slow archive":   {says(manifest("9.0.0", here, "9.0.0")), slow, true},
	} {
		t.Run(name, func(t *testing.T) {
			feed, archive = c.feed, c.archive
			dir := t.TempDir()
			target := filepath.Join(dir, "agentyard.app")
			os.MkdirAll(target, 0o755)
			os.WriteFile(filepath.Join(target, "x"), []byte("old"), 0o644)
			ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
			defer cancel()
			body, err := updatehttp.Get(ctx, url+"/")
			var up *Update
			if err == nil {
				body.Close()
				up, err = checkUpdate(ctx, testFeed(url), key, "1.0.0", false)
			}
			if (up != nil) != c.offered {
				t.Fatalf("offered %+v, %v", up, err)
			}
			if up != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
				defer cancel()
				if err := installUpdate(ctx, updatehttp.Get, up.manifest, key, "1.0.0", target, nil); err == nil {
					t.Error("installed")
				}
			}
			if b, _ := os.ReadFile(filepath.Join(target, "x")); string(b) != "old" {
				t.Errorf("the app is %q", b)
			}
			if es, _ := os.ReadDir(dir); len(es) != 1 {
				t.Errorf("left beside the app: %v", es)
			}
		})
	}
}

type testFeed string

func (f testFeed) Manifest(ctx context.Context, _ bool) (body io.ReadCloser, err error) {
	return updatehttp.Get(ctx, string(f)+"/")
}
func (f testFeed) Open(ctx context.Context, url string) (io.ReadCloser, error) {
	return updatehttp.Get(ctx, url)
}

// A version that breaks at its start is undone also when nothing can be
// written in the app's folder; what stands in the way of the mark isn't
// touched.
func TestRolledBackWithoutAFolder(t *testing.T) {
	defer func(f func() (string, error), g func(string) bool, h func() string) {
		rolledBackFile, startRestored, rolledBackBeside = f, g, h
	}(rolledBackFile, startRestored, rolledBackBeside)
	startRestored = func(string) bool { return true }
	dir := t.TempDir()
	block := filepath.Join(dir, "file")
	os.WriteFile(block, []byte("mine"), 0o600)
	for name, mark := range map[string]string{"a file for the folder": filepath.Join(block, "mygo-rolled-back"), "a folder for the file": dir} {
		rolledBackFile = func() (string, error) { return mark, nil }
		target := filepath.Join(t.TempDir(), "agentyard.app")
		prev := previousDir(target)
		rolledBackBeside = func() string { return prev + ".undone" }
		os.MkdirAll(filepath.Dir(prev), 0o755)
		// What each version is told by; a folder of files off macOS.
		put := func(at, text string) {
			os.MkdirAll(at, 0o755)
			os.WriteFile(filepath.Join(at, "version"), []byte(text), 0o644)
		}
		put(target, "new")
		old := prev
		if previousBeside(target) {
			old = filepath.Join(prev, filepath.Base(target))
		}
		put(old, "old")
		if err := writePreviousMark(prev, "2.0.0", "1.0.0", true); err != nil {
			t.Fatal(err)
		}
		if !checkUpdatedStart(target, "2.0.0") {
			t.Errorf("%s: not undone", name)
		}
		if b, _ := os.ReadFile(filepath.Join(target, "version")); string(b) != "old" {
			t.Errorf("%s: %q is there", name, b)
		}
		if !skipsUpdate("2.0.0") || skipsUpdate("2.0.1") {
			t.Errorf("%s: the version that was undone is offered again, or a newer one isn't", name)
		}
		if a, b := rolledBackOnce(), rolledBackOnce(); a != "2.0.0" || b != "" {
			t.Errorf("%s: told of %q, then %q", name, a, b)
		}
		// Nowhere to write at all: it's undone all the same.
		rolledBackBeside = func() string { return "" }
		rememberRolledBack("3.0.0")
		if skipsUpdate("3.0.0") {
			t.Errorf("%s: remembered", name)
		}
	}
	if b, _ := os.ReadFile(block); string(b) != "mine" {
		t.Errorf("the file has %q", b)
	}
}
