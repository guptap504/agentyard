package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/versions"
)

// status says which version each coding agent here is, and why it isn't the
// newest, with no daemon too.
func TestStatusVersions(t *testing.T) {
	var out bytes.Buffer
	writeVersions(&out, []versions.Status{
		{Label: "One", Version: "1.2.3-456", State: versions.Checking, Newest: "1.3.0"},
		{Label: "Two", Version: "2.0.0", State: versions.Refused, Failed: &versions.Failed{Version: "2.1.0", Check: "it starts", Why: "exit 1\n\x1b[31mboom"}},
		{Label: "Three", Version: "3.0.0", State: versions.Waiting, Note: "3.1.0 waits: this computer's battery is low"},
	})
	want := `versions: One 1.2.3 (checking 1.3.0)
          Two 2.0.0 (2.1.0 didn't pass: it starts; 2.0.0 stays in use)
            exit 1 [31mboom
          Three 3.0.0 (3.1.0 waits: this computer's battery is low)
`
	if out.String() != want {
		t.Errorf("%s\nwant\n%s", out.String(), want)
	}

	f := newFixture(t)
	name := harness.DefaultName()
	t.Cleanup(func() { harness.Use(name, ""); harness.Avoid(name, "") })
	rec := map[string]any{name: map[string]any{
		"in_use": map[string]any{"version": "99.0.1", "sums": map[string]string{"linux/amd64": strings.Repeat("a", 64)}},
		"failed": map[string]any{"version": "99.0.2", "check": "it starts", "why": "x"},
	}}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(f.env.dir(), versions.File), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := f.run("status"); code != 0 || !strings.Contains(f.out.String(), "99.0.1 (99.0.2 didn't pass: it starts; 99.0.1 stays in use)") {
		t.Errorf("status: %d\n%s%s", code, f.out, f.err)
	}
	if code := f.run("status", "--json"); code != 0 {
		t.Fatal(f.err)
	}
	var st struct{ Versions []versions.Status }
	if err := json.Unmarshal(f.out.Bytes(), &st); err != nil || len(st.Versions) == 0 || st.Versions[0].Version != "99.0.1" || st.Versions[0].State != "failed" {
		t.Errorf("status --json: %+v %v", st.Versions, err)
	}
	// What agents are planned with is that version too.
	if code := f.run("spec", "backend"); code != 0 || !strings.Contains(f.out.String(), "harness_version    99.0.1") {
		t.Errorf("spec: %d\n%s", code, f.err)
	}
}

// browserDaemon installs the browser as why says.
type browserDaemon struct {
	*lifeDaemon
	why error
}

func (d browserDaemon) InstallBrowser(_ context.Context, sink progress.Sink) error {
	sink.Emit(progress.Event{Step: "browser", Status: progress.Start, Msg: "downloading the browser"})
	sink.Emit(progress.Event{Step: "browser", Status: progress.Info, Msg: "downloading the browser", Bytes: &progress.Bytes{Done: 1_000_000, Total: 2_000_000}})
	return d.why
}

func TestInstallBrowser(t *testing.T) {
	f := newFixture(t)
	dir := testkit.ShortDir(t)
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }
	b := newUIBackend(f.env)
	life := &lifeDaemon{fakeDaemon: fakeDaemon{}}
	for want, d := range map[string]control.Daemon{"": browserDaemon{lifeDaemon: life}, "no room": browserDaemon{life, errors.New("no room")}, "agentyard daemon restart": life} {
		ln, err := net.Listen("unix", control.SocketPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		served := make(chan struct{})
		go func() { defer close(served); control.Serve(ctx, ln, d) }()
		var said []string
		err = b.InstallBrowser(ctx, func(s string) { said = append(said, s) })
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
		if d != control.Daemon(life) && !slices.Equal(said, []string{"downloading the browser", "downloading the browser: 1.0 MB of 2.0 MB"}) {
			t.Errorf("said %q", said)
		}
		stop()
		<-served
	}
	if _, _, ok := b.BrowserInstalled(); ok {
		t.Error("it's in a home without it")
	}
}
