package setup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/guptap504/agentyard/internal/progress"
)

func gvisorRelease(t *testing.T) []byte {
	t.Helper()
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	for _, n := range append(gvisorFiles, "containerd-shim-runsc-v1", "gvisor-bin/checkpointgofer") {
		body := "#!/bin/sh\n# " + n + "\n"
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	var zb bytes.Buffer
	zw, _ := zstd.NewWriter(&zb)
	zw.Write(tb.Bytes())
	zw.Close()
	return zb.Bytes()
}

func gvisorOptions(t *testing.T, release []byte, restricted bool, probe error) (Options, *[]string) {
	srv := serve(t, map[string][]byte{"/gvisor.tar.zstd": release})
	sum := sha256.Sum256(release)
	var ran []string
	return Options{
		Home: t.TempDir(), GOOS: "linux", GOARCH: "amd64", HTTP: srv.Client(),
		GVisorAssets: map[string]asset{"linux/amd64": {srv.URL + "/gvisor.tar.zstd", hex.EncodeToString(sum[:]), int64(len(release))}},
		Userns:       func() bool { return restricted },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			return []byte("Error: re-executing self: permission denied\n"), probe
		},
	}, &ran
}

// Setup unpacks only what agentyard uses of the pinned release, and checks
// that a rootless sandbox runs.
func TestEnsureGVisorInstallsAndProbes(t *testing.T) {
	o, ran := gvisorOptions(t, gvisorRelease(t), false, nil)
	g := ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
	if !g.Ready() {
		t.Fatalf("not ready: %+v", g)
	}
	for _, f := range gvisorFiles {
		if _, err := os.Stat(filepath.Join(gvisorDir(o.Home), f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(gvisorDir(o.Home), "containerd-shim-runsc-v1")); err == nil {
		t.Error("unpacked a file agentyard doesn't use")
	}
	if len(*ran) != 1 || !strings.Contains((*ran)[0], "--rootless --network=none do true") {
		t.Errorf("probe: %v", *ran)
	}
}

// Under Ubuntu's AppArmor restriction with no profile for runsc, setup
// downloads nothing and shows the admin step; a probe that fails says why.
func TestEnsureGVisorShowsTheAppArmorStep(t *testing.T) {
	if fileExists(AppArmorProfilePath) {
		t.Skip("this machine has the profile")
	}
	o, ran := gvisorOptions(t, gvisorRelease(t), true, nil)
	g := ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
	if g.Ready() || g.Upgrade == nil || !strings.Contains(g.Upgrade.Command, "apparmor_parser -r "+AppArmorProfilePath) {
		t.Fatalf("%+v", g)
	}
	if b, err := os.ReadFile(filepath.Join(Dir(o.Home), "gvisor", "agentyard-runsc.apparmor")); err != nil || !strings.Contains(string(b), "userns,") {
		t.Errorf("profile file: %v", err)
	}
	if _, err := os.Stat(gvisorDir(o.Home)); err == nil || len(*ran) != 0 {
		t.Error("downloaded or ran runsc anyway")
	}

	o, _ = gvisorOptions(t, gvisorRelease(t), false, errors.New("exit status 128"))
	g = ensureGVisor(context.Background(), o, progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil), true)
	if g.Ready() || !strings.Contains(g.Why, "permission denied") {
		t.Errorf("failed probe: %+v", g)
	}
}

// gvisorAssetsFor serves a fake gVisor release for a fake machine (arm64),
// whose probe succeeds.
func gvisorAssetsFor(t *testing.T, run func(context.Context, string, ...string) ([]byte, error)) (map[string]asset, func(context.Context, string, ...string) ([]byte, error)) {
	release := gvisorRelease(t)
	srv := serve(t, map[string][]byte{"/gvisor.tar.zstd": release})
	sum := sha256.Sum256(release)
	return map[string]asset{"linux/arm64": {srv.URL + "/gvisor.tar.zstd", hex.EncodeToString(sum[:]), int64(len(release))}},
		func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if strings.HasSuffix(name, "runsc") {
				return nil, nil
			}
			return run(ctx, name, args...)
		}
}
