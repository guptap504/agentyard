package cli

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/versions"
)

// installDaemon installs what it's asked to, but for "bad".
type installDaemon struct {
	*lifeDaemon
	did *[]string
}

func (d installDaemon) InstallVersion(_ context.Context, p control.VersionsParams) error {
	*d.did = append(*d.did, "install "+p.Host+" "+p.Harness+" "+p.Version)
	if p.Harness == "bad" {
		return errors.New("no room")
	}
	return nil
}

func (d installDaemon) RemoveVersion(_ context.Context, p control.VersionsParams) error {
	*d.did = append(*d.did, "remove "+p.Host+" "+p.Harness)
	return nil
}

func (d installDaemon) Machine(_ context.Context, p control.MachineParams) (control.MachineInfo, error) {
	return control.MachineInfo{Available: []versions.Status{{Harness: "x", State: versions.Absent}}}, nil
}

// The app installs and removes through the daemon, and one that's older than
// it says so.
func TestInstallVersion(t *testing.T) {
	f := newFixture(t)
	dir := testkit.ShortDir(t)
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }
	b := newUIBackend(f.env)
	life := &lifeDaemon{fakeDaemon: fakeDaemon{}}
	var did []string
	for _, d := range []control.Daemon{installDaemon{life, &did}, life} {
		ln, err := net.Listen("unix", control.SocketPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		served := make(chan struct{})
		go func() { defer close(served); control.Serve(ctx, ln, d) }()
		in, bad, rm := b.InstallVersion(ctx, "", "x", "1.2.3"), b.InstallVersion(ctx, "devbox", "bad", ""), b.RemoveVersion(ctx, "devbox", "x")
		if d == control.Daemon(life) {
			for _, err := range []error{in, bad, rm} {
				if err == nil || !strings.Contains(err.Error(), "agentyard daemon restart") {
					t.Errorf("an older daemon: %v", err)
				}
			}
		} else {
			if in != nil || rm != nil || bad == nil || !strings.Contains(bad.Error(), "no room") {
				t.Errorf("%v, %v, %v", in, bad, rm)
			}
			for _, host := range []string{"", "devbox"} {
				if m, err := b.Machine(ctx, host); err != nil || len(m.Available) != 1 {
					t.Errorf("%q has %+v %v", host, m.Available, err)
				}
			}
		}
		stop()
		<-served
	}
	if want := []string{"install  x 1.2.3", "install devbox bad ", "remove devbox x"}; !slices.Equal(did, want) {
		t.Errorf("did %q", did)
	}
}
