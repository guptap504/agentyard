package gvisor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/guptap504/agentyard/internal/progress"
)

// A pull counts its layers' bytes, from 0 to their size in the manifest.
func TestPullCountsBytes(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	img, err := random.Image(200_000, 2)
	if err != nil {
		t.Fatal(err)
	}
	img, err = mutate.ConfigFile(img, &v1.ConfigFile{OS: "linux", Architecture: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := name.ParseReference(strings.TrimPrefix(srv.URL, "http://") + "/test/img:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, img); err != nil {
		t.Fatal(err)
	}
	var size int64
	ls, _ := img.Layers()
	for _, l := range ls {
		n, _ := l.Size()
		size += n
	}
	var mu sync.Mutex
	var got []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { mu.Lock(); got = append(got, e); mu.Unlock() }), "a", progress.OpUp, nil)
	if err := Pull(progress.With(context.Background(), rep), ref.String(), "arm64", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) < 2 {
		t.Fatalf("%d events", len(got))
	}
	if b := got[0].Bytes; b == nil || b.Done != 0 || b.Total != size {
		t.Errorf("first: %+v, want 0 of %d", b, size)
	}
	if b := got[len(got)-1].Bytes; b == nil || b.Done < size || got[len(got)-1].Step != progress.StepTemplateStep {
		t.Errorf("last: %+v, want all of %d", b, size)
	}
}

// A layer that can't be had (a refused host, a dropped connection) fails the
// pull: a system without it must not become a template.
func TestPullFailsWithoutALayer(t *testing.T) {
	img, err := random.Image(10_000, 2)
	if err != nil {
		t.Fatal(err)
	}
	ls, _ := img.Layers()
	for i, l := range ls {
		dg, _ := l.Digest()
		reg := registry.New()
		refuse := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if refuse && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/blobs/"+dg.String()) {
				http.Error(w, "refused", http.StatusForbidden)
				return
			}
			reg.ServeHTTP(w, r)
		}))
		defer srv.Close()
		image := strings.TrimPrefix(srv.URL, "http://") + "/a/b:latest"
		ref, err := name.ParseReference(image)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.Write(ref, img); err != nil {
			t.Fatal(err)
		}
		refuse = true
		if err := Pull(context.Background(), image, "amd64", filepath.Join(t.TempDir(), "rootfs"), nil); err == nil || !strings.Contains(err.Error(), "unpacking") {
			t.Errorf("a pull without layer %d of %d: %v", i+1, len(ls), err)
		}
	}
}
