package setup

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

func TestNewestRex(t *testing.T) {
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 40)
	newest := func(body string) (harness.Release, error) {
		return newestRex(context.Background(), func(_ context.Context, url string) ([]byte, error) {
			if url != rexLatest {
				return nil, errors.New("asked for " + url)
			}
			return []byte(body), nil
		})
	}
	r, err := newest(`{"version":"9.8.7","commit":"` + c + `","artifacts":[
		{"os":"darwin","arch":"arm64","filename":"rex-darwin-arm64.zip","sha256":"` + a + `"},
		{"os":"linux","arch":"amd64","filename":"rex-linux-amd64.tar.gz","sha256":"` + b + `"},
		{"os":"linux","arch":"amd64","filename":"rex-linux-amd64.zip","sha256":"` + a + `"},
		{"os":"linux","arch":"amd64","libc":"musl","filename":"rex-linux-amd64-musl.zip","sha256":"` + b + `"},
		{"os":"freebsd","arch":"amd64","filename":"rex-freebsd-amd64.zip","sha256":"` + b + `"}]}`)
	if err != nil || r.Version != "9.8.7" || r.Commit != c || len(r.Sums) != 2 || r.Sums["darwin/arm64"] != a || r.Sums["linux/amd64"] != a {
		t.Errorf("%+v %v", r, err)
	}
	art := `,"artifacts":[{"os":"darwin","arch":"arm64","filename":"rex-darwin-arm64.zip","sha256":"` + a + `"}]}`
	for _, bad := range []string{
		`no json`, `{}`, `{"version":"9.8.7","commit":"` + c + `"}`,
		`{"version":"9.8.7"` + art, `{"version":"9.8.7","commit":"../../x"` + art,
		`{"version":"1.2.3/../x","commit":"` + c + `"` + art, `{"version":"1.1.0-preview.4","commit":"` + c + `"` + art,
		`{"version":"9.8.7","commit":"` + c + `","artifacts":[{"os":"darwin","arch":"arm64","filename":"rex-darwin-arm64.zip","sha256":"../x"}]}`,
	} {
		if r, err := newest(bad); err == nil {
			t.Errorf("%s: %+v", bad, r)
		}
	}
}

// aRex serves Rex 9.8.7, which says it's version says, for a Windows PC.
func aRex(t *testing.T, says string) (*machine, harness.Release) {
	zip := zipOf(t, map[string]string{"rex.exe": "MZ", "OpenConsole.exe": "MZ", "rex-net-pair.exe": "MZ"})
	srv := serve(t, map[string][]byte{"/new.zip": zip})
	commit := strings.Repeat("d", 40)
	m := windowsMachine(t, false, true)
	pins := m.o.HTTP.Transport
	m.o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == rexZipURL(commit, "windows/amd64") {
			r2, _ := http.NewRequestWithContext(r.Context(), r.Method, srv.URL+"/new.zip", nil)
			return http.DefaultTransport.RoundTrip(r2)
		}
		return pins.RoundTrip(r)
	})}
	run := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if b, err := os.ReadFile(name); err == nil && string(b) == "damaged" {
			return nil, errors.New("exit status 126")
		}
		if strings.HasSuffix(name, filepath.Join("rex-9.8.7", "rex.exe")) {
			return []byte("rex " + says + "\ncommit: " + commit + "\n"), nil
		}
		return run(ctx, name, args...)
	}
	r := harness.Release{Version: "9.8.7", Commit: commit, Sums: map[string]string{"windows/amd64": shaOf(zip)}}
	harness.Know(Rex, r)
	t.Cleanup(func() {
		harness.Use(Rex, "")
		harness.Keep(Rex, false)
		harness.Know(Rex, harness.Release{Version: "9.8.7"})
	})
	return m, r
}

// A new Rex is installed beside the one in use, and is what runs once it's
// the one in use, on a machine that was set up; going back downloads nothing,
// and a damaged copy is replaced.
func TestRexBesideTheOneInUse(t *testing.T) {
	m, r := aRex(t, "9.8.7")
	ctx := context.Background()
	linked := func() string {
		b, _ := os.ReadFile(linkRecord(m.o.Home, "rex"))
		return strings.TrimSpace(string(b))
	}
	if _, err := Ensure(ctx, m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	was := linked()
	bin, err := InstallRex(ctx, m.o, m.rep(), r.Version)
	if err != nil || linked() != was || LinkedRex(ctx, m.o) != RexVersion {
		t.Fatalf("installed %q (%v): in use %q", bin, err, linked())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(bin), "rex-net-pair.exe")); err != nil {
		t.Error("what comes with it:", err)
	}
	harness.Use(Rex, r.Version)
	m.events = nil
	got, err := EnsureRex(ctx, m.o, m.rep(), RexInUse())
	if err != nil || linked() != bin || got.Version != r.Version || LinkedRex(ctx, m.o) != r.Version {
		t.Fatalf("used: %+v %v, in use %q", got, err, linked())
	}
	if man, ok := m.o.load(); !ok || man.Rex.Version != r.Version {
		t.Errorf("recorded: %v %+v", ok, man.Rex)
	}
	// The server's version stays, though neither linked nor in use.
	RemoveRex(ctx, m.o, []string{r.Version, RexVersion})
	if _, err := os.Stat(was); err != nil {
		t.Error("the server's version was removed")
	}
	if got, err := EnsureRex(ctx, m.o, m.rep(), RexVersion); err != nil || linked() != was || got.Version != RexVersion {
		t.Fatalf("back: %+v %v, in use %q", got, err, linked())
	}
	if m.said(progress.Start, StepRex, "downloading") {
		t.Error("one that's here was downloaded again")
	}
	// Damaged: replaced. Without the network, another that's here goes on.
	os.WriteFile(bin, []byte("damaged"), 0o755)
	if got, err := EnsureRex(ctx, m.o, m.rep(), r.Version); err != nil || got.Version != r.Version || !m.said(progress.Start, StepRex, "downloading Rex 9.8.7") {
		t.Errorf("damaged: %+v %v", got, err)
	}
	os.WriteFile(bin, []byte("damaged"), 0o755)
	online := m.o.HTTP
	m.o.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	if got, err := EnsureRex(ctx, m.o, m.rep(), r.Version); err == nil {
		t.Errorf("damaged, offline: %+v", got)
	}
	if got, err := EnsureRex(ctx, m.o, m.rep(), RexVersion); err != nil || linked() != was {
		t.Errorf("the one before it, offline: %+v %v", got, err)
	}
	if got, err := EnsureRex(ctx, m.o, m.rep(), r.Version); err != nil || got.Version != RexVersion || linked() != was || !m.said(progress.Warn, StepRex, "agentyard goes on with "+RexVersion) {
		t.Errorf("one that can't be had: %+v %v, in use %q", got, err, linked())
	}
	m.o.HTTP = online
	RemoveRex(ctx, m.o, nil)
	if _, err := os.Stat(was); err != nil {
		t.Error("the one that's linked was removed")
	}
	if _, err := os.Stat(rexDir(m.o, r.Version)); err == nil {
		t.Error("one that nothing needs stayed")
	}
}

// agentyard's own copy is used though the user's is the same version, or a
// newer one; theirs is used while there's nothing else.
func TestRexIsAgentyardsOwn(t *testing.T) {
	ctx := context.Background()
	m, _ := aRex(t, "9.8.7")
	own := filepath.Join(t.TempDir(), "rex.exe")
	os.WriteFile(own, nil, 0o755)
	own, _ = filepath.EvalSymlinks(own)
	m.onPath["rex"] = own
	m.version[own] = "rex " + RexVersion + "\ncommit: x\n"
	// A home that was set up with theirs.
	if err := link("windows", m.o.Home, "rex", own); err != nil {
		t.Fatal(err)
	}
	if got, err := EnsureRex(ctx, m.o, m.rep(), RexInUse()); err != nil || got.Source != installedByAgentyard || !m.o.inHome(linkedTarget("windows", m.o.Home, "rex")) {
		t.Fatalf("theirs is the same version: %+v %v", got, err)
	}
	m.version[own] = "rex 9.9.9\ncommit: x\n" // it updated itself
	for _, kept := range []bool{false, true} {
		harness.Keep(Rex, kept)
		if got, err := EnsureRex(ctx, m.o, m.rep(), RexInUse()); err != nil || got.Version != RexVersion || got.Source != installedByAgentyard {
			t.Errorf("kept %v, theirs is newer: %+v %v", kept, got, err)
		}
	}
	m2, _ := aRex(t, "9.8.7")
	m2.onPath["rex"], m2.version[own] = own, "rex 9.9.9\ncommit: x\n"
	m2.o.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	if got, err := EnsureRex(ctx, m2.o, m2.rep(), RexInUse()); err != nil || got.Version != "9.9.9" {
		t.Errorf("offline, theirs is all there is: %+v %v", got, err)
	}
	m2.o.HTTP = m.o.HTTP
	if got, err := EnsureRex(ctx, m2.o, m2.rep(), RexInUse()); err != nil || got.Source != installedByAgentyard {
		t.Errorf("online again: %+v %v", got, err)
	}
	link("windows", m2.o.Home, "rex", own)
	m2.o.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	os.RemoveAll(rexDir(m2.o, RexVersion))
	harness.Avoid(Rex, "9.9.9")
	defer harness.Avoid(Rex, "")
	os.Remove(linkRecord(m2.o.Home, "rex"))
	if got, err := EnsureRex(ctx, m2.o, m2.rep(), RexInUse()); err == nil {
		t.Errorf("one that failed here: %+v", got)
	}
}

func TestInstallRexRefuses(t *testing.T) {
	ctx := context.Background()
	m, r := aRex(t, "9.8.6")
	if _, err := InstallRex(ctx, m.o, m.rep(), r.Version); err == nil || !strings.Contains(err.Error(), `reports "9.8.6"`) {
		t.Errorf("one that says another version: %v", err)
	}
	m, r = aRex(t, "9.8.7")
	r.Sums["windows/amd64"] = strings.Repeat("0", 64)
	harness.Know(Rex, r)
	if _, err := InstallRex(ctx, m.o, m.rep(), r.Version); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("another file: %v", err)
	}
	if _, err := os.Stat(rexDir(m.o, "9.8.7")); err == nil {
		t.Error("another file was unpacked")
	}
	r.Sums = nil
	harness.Know(Rex, r)
	for _, v := range []string{r.Version, "../x"} {
		if _, err := InstallRex(ctx, m.o, m.rep(), v); err == nil || !strings.Contains(err.Error(), "no Rex "+v) {
			t.Errorf("%s: %v", v, err)
		}
	}
}
