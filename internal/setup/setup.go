// Package setup installs what agentyard runs on, as the user and without
// root, the way VS Code Remote-SSH sets up a host: smolvm and Rex, each a
// pinned release with a pinned checksum, under $AGENTYARD_HOME/runtime. A
// copy already on the machine at the pinned version is used in place.
//
// Every agentyard process puts runtime/bin first on its PATH (UsePath), so
// the daemon, the app and the CLI find the same smolvm and rex however
// they were started (an app opened from the Dock gets no Homebrew PATH).
//
// Nothing here asks for anything. What can't be done as the user (no
// /dev/kvm access, say) is reported, with what it means.
package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/userns"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
)

// The pins: what this agentyard was tested against. A new pin is a new
// install (the old one stays until agentyard clean).
const (
	SmolvmVersion = "1.42.0"
	RexVersion    = "1.0.1"
)

// asset is one download: where, its SHA-256, and its size for the message.
type asset struct {
	URL  string
	SHA  string
	Size int64
}

// smolvmAssets are smolvm's release tarballs, by GOOS/GOARCH (the SHA-256s
// from the release's checksums.sha256).
var smolvmAssets = map[string]asset{
	"darwin/arm64": {smolvmURL("darwin-arm64"), "7f9a4cb5ef230aa05b48f8740dc6082350c7bcf40ddf997e8cd0f4fbf2f41c53", 48261152},
	"linux/arm64":  {smolvmURL("linux-arm64"), "c251ee8121fc8c9c74f0e80527c53e3632e84ac299589835b3d15638fa8e7bb1", 57005968},
	"linux/amd64":  {smolvmURL("linux-x86_64"), "e22af1f25fd09c83f6c93e45d747fe853a2428c6d30abbbd071eac984ea40ee6", 59672214},
}

func smolvmURL(platform string) string {
	return "https://github.com/smol-machines/smolvm/releases/download/v" + SmolvmVersion + "/smolvm-" + SmolvmVersion + "-" + platform + ".tar.gz"
}

// rexAssets are Superlogical's own packages: the notarized app on macOS,
// the apt repo's .deb on Linux (SHA-256s from its Packages index).
var rexAssets = map[string]asset{
	"darwin/arm64": {"https://blob.superlogical.com/public/rex-app/stable-arm64/Rex-1.0.1-2429.dmg", "cc238bab7283b756937d3af2b960f61fd894b4ac36c20d9b585e3a0cc0c07f05", 54700656},
	"linux/arm64":  {rexDebURL("arm64"), "17e27134ab9568cac696ab0661597b4d7789d606fb035dc684b6e2d9e86f280a", 17 << 20},
	"linux/amd64":  {rexDebURL("amd64"), "184bdd3c16baac8f9aa5b9624b129962ad3e9e6b717b13a6388be1ee07a13810", 17784524},
}

func rexDebURL(arch string) string {
	return "https://pkgs.superlogical.com/rex/apt/pool/main/r/rex/rex_" + RexVersion + "_" + arch + ".deb"
}

// RexTeam is Superlogical's Apple developer team: a Rex.app signed by
// anyone else isn't used.
const RexTeam = "AG92C3PT77"

// Sandboxes an agent can run in.
const (
	SandboxSmolvm = "smolvm" // a microVM: Hypervisor.framework or KVM
	SandboxGVisor = "gvisor" // a rootless gVisor sandbox: Linux without a usable hypervisor
	SandboxNone   = "none"   // none this user can use here: agents run unisolated, as the user
)

// Tool is one installed program.
type Tool struct {
	Path    string `json:"path"`    // what runtime/bin links to
	Version string `json:"version"` // as it reports it
	Source  string `json:"source"`  // "installed by agentyard", or where it was found
}

// Manifest is what setup found and installed: runtime/manifest.json.
type Manifest struct {
	Pins       string `json:"pins"` // the pins it was made for; others mean run setup again
	Platform   string `json:"platform"`
	Sandbox    string `json:"sandbox"`               // SandboxSmolvm, SandboxGVisor or SandboxNone
	SandboxWhy string `json:"sandbox_why,omitempty"` // why none
	// ClientOnly: agents don't run on this machine at all (Windows, for
	// now): it manages agents on the user's other machines. SandboxWhy
	// says why.
	ClientOnly bool `json:"client_only,omitempty"`
	// Upgrade is the one step, as root, that would give this machine a
	// sandbox. agentyard never runs it: it shows it, so the user knows.
	Upgrade *Upgrade `json:"upgrade,omitempty"`
	Smolvm  *Tool    `json:"smolvm,omitempty"`
	Claude  *Tool    `json:"claude,omitempty"` // with no sandbox: the account's own Claude Code
	Rex     *Tool    `json:"rex,omitempty"`
	// Container is the engine for isolation: devcontainer, and why it
	// can't run here when it can't.
	Container *Container `json:"container,omitempty"`
	// GVisor is gVisor for isolation: gvisor (and the machine's sandbox
	// where smolvm can't run).
	GVisor  *GVisor   `json:"gvisor,omitempty"`
	Checked time.Time `json:"checked"`
}

// Upgrade is a step only an admin can take, and what it gives.
type Upgrade struct {
	Command string `json:"command"` // to run once, as root
	Then    string `json:"then"`    // what to do after it, in the CLI's words
	Gives   string `json:"gives"`   // what changes
	// Relogin: it adds this account to a group, which applies only to
	// processes started after the next login.
	Relogin bool `json:"relogin,omitempty"`
}

// AdminStep is the admin step to name in a summary: a hypervisor's, else
// gVisor's (nil: none would help).
func (m Manifest) AdminStep() *Upgrade {
	if m.Upgrade != nil {
		return m.Upgrade
	}
	if m.GVisor != nil {
		return m.GVisor.Upgrade
	}
	return nil
}

// pins identifies this build's pins.
func pins() string {
	return "smolvm " + SmolvmVersion + ", rex " + RexVersion + ", gvisor " + GVisorVersion
}

// Options is the machine setup works on. Zero values are the real one.
type Options struct {
	Home   string // the agentyard home ($AGENTYARD_HOME)
	User   string // the user's home directory (for ~/Applications, ~/.terminfo)
	GOOS   string
	GOARCH string
	// Run runs a program and returns its stdout (tests swap it).
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
	// HTTP fetches the downloads (nil: http.DefaultClient).
	HTTP *http.Client
	// KVM says whether this user can open /dev/kvm (kvmAccess).
	KVM func() KVMAccess
	// Userns reports Ubuntu's AppArmor userns restriction (nil: read it
	// from /proc).
	Userns func() bool
	// AgentUID finds the uid rootless Docker's container agent is here
	// (filled with userns.AgentHostUID).
	AgentUID func() (int, error)
	// Username is the account setup runs as (for the upgrade command).
	Username string
	// LookPath finds a program on the PATH, runtime/bin excluded.
	LookPath func(string) (string, error)
	// Apps are the folders searched for Rex.app (nil: /Applications and
	// ~/Applications). Rex is installed into the last.
	Apps []string
	// Assets swaps the downloads (tests).
	SmolvmAssets, RexAssets, GVisorAssets map[string]asset
}

func (o *Options) fill() {
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
	if o.User == "" {
		o.User, _ = os.UserHomeDir()
	}
	if o.Run == nil {
		o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		}
	}
	if o.HTTP == nil {
		o.HTTP = http.DefaultClient
	}
	if o.KVM == nil {
		o.KVM = kvmAccess
	}
	if o.AgentUID == nil {
		o.AgentUID = userns.AgentHostUID
	}
	if o.Username == "" {
		if u, err := user.Current(); err == nil {
			o.Username = u.Username
		} else {
			o.Username = "$USER"
		}
	}
	if o.LookPath == nil {
		bin := BinDir(o.Home)
		o.LookPath = func(name string) (string, error) { return lookPathExcept(name, bin) }
	}
	if o.Apps == nil {
		o.Apps = []string{"/Applications", filepath.Join(o.User, "Applications")}
	}
	if o.SmolvmAssets == nil {
		o.SmolvmAssets = smolvmAssets
	}
	if o.RexAssets == nil {
		o.RexAssets = rexAssets
	}
}

func (o *Options) platform() string { return o.GOOS + "/" + o.GOARCH }

// Dir is where setup keeps what it installs; BinDir is what goes on PATH.
func Dir(home string) string    { return filepath.Join(home, "runtime") }
func BinDir(home string) string { return filepath.Join(Dir(home), "bin") }

func manifestFile(home string) string { return filepath.Join(Dir(home), "manifest.json") }

// UsePath puts runtime/bin first on this process's PATH, so it and every
// program it starts find setup's smolvm and rex. A missing dir is skipped.
func UsePath(home string) {
	bin := BinDir(home)
	if fi, err := os.Stat(bin); err != nil || !fi.IsDir() {
		return
	}
	path := os.Getenv("PATH")
	if slices.Contains(filepath.SplitList(path), bin) {
		return
	}
	os.Setenv("PATH", bin+string(filepath.ListSeparator)+path)
}

// Load reads the manifest; ok is false when there is none, or it was made
// for other pins, or one of its links is gone: setup needs to run.
func Load(home string) (m Manifest, ok bool) {
	b, err := os.ReadFile(manifestFile(home))
	if err != nil || json.Unmarshal(b, &m) != nil || m.Pins != pins() {
		return m, false
	}
	for _, t := range []*Tool{m.Smolvm, m.Rex} {
		if t != nil {
			if _, err := os.Stat(t.Path); err != nil {
				return m, false
			}
		}
	}
	if m.ClientOnly {
		return m, true // nothing installed to check
	}
	if m.Rex == nil || m.Container == nil || m.GVisor == nil {
		return m, false
	}
	// A sandbox that has become usable (the admin step was taken) means
	// setting up again, to install it and switch to it.
	if m.Sandbox != SandboxSmolvm && runtime.GOOS == "linux" && kvmAccess() == KVMOK {
		return m, false
	}
	if !m.GVisor.Ready() && m.GVisor.Upgrade != nil && fileExists(AppArmorProfilePath) {
		return m, false
	}
	return m, true
}

// Needed reports whether setup has to run before the daemon can.
func Needed(home string) bool {
	_, ok := Load(home)
	return !ok
}

// Steps of a setup, in its progress events (op "setup").
const (
	StepPlatform = "platform"
	StepSandbox  = "sandbox"
	StepSmolvm   = "smolvm"
	StepRex      = "rex"
	StepClaude   = "claude"
)

// ClaudeVersion is the Claude Code an unisolated host gets when it has
// none (the version VM templates pin).
var ClaudeVersion = "2.1.351"

// Ensure checks the machine and installs what's missing. rep gets a line
// per step. A machine where no sandbox can run isn't an error: the
// manifest says why, and agents that need one say so when they start.
func Ensure(ctx context.Context, o Options, rep *progress.Reporter) (Manifest, error) {
	return run(ctx, o, rep, true)
}

// Check is Ensure without changes: what's there, and what Ensure would do.
func Check(ctx context.Context, o Options, rep *progress.Reporter) (Manifest, error) {
	return run(ctx, o, rep, false)
}

// EnsureHostClaude links (or installs, as the user) the Claude Code that
// unisolated agents run, on a machine whose agents are otherwise
// sandboxed: setup leaves it out there until an agent sets isolation:
// none. It records it in the manifest and returns its path.
func EnsureHostClaude(ctx context.Context, o Options, rep *progress.Reporter) (string, error) {
	o.fill()
	if m, ok := Load(o.Home); ok && m.Claude != nil && fileExists(m.Claude.Path) {
		return m.Claude.Path, nil
	}
	if p := filepath.Join(BinDir(o.Home), "claude"); fileExists(p) {
		return p, nil
	}
	c, err := ensureClaude(ctx, o, rep, true)
	if err != nil {
		return "", err
	}
	if m, ok := Load(o.Home); ok {
		m.Claude = c
		b, _ := json.MarshalIndent(m, "", "  ")
		if err := writeFile(manifestFile(o.Home), append(b, '\n'), 0o644); err != nil {
			return "", err
		}
	}
	return c.Path, nil
}

// ErrMissing is Check's error when something would be installed.
var ErrMissing = errors.New("setup needed: run agentyard setup")

func run(ctx context.Context, o Options, rep *progress.Reporter, install bool) (Manifest, error) {
	o.fill()
	m := Manifest{Pins: pins(), Platform: o.platform()}
	rep.Begin(StepPlatform)
	switch m.Platform {
	case "darwin/arm64", "linux/arm64", "linux/amd64":
		rep.OK(StepPlatform, platformName(o.GOOS, o.GOARCH), map[string]any{"platform": m.Platform})
	case "windows/amd64", "windows/arm64":
		// Agents don't run here yet: nothing to install. The daemon links
		// to the user's other machines and runs their agents there.
		m.Sandbox, m.SandboxWhy, m.ClientOnly = SandboxNone, ClientOnlyWhy, true
		rep.OK(StepPlatform, platformName(o.GOOS, o.GOARCH)+": this PC manages agents on your other machines", map[string]any{"platform": m.Platform, "client_only": true})
		for _, s := range []string{StepSandbox, StepSmolvm, StepRex} {
			rep.Skip(s, "not needed on a machine that runs no agents", nil)
		}
		if !install {
			return m, nil
		}
		m.Checked = time.Now().UTC()
		b, _ := json.MarshalIndent(m, "", "  ")
		return m, writeFile(manifestFile(o.Home), append(b, '\n'), 0o644)
	default:
		err := fmt.Errorf("agentyard doesn't run on %s yet: macOS on Apple silicon and Linux (arm64, x86_64) do", m.Platform)
		rep.Fail(StepPlatform, err.Error(), err, "", nil)
		return m, err
	}

	rep.Begin(StepSandbox)
	m.Sandbox, m.SandboxWhy, m.Upgrade = sandboxOf(ctx, o)
	unisolated := func() {
		rep.Warn(StepSandbox, fmt.Sprintf("agents here run without isolation, as %s: they can read and change everything this account can (%s)", o.Username, m.SandboxWhy), map[string]any{"sandbox": m.Sandbox})
		if u := m.AdminStep(); u != nil {
			rep.Info(StepSandbox, fmt.Sprintf("to give them %s, an admin runs once: %s; then %s (agentyard never runs it itself)", u.Gives, u.Command, u.Then), map[string]any{"upgrade": u.Command})
		}
	}
	switch {
	case m.Sandbox != SandboxNone:
		rep.OK(StepSandbox, "agents run in smolvm microVMs ("+hypervisorName(o.GOOS)+")", map[string]any{"sandbox": m.Sandbox})
	case o.GOOS == "linux":
		rep.Info(StepSandbox, "no usable hypervisor ("+m.SandboxWhy+"): gVisor is checked below", nil)
	default:
		unisolated()
	}

	missing := false
	if m.Sandbox == SandboxSmolvm {
		t, err := ensureSmolvm(ctx, o, rep, install)
		if err != nil {
			if !errors.Is(err, ErrMissing) {
				rep.Fail(StepSmolvm, "smolvm "+SmolvmVersion+": "+err.Error(), err, "", nil)
				return m, err
			}
			missing = true
		}
		m.Smolvm = t
	} else {
		rep.Skip(StepSmolvm, "not needed without a hypervisor", nil)
	}
	t, err := ensureRex(ctx, o, rep, install)
	if err != nil {
		if !errors.Is(err, ErrMissing) {
			rep.Fail(StepRex, "Rex: "+err.Error(), err, "", nil)
			return m, err
		}
		missing = true
	}
	m.Rex = t
	m.Container = ensureContainer(ctx, o, rep, install)
	m.GVisor = ensureGVisor(ctx, o, rep, install)
	switch {
	case m.Sandbox != SandboxNone || o.GOOS != "linux":
	case m.GVisor.Ready():
		// No hypervisor, but gVisor runs: agents are isolated after all.
		m.Sandbox = SandboxGVisor
		rep.OK(StepSandbox, "agents run in rootless gVisor sandboxes (no usable hypervisor here: "+m.SandboxWhy+")", map[string]any{"sandbox": m.Sandbox})
		if u := m.Upgrade; u != nil {
			rep.Info(StepSandbox, fmt.Sprintf("for %s instead (stronger, and faster on builds), an admin runs once: %s; then %s", u.Gives, u.Command, u.Then), map[string]any{"upgrade": u.Command})
		}
	default:
		unisolated()
	}
	if m.Sandbox == SandboxNone {
		// Unisolated agents run this account's own Claude Code.
		c, err := ensureClaude(ctx, o, rep, install)
		if err != nil {
			if !errors.Is(err, ErrMissing) {
				rep.Fail(StepClaude, "Claude Code: "+err.Error(), err, "", nil)
				return m, err
			}
			missing = true
		}
		m.Claude = c
	}
	if missing {
		return m, ErrMissing
	}
	if !install {
		return m, nil
	}
	m.Checked = time.Now().UTC()
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := writeFile(manifestFile(o.Home), append(b, '\n'), 0o644); err != nil {
		return m, err
	}
	return m, nil
}

// ClientOnlyWhy is why a Windows PC runs no agents of its own.
const ClientOnlyWhy = "agents don't run on Windows yet: add a Linux or macOS machine (Machines, or agentyard host add) and its agents show here"

func platformName(goos, goarch string) string {
	os := map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "Windows"}[goos]
	arch := map[string]string{"arm64": "arm64", "amd64": "x86_64"}[goarch]
	if goos == "darwin" && goarch == "arm64" {
		arch = "Apple silicon"
	}
	return os + " on " + arch
}

func hypervisorName(goos string) string {
	if goos == "darwin" {
		return "Hypervisor.framework"
	}
	return "KVM"
}

// sandboxOf picks the sandbox this machine can run, as this user, and
// when it can't, why, and the admin step that would change that.
func sandboxOf(ctx context.Context, o Options) (string, string, *Upgrade) {
	if o.GOOS == "darwin" {
		out, err := o.Run(ctx, "/usr/sbin/sysctl", "-n", "kern.hv_support")
		if err == nil && strings.TrimSpace(string(out)) == "1" {
			return SandboxSmolvm, "", nil
		}
		return SandboxNone, "this Mac doesn't offer Hypervisor.framework", nil
	}
	switch k := o.KVM(); k {
	case KVMOK:
		return SandboxSmolvm, "", nil
	case KVMDenied:
		return SandboxNone, "/dev/kvm is there, but this account isn't in the kvm group", &Upgrade{
			Command: "sudo usermod -aG kvm " + o.Username,
			Then:    "log in again (the group applies from the next login) and run agentyard daemon restart: it switches to microVMs",
			Gives:   "isolation in smolvm microVMs",
			Relogin: true,
		}
	default:
		// No hardware virtualization: gVisor, if it runs (ensureGVisor).
		return SandboxNone, "this machine has no /dev/kvm, as most cloud VMs don't", nil
	}
}

// KVMAccess is what this user can do with /dev/kvm.
type KVMAccess int

const (
	KVMMissing KVMAccess = iota // no /dev/kvm
	KVMDenied                   // there, but not openable by this user
	KVMOK
)

// kvmAccess checks whether this user can open /dev/kvm read-write.
func kvmAccess() KVMAccess {
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	switch {
	case err == nil:
		f.Close()
		return KVMOK
	case errors.Is(err, os.ErrNotExist):
		return KVMMissing
	default:
		return KVMDenied
	}
}

// lookPathExcept is exec.LookPath with one directory left out.
func lookPathExcept(name, skip string) (string, error) {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d == "" || filepath.Clean(d) == filepath.Clean(skip) {
			continue
		}
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

// link points runtime/bin/name at target.
func link(home, name, target string) error {
	bin := BinDir(home)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(bin, name)
	tmp := dst + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func writeFile(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
