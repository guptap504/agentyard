package setup

import (
	"archive/tar"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// GVisorVersion is the gVisor release a machine starts with: which one its
// agents use is GVisorInUse.
const GVisorVersion = "20261229.0"

// StepGVisor is setup's gVisor step.
const StepGVisor = "gvisor"

var gvisorAssets = map[string]asset{
	"linux/amd64": {gvisorURL(GVisorVersion, "linux/amd64"), "c19e6bb8ea8620e19247f09d3132063739a71b20116aa942b401eb5b8a534c29dadb71b0218b6e0df3235a3b92e6e0486978a411404ecf0f24e16d8c8b5c9c9d", 65941532},
	"linux/arm64": {gvisorURL(GVisorVersion, "linux/arm64"), "2185e086a6b6476d9aee09d43ba923436556d672069fef221a2e93accc0ea72d83652bb86d2a0bb7448d34743405e9681429481c08e7748408c2389cf8d38127", 61303247},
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

// Env is the gVisor setup installed, as plans see it; nil for none.
func (g *GVisor) Env() *spec.GVisorEnv {
	if g == nil || g.Runsc == "" {
		return nil
	}
	return &spec.GVisorEnv{Runsc: g.Runsc, Root: g.Root, Arch: runtime.GOARCH, Why: g.Why}
}

func gvisorDir(home, version string) string { return filepath.Join(Dir(home), "gvisor", version) }

// AppArmorProfile is the profile that lets agentyard's runsc, and only
// it, make user namespaces on a host that restricts them (stock Ubuntu
// 24.04 and later). Installing it is an admin's step.
const AppArmorProfile = `abi <abi/4.0>,
include <tunables/global>

profile agentyard-runsc ` + profileAttach + ` flags=(unconfined) {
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

// appArmorUpgrade is the admin step that lets runsc through: install
// agentyard's profile into dir, after removing the profiles in others,
// which attach to the same runsc (AppArmor would apply neither).
func appArmorUpgrade(home, dir string, others []string) *Upgrade {
	file := filepath.Join(Dir(home), "gvisor", "agentyard-runsc.apparmor")
	ours := ourProfile(dir)
	var cmd []string
	for _, o := range others {
		cmd = append(cmd, "sudo apparmor_parser -R "+o+" && sudo rm "+o)
	}
	cmd = append(cmd, "sudo install -m 644 "+file+" "+ours+" && sudo apparmor_parser -r "+ours)
	return &Upgrade{
		Command: strings.Join(cmd, " && "),
		Then:    "run agentyard daemon restart",
		Gives:   "isolation in gVisor sandboxes (this lets only agentyard's runsc make user namespaces; AppArmor stays on for everything else)",
	}
}

// otherProfilesWhy says why others keep runsc restricted ("": none).
func otherProfilesWhy(others []string) string {
	switch len(others) {
	case 0:
		return ""
	case 1:
		return "; " + others[0] + " is another AppArmor profile for the same runsc, and AppArmor applies neither of two profiles for one program"
	}
	return "; " + strings.Join(others, " and ") + " are other AppArmor profiles for the same runsc, and AppArmor applies none of several profiles for one program"
}

// ensureGVisor installs the gVisor in use (Linux only) and checks that a
// rootless sandbox runs. Where Ubuntu's AppArmor restriction blocks it
// and no profile lets runsc through, it says the admin step instead of
// downloading.
func ensureGVisor(ctx context.Context, o Options, rep *progress.Reporter, install bool) *GVisor {
	rep.Begin(StepGVisor)
	version := GVisorInUse()
	g := &GVisor{Version: version, Root: filepath.Join(Dir(o.Home), "gvisor", "state")}
	if o.GOOS != "linux" {
		g.Why = "gVisor runs only on Linux"
		rep.Skip(StepGVisor, "gVisor sandboxes: Linux only", nil)
		return g
	}
	a, ok := o.gvisorAsset(version)
	if !ok {
		g.Why = "no gVisor build for " + o.platform()
		rep.Skip(StepGVisor, "gVisor sandboxes: "+g.Why, nil)
		return g
	}
	runsc := filepath.Join(gvisorDir(o.Home, version), "runsc")
	restricted := o.usernsRestricted()
	var others []string
	if restricted {
		others = otherRunscProfiles(o.appArmorDir(), runsc)
	}
	if restricted && !profileCovers(o.appArmorDir(), runsc) {
		// Installing the profile wouldn't change a thing for this home.
		g.Why = "this machine's AppArmor doesn't let unprivileged programs make user namespaces, which rootless gVisor needs, and agentyard's AppArmor profile, which allows them for its runsc, covers only a runsc under your home folder (" + profileAttach + "); this agentyard home's, " + runsc + ", is outside it: use an AGENTYARD_HOME under your home folder"
		rep.Skip(StepGVisor, "gVisor sandboxes: "+g.Why, nil)
		return g
	}
	if restricted && !fileExists(ourProfile(o.appArmorDir())) {
		u := appArmorUpgrade(o.Home, o.appArmorDir(), others)
		_ = writeFile(filepath.Join(Dir(o.Home), "gvisor", "agentyard-runsc.apparmor"), []byte(AppArmorProfile), 0o644)
		g.Why, g.Upgrade = "this machine's AppArmor doesn't let unprivileged programs make user namespaces, which rootless gVisor needs", u
		rep.Skip(StepGVisor, "gVisor sandboxes: "+g.Why+"; an admin can allow it for agentyard's runsc only: "+u.Command, map[string]any{"upgrade": u.Command})
		return g
	}
	if !fileExists(runsc) {
		if !install {
			rep.Info(StepGVisor, "gVisor "+version+" will be installed into "+gvisorDir(o.Home, version), nil)
			return g
		}
		rep.Start(StepGVisor, "installing gVisor "+version+" ("+mb(a.Size)+" download, about 77 MB kept), as you, into "+gvisorDir(o.Home, version), nil)
		if err := installGVisor(ctx, o, version, a, rep); err != nil {
			g.Why = "gVisor couldn't be installed: " + err.Error()
			rep.Warn(StepGVisor, "gVisor sandboxes: "+g.Why, nil)
			return g
		}
	}
	g.Runsc = runsc
	if err := probeGVisor(ctx, o, g); err != nil {
		g.Why = "a rootless gVisor sandbox didn't start here: " + err.Error()
		if !restricted {
			rep.Warn(StepGVisor, "gVisor sandboxes: "+g.Why, nil)
			return g
		}
		g.Why += otherProfilesWhy(others)
		u := appArmorUpgrade(o.Home, o.appArmorDir(), others)
		_ = writeFile(filepath.Join(Dir(o.Home), "gvisor", "agentyard-runsc.apparmor"), []byte(AppArmorProfile), 0o644)
		g.Upgrade = u
		rep.Warn(StepGVisor, "gVisor sandboxes: "+g.Why+"; an admin can fix it: "+u.Command, map[string]any{"upgrade": u.Command})
		return g
	}
	rep.OK(StepGVisor, "gVisor "+version+": rootless sandboxes run here (systrap)", map[string]any{"runsc": runsc})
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
	out, err := o.Run(ctx, g.Runsc, "--root", root, "--rootless", "--ignore-cgroups", "--network=none", "do", "true")
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			out = append(append(out, '\n'), ee.Stderr...) // runsc says why on stderr
		}
		if msg := runscError(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

// glogPrefix starts a runsc log line: "W1221 15:04:05.000000  1234 file.go:12] ".
var glogPrefix = regexp.MustCompile(`^[IWEF]\d{4} [\d:.]+\s+\d+ \S+:\d+\] `)

// runscError is the line of runsc's output that says what went wrong:
// the last that says anything, without its log prefix, kept short.
func runscError(out string) string {
	lines := strings.Split(out, "\n")
	for _, line := range slices.Backward(lines) {
		l := strings.TrimSpace(glogPrefix.ReplaceAllString(strings.TrimSpace(line), ""))
		if l == "" || strings.HasPrefix(l, "exit status ") {
			continue
		}
		if r := []rune(l); len(r) > 200 {
			l = string(r[:199]) + "…"
		}
		return l
	}
	return ""
}

// installGVisor fetches a release and unpacks the files
// agentyard uses (the tarball is zstd; no host tool is needed).
func installGVisor(ctx context.Context, o Options, version string, a asset, rep *progress.Reporter) error {
	done, err := oneInstall(ctx, o.Home, spec.GVisorTool)
	if err != nil {
		return err
	}
	defer done()
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepGVisor, "downloading gVisor "+version, a.Size, nil))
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
	dst := gvisorDir(o.Home, version)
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
