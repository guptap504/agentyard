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
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all" // the host harness's adapter
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
)

// The pins: what this agentyard was tested against. A new pin is a new
// install (the old one stays until agentyard clean).
const (
	SmolvmVersion = "1.45.1"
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
	"darwin/arm64": {smolvmURL("darwin-arm64"), "585f411a30c39bbaa7bc918608050307a1116cf80fb8ad06f21056b61d6c047e", 48354783},
	"linux/arm64":  {smolvmURL("linux-arm64"), "f8f453c5aebadf64f65b533ff0657cae81c5dcf41e998ee852d9720c2763491b", 57156069},
	"linux/amd64":  {smolvmURL("linux-x86_64"), "358ec05f60c112beecfa13fa715eaedb638c5f9c2556b18f9c1f417e84d76999", 59833021},
	// A zip: smolvm.exe with its DLLs, guest root and disk templates.
	"windows/amd64": {smolvmURL("windows-x86_64"), "03cc2dc909a471e875d47ddf52301106056577dad9406b57f2bf20ec55ff2855", 47884520},
}

func smolvmURL(platform string) string {
	ext := ".tar.gz"
	if strings.HasPrefix(platform, "windows") {
		ext = ".zip"
	}
	return "https://github.com/smol-machines/smolvm/releases/download/v" + SmolvmVersion + "/smolvm-" + SmolvmVersion + "-" + platform + ext
}

// rexAssets are Superlogical's own packages: the notarized app on macOS,
// the apt repo's .deb on Linux (SHA-256s from its Packages index), and on
// Windows the per-user zip (rex.exe and OpenConsole.exe) of the build
// "latest" named when 1.0.1 was it: its URL holds Rex's commit.
var rexAssets = map[string]asset{
	"darwin/arm64":  {"https://blob.superlogical.com/public/rex-app/stable-arm64/Rex-1.0.1-2429.dmg", "cc238bab7283b756937d3af2b960f61fd894b4ac36c20d9b585e3a0cc0c07f05", 54700656},
	"linux/arm64":   {rexDebURL("arm64"), "17e27134ab9568cac696ab0661597b4d7789d606fb035dc684b6e2d9e86f280a", 17 << 20},
	"linux/amd64":   {rexDebURL("amd64"), "184bdd3c16baac8f9aa5b9624b129962ad3e9e6b717b13a6388be1ee07a13810", 17784524},
	"windows/amd64": {rexZipURL("amd64"), "2111c3e53295ca0877a0a840fbff7c165aa19194f2b17adf3e14bc9aa0869c22", 20527658},
	"windows/arm64": {rexZipURL("arm64"), "c197f6d8fce08a86e5475a6162ee328bd646e763cfc0ead58d534464d98f087f", 18519253},
}

// RexCommit is the Rex 1.0.1 build, as rex version reports it.
const RexCommit = "fd6318a2a8b1aeb29f554dc25d55aaaa8febbdb0"

func rexZipURL(arch string) string {
	return "https://blob.superlogical.com/download/rex/stable/" + RexCommit + "/rex-windows-" + arch + ".zip"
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
	// Upgrade is the one step, as root, that would give this machine a
	// sandbox. agentyard never runs it: it shows it, so the user knows.
	Upgrade *Upgrade `json:"upgrade,omitempty"`
	Smolvm  *Tool    `json:"smolvm,omitempty"`
	Claude  *Tool    `json:"claude,omitempty"` // with no sandbox: the account's own default harness
	// HostHarnesses are the other harnesses installed for unisolated
	// agents, by name, as their first start needed them.
	HostHarnesses map[string]*Tool `json:"host_harnesses,omitempty"`
	Rex           *Tool            `json:"rex,omitempty"`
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
	// Restart: it applies after the machine restarts (a Windows feature).
	Restart bool `json:"restart,omitempty"`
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

// versionTimeout is how long a tool may take to say its version.
var versionTimeout = 30 * time.Second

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
	// Free is the free space on a path's volume (nil: disk.Free).
	Free func(path string) (int64, error)
	// KVM says whether this user can open /dev/kvm (kvmAccess).
	KVM func() KVMAccess
	// WHP says whether the Windows Hypervisor Platform is on, and
	// Symlinks whether this account can make a symbolic link in a folder
	// (Windows: Developer Mode, or elevated).
	WHP      func() bool
	Symlinks func(dir string) bool
	// Userns reports Ubuntu's AppArmor userns restriction (nil: read it
	// from /proc).
	Userns func() bool
	// AppArmorDir holds the host's AppArmor profiles ("": /etc/apparmor.d).
	AppArmorDir string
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
			if len(args) == 1 && args[0] == "--version" { // a tool that hangs isn't usable
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, versionTimeout)
				defer cancel()
			}
			cmd := sys.CommandContext(ctx, name, args...)
			cmd.Env = homeEnv(ctx)
			cmd.WaitDelay = time.Second
			return cmd.Output()
		}
	}
	if o.HTTP == nil {
		o.HTTP = http.DefaultClient
	}
	if o.KVM == nil {
		o.KVM = kvmAccess
	}
	if o.WHP == nil {
		o.WHP = whpPresent
	}
	if o.Symlinks == nil {
		o.Symlinks = canSymlink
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
		goos := o.GOOS
		o.LookPath = func(name string) (string, error) { return lookPathExcept(exe(goos, name), bin) }
	}
	if config.SpaceID(o.Home) != "" {
		o.apart()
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

// apart has setup find and install everything in o.Home, a space
// (config.Space): the programs the account has are its owner's, who may
// update or remove them, and nothing is put in the account's own folders.
func (o *Options) apart() {
	o.Apps = []string{Dir(o.Home)}
	find := o.LookPath
	o.LookPath = func(name string) (string, error) {
		if name == "smolvm" || name == "rex" || slices.ContainsFunc(harness.All(), func(a harness.Adapter) bool { return a.Info().Binary == name }) {
			return "", fmt.Errorf("%s: %w: this agentyard uses its own", name, exec.ErrNotFound)
		}
		return find(name)
	}
}

// tools is the home folder harnesses are installed under for unisolated
// agents.
func (o *Options) tools() string { return config.ToolsHome(o.Home, o.User) }

type homeKey struct{}

// atHome runs harnesses and their installers with o.tools() as their home
// folder (Run), where it isn't the user's.
func (o *Options) atHome(ctx context.Context) context.Context {
	if o.tools() == o.User {
		return ctx
	}
	return context.WithValue(ctx, homeKey{}, o.tools())
}

// homeEnv is the environment for a program run with ctx (atHome); nil:
// this process's.
func homeEnv(ctx context.Context) []string {
	home, _ := ctx.Value(homeKey{}).(string)
	if home == "" {
		return nil
	}
	_ = os.MkdirAll(home, 0o700)
	drop := []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_BIN_HOME"}
	add := []string{"HOME=" + home}
	if runtime.GOOS == "windows" {
		drop = []string{"HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA"}
		add = append(add, "USERPROFILE="+home, "APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"))
	}
	for _, a := range harness.All() {
		drop = append(drop, a.Info().HomeVars...)
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(drop, func(d string) bool { return d == k || runtime.GOOS == "windows" && strings.EqualFold(d, k) })
	})
	return append(env, add...)
}

func (o *Options) platform() string { return o.GOOS + "/" + o.GOARCH }

// Dir is where setup keeps what it installs; BinDir is what goes on PATH.
func Dir(home string) string    { return filepath.Join(home, "runtime") }
func BinDir(home string) string { return filepath.Join(Dir(home), "bin") }

func manifestFile(home string) string { return filepath.Join(Dir(home), "manifest.json") }

// UsePath puts runtime/bin first on this process's PATH, so it and every
// program it starts find setup's smolvm and rex. A missing dir is skipped.
// On Windows, where runtime/bin holds records, not links, it's the
// folders of the programs they name.
func UsePath(home string) {
	usePath(runtime.GOOS, home)
}

func usePath(goos, home string) {
	bin := BinDir(home)
	if fi, err := os.Stat(bin); err != nil || !fi.IsDir() {
		return
	}
	dirs := []string{bin}
	if goos == "windows" {
		dirs = nil
		for _, name := range []string{"smolvm", "rex", hostTool().Link} {
			if t := linkedTarget(goos, home, name); t != "" && !slices.Contains(dirs, filepath.Dir(t)) {
				dirs = append(dirs, filepath.Dir(t))
			}
		}
	}
	path := filepath.SplitList(os.Getenv("PATH"))
	var add []string
	for _, d := range dirs {
		if !slices.Contains(path, d) {
			add = append(add, d)
		}
	}
	if len(add) > 0 {
		os.Setenv("PATH", strings.Join(append(add, path...), string(filepath.ListSeparator)))
	}
}

// Load reads the manifest; ok is false when there is none, or it was made
// for other pins, or one of its links is gone: setup needs to run.
func Load(home string) (m Manifest, ok bool) {
	return Options{Home: home}.load()
}

// load is Load with o's checks of this machine (KVM, the hypervisor,
// symlinks), so a test's faked machine reads back as it was set up.
func (o Options) load() (m Manifest, ok bool) {
	o.GOOS = cmpOr(o.GOOS, runtime.GOOS)
	if o.KVM == nil {
		o.KVM = kvmAccess
	}
	if o.WHP == nil {
		o.WHP = whpPresent
	}
	if o.Symlinks == nil {
		o.Symlinks = canSymlink
	}
	home := o.Home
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
	if m.Rex == nil || m.Container == nil || m.GVisor == nil {
		return m, false
	}
	// A sandbox that has become usable (the admin step was taken) means
	// setting up again, to install it and switch to it.
	if m.Sandbox != SandboxSmolvm && o.GOOS == "linux" && o.KVM() == KVMOK {
		return m, false
	}
	if m.Sandbox != SandboxSmolvm && m.Platform == "windows/amd64" && o.WHP() && o.Symlinks(Dir(home)) {
		return m, false
	}
	// The admin step was taken for this home's runsc: set up again, to use
	// it. Not when agentyard's profile is there for another home's runsc
	// only: then nothing changed here, and setting up again on every start
	// would leave this home with no manifest (no dev containers either).
	if !m.GVisor.Ready() && m.GVisor.Upgrade != nil && ourProfileAttaches(AppArmorDir, runscOf(home, m.GVisor)) {
		return m, false
	}
	return m, true
}

// runscOf is the home's runsc: the manifest's, else where setup puts it.
func runscOf(home string, g *GVisor) string {
	if g.Runsc != "" {
		return g.Runsc
	}
	return filepath.Join(gvisorDir(home), "runsc")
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
)

// ClaudeVersion is the Claude Code an unisolated host gets when it has
// none (the version VM templates pin: its adapter's).
var ClaudeVersion = hostTool().Version

// hostHarness is the harness whose host install the manifest keeps in
// Claude, as it has from before the others (theirs are HostHarnesses):
// the first whose adapter says how (Install.Host). Setup installs none;
// an unisolated agent gets its own harness on its first start.
func hostHarness() harness.Adapter {
	for _, a := range harness.All() {
		if ins, _ := a.Install(harness.InstallInput{}); ins.Host != nil {
			return a
		}
	}
	return harness.Default()
}

// hostTool is how setup installs it.
func hostTool() *harness.HostInstall {
	ins, _ := hostHarness().Install(harness.InstallInput{})
	if ins.Host == nil {
		return &harness.HostInstall{}
	}
	return ins.Host
}

// Ensure checks the machine and installs what's missing. rep gets a line
// per step. A machine where no sandbox can run isn't an error: the
// manifest says why, and agents that need one say so when they start.
//
// One runs at a time in a home, whichever program's: the app sets a new
// machine up as it opens, and a project added meanwhile starts a daemon,
// which needs the same. The later one finds what the first installed, rather
// than unpack it again over programs that run by then (Windows refuses that).
func Ensure(ctx context.Context, o Options, rep *progress.Reporter) (Manifest, error) {
	done, err := alone(ctx, o.Home)
	if err != nil {
		return Manifest{}, err
	}
	defer done()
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
	if t, err := o.follow(ctx, rep, hostHarness()); err != nil {
		return "", err
	} else if t != nil {
		return t.Path, o.record(func(m *Manifest) { m.Claude = t })
	}
	if m, ok := o.load(); ok && m.Claude != nil && fileExists(m.Claude.Path) {
		return m.Claude.Path, nil
	}
	if p := toolPath(o.GOOS, o.Home, hostTool().Link); p != "" && fileExists(p) {
		return p, nil
	}
	c, err := ensureClaude(ctx, o, rep, true)
	if err != nil {
		return "", err
	}
	if err := o.record(func(m *Manifest) { m.Claude = c }); err != nil {
		return "", err
	}
	return c.Path, nil
}

// EnsureSmolvm gets smolvm ready for an agent that runs in a microVM, and
// returns the path to run it by: setup leaves it out until one does. It
// links the pinned version if it's installed (Homebrew's), else downloads
// it into runtime/smolvm-<version>, and records it in the manifest. The
// caller serializes calls.
func EnsureSmolvm(ctx context.Context, o Options, rep *progress.Reporter) (string, error) {
	o.fill()
	m, ok := o.load()
	if ok && m.Smolvm != nil && fileExists(m.Smolvm.Path) {
		return m.Smolvm.Path, nil
	}
	t, err := ensureSmolvm(ctx, o, rep, true)
	if err != nil {
		return "", err
	}
	if err := o.record(func(m *Manifest) { m.Smolvm = t }); err != nil {
		return "", err
	}
	return t.Path, nil
}

// smolvmInUse reports whether this home has set smolvm up before: its
// runtime/bin link (on Windows, its record) is there. Its agents may have
// VMs, so a new pin is installed with setup, not at the next start.
func smolvmInUse(goos, home string) bool {
	p := filepath.Join(BinDir(home), "smolvm")
	if goos == "windows" {
		p = linkRecord(home, "smolvm")
	}
	_, err := os.Lstat(p)
	return err == nil
}

// smolvmLater is what setup says of smolvm on a machine that hasn't used
// it yet: what an agent's first start in a microVM will do.
func smolvmLater(ctx context.Context, o Options) string {
	when := "an agent's first start in a microVM sets it up"
	if p, err := o.LookPath("smolvm"); err == nil {
		if out, err := o.Run(ctx, p, "--version"); err == nil && strings.TrimPrefix(strings.TrimSpace(firstLine(string(out))), "smolvm ") == SmolvmVersion {
			return fmt.Sprintf("smolvm %s: %s, with the one at %s", SmolvmVersion, when, p)
		}
	}
	if a, ok := o.SmolvmAssets[o.platform()]; ok {
		return fmt.Sprintf("smolvm %s: %s (a %s download)", SmolvmVersion, when, mb(a.Size))
	}
	return "smolvm " + SmolvmVersion + ": " + when
}

// EnsureHostHarness is EnsureHostClaude for the harness named name: the
// default one's is EnsureHostClaude; another's is recorded in the
// manifest's HostHarnesses.
func EnsureHostHarness(ctx context.Context, o Options, rep *progress.Reporter, name string) (string, error) {
	a, ok := harness.Get(name)
	if !ok {
		return "", fmt.Errorf("no harness %s", name)
	}
	done, err := oneInstall(ctx, o.Home, a.Info().Name)
	if err != nil {
		return "", err
	}
	defer done()
	if a.Info().Name == hostHarness().Info().Name {
		return EnsureHostClaude(ctx, o, rep)
	}
	o.fill()
	ins, _ := a.Install(harness.InstallInput{})
	if ins.Host == nil {
		return "", fmt.Errorf("%s has no host install", a.Info().Label)
	}
	record := func(t *Tool) error {
		return o.record(func(m *Manifest) {
			if m.HostHarnesses == nil {
				m.HostHarnesses = map[string]*Tool{}
			}
			m.HostHarnesses[name] = t
		})
	}
	if t, err := o.follow(ctx, rep, a); err != nil {
		return "", err
	} else if t != nil {
		return t.Path, record(t)
	}
	// A pinned line is used only on it: a link to another version (the
	// user's own, or an older agentyard's pin) is looked at again.
	// The pinned copy agentyard installed gives way to one of the user's
	// own on the line once they have one (its version is looked at then).
	line := ins.Host.SameLine
	if m, ok := o.load(); ok && m.HostHarnesses[name] != nil && fileExists(m.HostHarnesses[name].Path) &&
		(!line || onLine(m.HostHarnesses[name].Version, ins.Host.Version)) &&
		!(line && m.HostHarnesses[name].Source == installedByAgentyard && hasOwn(o, a.Info().Binary, ins.Host.Local)) {
		return m.HostHarnesses[name].Path, nil
	}
	if p := toolPath(o.GOOS, o.Home, ins.Host.Link); !line && p != "" && fileExists(p) {
		return p, nil
	}
	t, err := ensureHost(ctx, o, rep, true, a)
	if err != nil {
		return "", err
	}
	if err := record(t); err != nil {
		return "", err
	}
	return t.Path, nil
}

// HostBinary is the harness binary that runs as the user here, without
// installing one: the user's own on the PATH, else the copy setup installed
// for unisolated agents. Its version isn't checked: it's for asking the
// harness something (its models), not running agents.
func HostBinary(o Options, name string) (string, error) {
	a, ok := harness.Get(name)
	if !ok {
		return "", fmt.Errorf("no harness %s", name)
	}
	o.fill()
	in := a.Info()
	if p, err := o.LookPath(in.Binary); err == nil {
		return p, nil
	}
	if m, ok := o.load(); ok {
		if t := m.HostHarnesses[in.Name]; t != nil && fileExists(t.Path) {
			return t.Path, nil
		}
		if in.Name == hostHarness().Info().Name && m.Claude != nil && fileExists(m.Claude.Path) {
			return m.Claude.Path, nil
		}
	}
	return "", fmt.Errorf("%s isn't installed on this machine (agentyard installs its own at an unisolated agent's first start)", in.Label)
}

// installedByAgentyard is a Tool's Source when setup installed it.
const installedByAgentyard = "installed by agentyard"

// hasOwn reports whether the user has a binary of their own on the PATH:
// not the copy agentyard installed under local.
func hasOwn(o Options, binary, local string) bool {
	p, err := o.LookPath(binary)
	if err != nil {
		return false
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	ours, _ := filepath.EvalSymlinks(filepath.Join(o.tools(), local))
	return ours == "" || !strings.HasPrefix(r, ours+string(filepath.Separator))
}

// ErrMissing is Check's error when something would be installed.
var ErrMissing = errors.New("setup needed: run agentyard setup")

func run(ctx context.Context, o Options, rep *progress.Reporter, install bool) (Manifest, error) {
	o.fill()
	m := Manifest{Pins: pins(), Platform: o.platform()}
	rep.Begin(StepPlatform)
	switch m.Platform {
	case "darwin/arm64", "linux/arm64", "linux/amd64", "windows/amd64", "windows/arm64":
		rep.OK(StepPlatform, platformName(o.GOOS, o.GOARCH), map[string]any{"platform": m.Platform})
	default:
		err := fmt.Errorf("agentyard doesn't run on %s yet: macOS on Apple silicon, Linux (arm64, x86_64) and Windows do", m.Platform)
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
	if m.Sandbox == SandboxSmolvm && !smolvmInUse(o.GOOS, o.Home) {
		// Not until an agent runs in a microVM: its first start installs
		// it (EnsureSmolvm), as an unisolated agent's harness comes on its
		// first start. A machine whose agents never use one downloads
		// nothing for them.
		rep.Skip(StepSmolvm, smolvmLater(ctx, o), nil)
	} else if m.Sandbox == SandboxSmolvm {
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
	// No harness here: an unisolated agent's own (this account's, else one
	// installed as the user) comes on its first start, for that agent's
	// harness only (EnsureHostHarness).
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

func platformName(goos, goarch string) string {
	os := map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "Windows"}[goos]
	arch := map[string]string{"arm64": "arm64", "amd64": "x86_64"}[goarch]
	if goos == "darwin" && goarch == "arm64" {
		arch = "Apple silicon"
	}
	return os + " on " + arch
}

func hypervisorName(goos string) string {
	switch goos {
	case "darwin":
		return "Hypervisor.framework"
	case "windows":
		return "Windows Hypervisor Platform"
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
	if o.GOOS == "windows" {
		return windowsSandbox(o)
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
	case KVMRelogin:
		return SandboxNone, "this account was added to the kvm group after it logged in, and nothing started since has it: log out of this machine everywhere, or restart it, and log in again", nil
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
	KVMRelogin                  // there, and openable once this user logs in anew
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
	}
	if u, err := user.Current(); err == nil {
		if g, err := user.LookupGroup("kvm"); err == nil {
			member, _ := u.GroupIds()
			has, err := os.Getgroups()
			if err == nil && groupPending(g.Gid, member, has) {
				return KVMRelogin
			}
		}
	}
	return KVMDenied
}

// groupPending says that the account is in the group gid (it's one of
// member) and this process, of an older login, isn't (has).
func groupPending(gid string, member []string, has []int) bool {
	n, err := strconv.Atoi(gid)
	return err == nil && slices.Contains(member, gid) && !slices.Contains(has, n)
}

// lookPathExcept is exec.LookPath with one directory left out.
func lookPathExcept(name, skip string) (string, error) {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d == "" || filepath.Clean(d) == filepath.Clean(skip) {
			continue
		}
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && (fi.Mode()&0o111 != 0 || runtime.GOOS == "windows") {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

// link points runtime/bin/name at target (on Windows, records it).
func link(goos, home, name, target string) error {
	bin := BinDir(home)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	if goos == "windows" {
		return writeFile(linkRecord(home, name), []byte(target+"\n"), 0o644)
	}
	dst := filepath.Join(bin, name)
	if was, err := os.Readlink(dst); err == nil && was == target {
		return nil
	}
	// A folder of its own: agents starting at once link the same program.
	dir, err := os.MkdirTemp(bin, "."+name+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, name)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func writeFile(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return sys.WriteAtomic(path, b, mode)
}
