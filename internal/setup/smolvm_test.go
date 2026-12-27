package setup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

func page(body string) func(context.Context, string) ([]byte, error) {
	return func(_ context.Context, url string) ([]byte, error) {
		if url != smolvmLatest {
			return nil, errors.New("asked for " + url)
		}
		return []byte(body), nil
	}
}

func TestNewestSmolvm(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	r, err := newestSmolvm(context.Background(), page(`{"tag_name":"v9.8.7","assets":[
		{"name":"checksums.sha256","digest":"sha256:`+b+`"},
		{"name":"smolvm-9.8.7-darwin-arm64.tar.gz","digest":"sha256:`+a+`"},
		{"name":"smolvm-9.8.7-linux-x86_64.tar.gz","digest":null},
		{"name":"smolvm-9.8.7-windows-x86_64.zip","digest":"sha256:`+b+`"}]}`))
	if err != nil || r.Version != "9.8.7" || len(r.Sums) != 2 || r.Sums["darwin/arm64"] != a || r.Sums["windows/amd64"] != b {
		t.Errorf("%+v %v", r, err)
	}
	for _, bad := range []string{
		`no json`, `{}`, `{"tag_name":"v1.2.3/../../x"}`, `{"tag_name":"v1.2.3-rc.1"}`,
		`{"tag_name":"v9.8.7","assets":[{"name":"smolvm-9.8.7-linux-arm64.tar.gz","digest":"sha256:../x"}]}`,
	} {
		if r, err := newestSmolvm(context.Background(), page(bad)); err == nil {
			t.Errorf("%s: %+v", bad, r)
		}
	}
}

// The built-in pins name the files the lookup knows.
func TestSmolvmURLs(t *testing.T) {
	for p, a := range smolvmAssets {
		if smolvmPlatforms[p] == "" || a.URL != smolvmURL(SmolvmVersion, p) || len(a.SHA) != 64 {
			t.Errorf("%s: %+v", p, a)
		}
	}
}

// aRelease serves smolvm 9.8.7 for a Windows PC: what's checked before it's
// used, but for the signature, is the same everywhere.
func aRelease(t *testing.T, says string) (*machine, harness.Release) {
	zip := zipOf(t, map[string]string{"smolvm-9.8.7-windows-x86_64/smolvm.exe": "MZ"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(zip) }))
	t.Cleanup(srv.Close)
	m := windowsMachine(t, true, true)
	pins := m.o.HTTP.Transport
	m.o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == smolvmURL("9.8.7", "windows/amd64") {
			r2, _ := http.NewRequestWithContext(r.Context(), r.Method, srv.URL, nil)
			return http.DefaultTransport.RoundTrip(r2)
		}
		return pins.RoundTrip(r)
	})}
	run := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.HasSuffix(name, filepath.Join("smolvm-9.8.7", "smolvm.exe")) {
			return fmt.Appendf(nil, "smolvm %s\n", says), nil
		}
		return run(ctx, name, args...)
	}
	r := harness.Release{Version: "9.8.7", Sums: map[string]string{"windows/amd64": shaOf(zip)}}
	harness.Know(Smolvm, r)
	t.Cleanup(func() { harness.Use(Smolvm, ""); harness.Know(Smolvm, harness.Release{Version: "9.8.7"}) })
	return m, r
}

// A new smolvm is installed beside the one in use, which stays the one in
// use until harness.Use; going back needs no download.
func TestSmolvmBesideTheOneInUse(t *testing.T) {
	m, r := aRelease(t, "9.8.7")
	ctx := context.Background()
	linked := func() string {
		b, _ := os.ReadFile(linkRecord(m.o.Home, "smolvm"))
		return strings.TrimSpace(string(b))
	}
	// As on a machine that was set up: with a manifest.
	if _, err := Ensure(ctx, m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureSmolvm(ctx, m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	was := linked()
	bin, err := InstallSmolvm(ctx, m.o, m.rep(), r.Version)
	if err != nil || linked() != was || SmolvmInUse() != SmolvmVersion {
		t.Fatalf("installed %q (%v): in use %q %s", bin, err, linked(), SmolvmInUse())
	}
	harness.Use(Smolvm, r.Version)
	m.events = nil
	if got, err := EnsureSmolvm(ctx, m.o, m.rep()); err != nil || linked() != bin || got.Version != r.Version {
		t.Fatalf("used: %v, in use %q", err, linked())
	}
	if man, ok := m.o.load(); !ok || man.Smolvm.Version != r.Version {
		t.Errorf("recorded: %v %+v", ok, man.Smolvm)
	}
	// One that can't be had: agents go on with the one that's there.
	harness.Use(Smolvm, "9.9.9")
	if got, err := EnsureSmolvm(ctx, m.o, m.rep()); err != nil || linked() != bin || got.Version != r.Version || !m.said(progress.Warn, StepSmolvm, "agents go on with "+r.Version) {
		t.Errorf("without the one in use: %+v %v", got, err)
	}
	harness.Use(Smolvm, "")
	if _, err := EnsureSmolvm(ctx, m.o, m.rep()); err != nil || linked() != was {
		t.Fatalf("back: %v, in use %q", err, linked())
	}
	if m.said(progress.Start, StepSmolvm, "downloading") {
		t.Error("one that's here was downloaded again")
	}
	// What's neither kept, nor linked, nor runs goes; the rest stays.
	RemoveSmolvm(ctx, m.o, []string{SmolvmVersion, r.Version})
	if _, err := os.Stat(bin); err != nil {
		t.Error("one that's kept was removed")
	}
	harness.Use(Smolvm, r.Version)
	if _, err := EnsureSmolvm(ctx, m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	RemoveSmolvm(ctx, m.o, nil)
	if _, err := os.Stat(bin); err != nil {
		t.Error("the one that's linked was removed")
	}
	if _, err := os.Stat(smolvmDir(m.o, SmolvmVersion)); err == nil {
		t.Error("one that nothing needs stayed")
	}
}

func TestInstallSmolvmRefuses(t *testing.T) {
	ctx := context.Background()
	m, r := aRelease(t, "9.8.6")
	if _, err := InstallSmolvm(ctx, m.o, m.rep(), r.Version); err == nil || !strings.Contains(err.Error(), `reports "9.8.6"`) {
		t.Errorf("one that says another version: %v", err)
	}
	m, r = aRelease(t, "9.8.7")
	r.Sums["windows/amd64"] = strings.Repeat("0", 64)
	harness.Know(Smolvm, r)
	if _, err := InstallSmolvm(ctx, m.o, m.rep(), r.Version); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("another file: %v", err)
	}
	if _, err := os.Stat(smolvmDir(m.o, "9.8.7")); err == nil {
		t.Error("another file was unpacked")
	}
	r.Sums = nil
	harness.Know(Smolvm, r)
	if _, err := InstallSmolvm(ctx, m.o, m.rep(), r.Version); err == nil || !strings.Contains(err.Error(), "no build for windows/amd64") {
		t.Errorf("no build: %v", err)
	}
	if _, err := InstallSmolvm(ctx, m.o, m.rep(), "../x"); err == nil {
		t.Error("a version that's a path")
	}
}
