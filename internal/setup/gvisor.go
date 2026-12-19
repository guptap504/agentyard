package setup

import (
	"archive/tar"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/guptap504/agentyard/internal/progress"
)

// GVisorVersion is the gVisor release setup installs (P16 tested it).
const GVisorVersion = "20261214"

// StepGVisor is setup's gVisor step.
const StepGVisor = "gvisor"

var gvisorAssets = map[string]asset{
	"linux/amd64": {gvisorURL("x86_64"), "4d4a82bee49a3ace8e6828f33a91e5415eeac0e46f43ad1cece21d86fc49f997", 65759482},
	"linux/arm64": {gvisorURL("aarch64"), "ace8e6ff46818ad6fc37c6654e3df425a112aa52676b4870f1804bf869d329ea", 61123992},
}

func gvisorURL(arch string) string {
	return "https://storage.googleapis.com/gvisor/releases/release/" + GVisorVersion + "/" + arch + "/gvisor.tar.zstd"
}

// gvisorFiles are what agentyard keeps of the release: runsc, and the
// sentry and sidecars it looks for in gvisor-bin/ beside itself.
var gvisorFiles = []string{"runsc", "gvisor-bin/gvisor_sentry", "gvisor-bin/gvisor-sentry-prewarmer", "gvisor-bin/gvisor-proc-umounter", "gvisor-bin/runsc-fd-parking"}

// GVisor is gVisor on this machine (isolation: gvisor), and why it can't
// run here when it can't.
type GVisor struct {
	Runsc   string `json:"runsc,omitempty"`
	Root    string `json:"root,omitempty"` // runsc --root
	Version string `json:"version,omitempty"`
	Why     string `json:"why,omitempty"`
	// Upgrade is the admin step that would let it run (Ubuntu's
	// AppArmor userns restriction).
	Upgrade *Upgrade `json:"upgrade,omitempty"`
}

// Ready reports whether gVisor sandboxes can run here.
func (g *GVisor) Ready() bool { return g != nil && g.Runsc != "" && g.Why == "" }

func gvisorDir(home string) string { return filepath.Join(Dir(home), "gvisor", GVisorVersion) }

// AppArmorProfile is the profile that lets agentyard's runsc, and only
// it, make user namespaces on a host that restricts them (stock Ubuntu
// 24.04 and later). Installing it is an admin's step.
const AppArmorProfile = `abi <abi/4.0>,
include <tunables/global>

profile agentyard-runsc @{HOME}/**/runtime/gvisor/*/runsc flags=(unconfined) {
  userns,
  include if exists <local/agentyard-runsc>
}
`

// AppArmorProfilePath is where the admin step puts it.
const AppArmorProfilePath = "/etc/apparmor.d/agentyard-runsc"

// usernsRestricted reports Ubuntu's AppArmor restriction on
// unprivileged user namespaces, which blocks rootless runsc without a
// profile.
func (o Options) usernsRestricted() bool {
	if o.Userns != nil {
		return o.Userns()
	}
	b, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

func appArmorUpgrade(home string) *Upgrade {
	file := filepath.Join(Dir(home), "gvisor", "agentyard-runsc.apparmor")
	return &Upgrade{
		Command: "sudo install -m 644 " + file + " " + AppArmorProfilePath + " && sudo apparmor_parser -r " + AppArmorProfilePath,
		Then:    "run agentyard daemon restart",
		Gives:   "isolation in gVisor sandboxes (this lets only agentyard's runsc make user namespaces; AppArmor stays on for everything else)",
	}
}

// ensureGVisor installs the pinned gVisor (Linux only) and checks that a
// rootless sandbox runs. Where Ubuntu's AppArmor restriction blocks it
// and no profile lets runsc through, it says the admin step instead of
// downloading.
func ensureGVisor(ctx context.Context, o Options, rep *progress.Reporter, install bool) *GVisor {
	rep.Begin(StepGVisor)
	g := &GVisor{Version: GVisorVersion, Root: filepath.Join(Dir(o.Home), "gvisor", "state")}
	if o.GOOS != "linux" {
		g.Why = "gVisor runs only on Linux"
		rep.Skip(StepGVisor, "gVisor sandboxes: Linux only", nil)
		return g
	}
	assets := gvisorAssets
	if o.GVisorAssets != nil {
		assets = o.GVisorAssets
	}
	a, ok := assets[o.platform()]
	if !ok {
		g.Why = "no gVisor build for " + o.platform()
		rep.Skip(StepGVisor, "gVisor sandboxes: "+g.Why, nil)
		return g
	}
	if o.usernsRestricted() && !fileExists(AppArmorProfilePath) {
		u := appArmorUpgrade(o.Home)
		_ = writeFile(filepath.Join(Dir(o.Home), "gvisor", "agentyard-runsc.apparmor"), []byte(AppArmorProfile), 0o644)
		g.Why, g.Upgrade = "this machine's AppArmor doesn't let unprivileged programs make user namespaces, which rootless gVisor needs", u
		rep.Skip(StepGVisor, "gVisor sandboxes: "+g.Why+"; an admin can allow it for agentyard's runsc only: "+u.Command, map[string]any{"upgrade": u.Command})
		return g
	}
	runsc := filepath.Join(gvisorDir(o.Home), "runsc")
	if !fileExists(runsc) {
		if !install {
			rep.Info(StepGVisor, "gVisor "+GVisorVersion+" will be installed into "+gvisorDir(o.Home), nil)
			return g
		}
		rep.Start(StepGVisor, "installing gVisor "+GVisorVersion+" (pinned, "+mb(a.Size)+" download, about 77 MB kept), as you, into "+gvisorDir(o.Home), nil)
		if err := installGVisor(ctx, o, a); err != nil {
			g.Why = "gVisor couldn't be installed: " + err.Error()
			rep.Warn(StepGVisor, "gVisor sandboxes: "+g.Why, nil)
			return g
		}
	}
	g.Runsc = runsc
	if err := probeGVisor(ctx, o, g); err != nil {
		g.Why = "a rootless gVisor sandbox didn't start here: " + err.Error()
		if o.usernsRestricted() {
			g.Upgrade = appArmorUpgrade(o.Home)
		}
		rep.Warn(StepGVisor, "gVisor sandboxes: "+g.Why, nil)
		return g
	}
	rep.OK(StepGVisor, "gVisor "+GVisorVersion+": rootless sandboxes run here (systrap)", map[string]any{"runsc": runsc})
	return g
}

// probeGVisor runs `true` in a throwaway rootless sandbox.
func probeGVisor(ctx context.Context, o Options, g *GVisor) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	root := filepath.Join(Dir(o.Home), "gvisor", "probe")
	defer os.RemoveAll(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	out, err := o.Run(ctx, g.Runsc, "--root", root, "--rootless", "--network=none", "do", "true")
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		return errors.New(msg)
	}
	return nil
}

// installGVisor fetches the pinned release and unpacks the files
// agentyard uses (the tarball is zstd; no host tool is needed).
func installGVisor(ctx context.Context, o Options, a asset) error {
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home))
	if err != nil {
		return err
	}
	defer os.Remove(file)
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := zstd.NewReader(bufio.NewReader(f))
	if err != nil {
		return err
	}
	defer zr.Close()
	dst := gvisorDir(o.Home)
	tmp := dst + ".new"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	want := map[string]bool{}
	for _, n := range gvisorFiles {
		want[n] = true
	}
	tr := tar.NewReader(zr)
	got := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if !want[name] || h.Typeflag != tar.TypeReg {
			continue
		}
		p := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, tr)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		got++
	}
	if got != len(gvisorFiles) {
		os.RemoveAll(tmp)
		return fmt.Errorf("the release has %d of the %d files agentyard uses", got, len(gvisorFiles))
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
