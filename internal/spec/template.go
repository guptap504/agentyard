package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/guptap504/agentyard/internal/harness"
	toollayer "github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/sys"
)

// TemplateFormat versions the template layout itself (what init.sh does
// besides the spec's own steps, and how the pack is made). Bump it to
// rebuild every template. 4: the pack is closed by default (P8: its build
// VM's egress policy becomes every instance's default). 5: tool layers:
// Claude at a pinned version is a layer, so it leaves the template, and a
// profile hook keeps layers on login shells' PATH. 6: libatomic1 in the
// base packages (the node layer's binary needs it). 7: make,
// build-essential and vim in the base packages, so projects that differ
// only by them share a template. 8: libreadline8t64, which a pyenv
// layer's Python links. 9: python3, python3-venv and python-is-python3,
// so every agent finds a Python, and the profile hook keeps the layers
// agentyard adds by itself (AGENTYARD_PATH_AFTER) on login shells' PATH.
const TemplateFormat = 9

// TemplateInputs is everything that goes into a template, and so into its
// hash: the toolchain section plus the harness and its pinned version.
// Model, MCP servers, permissions, mounts, egress and credentials are not
// inputs: they're rendered at every start (§2.1). Nor are cpus and memory
// (create-time) or the agentyard guest binary (mounted at /opt/agentyard).
type TemplateInputs struct {
	Format         int      `json:"format"`
	Harness        string   `json:"harness"`
	HarnessVersion string   `json:"harness_version"`
	Image          string   `json:"image"`
	Init           []string `json:"init"`
	MCPPackages    []string `json:"mcp_packages"`
	// Rex is the Rex server layered in for rex: vm, at the host's version
	// ("" for rex: host, which keeps the hash of every other template).
	Rex string `json:"rex,omitempty"`
}

// TemplateInputs returns the template's inputs.
func (s *Spec) TemplateInputs() TemplateInputs {
	if s.HarnessLayered() {
		// The harness is a layer: the template is harness-free, so every
		// agent with this image and init shares it.
		return TemplateInputs{Format: TemplateFormat, Image: s.Toolchain.Image, Init: s.initSteps(), MCPPackages: s.Toolchain.MCPPackages, Rex: s.Toolchain.RexVersion}
	}
	return TemplateInputs{
		Format:         TemplateFormat,
		Harness:        s.Harness,
		HarnessVersion: s.Toolchain.HarnessVersion,
		Image:          s.Toolchain.Image,
		Init:           s.initSteps(),
		MCPPackages:    s.Toolchain.MCPPackages,
		Rex:            s.Toolchain.RexVersion,
	}
}

// initSteps are the spec's init steps that add something to the base: an
// install of base packages only (detection wrote `apt-get install make`
// before make joined the base) is left out, of the script and the hash,
// so it doesn't keep a project on a template of its own.
func (s *Spec) initSteps() []string {
	out := []string{}
	for _, step := range s.Toolchain.Init {
		if !toollayer.OnlyBase(step) {
			out = append(out, step)
		}
	}
	return out
}

// TemplateHash is the first 12 hex digits of the SHA-256 of the template
// inputs as JSON. Order matters in init and mcp_packages, since they run in
// order.
func (s *Spec) TemplateHash() string {
	b, err := json.Marshal(s.TemplateInputs())
	if err != nil {
		panic(err) // plain strings and ints always marshal
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

// TemplatePath is where the packed template lives. Templates are named by
// hash only, so agents with the same toolchain share one.
func (s *Spec) TemplatePath(dir string) string {
	return filepath.Join(dir, "templates", s.TemplateHash()+".smolmachine")
}

// GuestMount is where the host's agentyard guest binary is mounted read-only
// in every VM, so guest and daemon always speak the same wire version and an
// upgrade never rebuilds a template (§2.1).
const GuestMount = "/opt/agentyard"

// guestBinary runs the guest subcommands (hooks and the MCP shim).
const guestBinary = GuestMount + "/agentyard"

// Smolfile renders the build machine's Smolfile. buildDir holds init.sh;
// it's mounted by absolute path, because a relative Smolfile volume
// resolves against the caller's CWD (P5). cpus are left
// to smolvm and memory is the create's (buildMemory): both are settings of
// each instance, not of the template.
func (s *Spec) Smolfile(buildDir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# agentyard template %s: toolchain only, no secrets, no logins.\n", s.TemplateHash())
	fmt.Fprintf(&b, "image = %s\n", tomlString(s.Toolchain.Image))
	b.WriteString("net = true  # for init only; every instance gets an explicit egress allowlist\n")
	baked := s.bakedEnv()
	if s.HarnessLayered() {
		baked = nil // a layer can't update itself (read-only); its env is set at create
	}
	env := make([]string, len(baked))
	for i, e := range baked {
		env[i] = tomlString(e)
	}
	if len(env) > 0 {
		fmt.Fprintf(&b, "env = [%s]  # baked in too, so the harness never updates itself away from its pin\n", strings.Join(env, ", "))
	}
	b.WriteString("workdir = \"/workspace\"\n\n[dev]\n")
	fmt.Fprintf(&b, "volumes = [%s]\n", tomlString(buildDir+":/agentyard-build:ro"))
	b.WriteString("init = [\"sh /agentyard-build/init.sh\"]\n")
	return b.String()
}

// InitScript renders init.sh, which runs once as root on the build
// machine's first start: base tools, the spec's init, the harness at its
// pinned version (its adapter's install), MCP packages and, for rex: vm,
// Rex.
func (s *Spec) InitScript() (string, error) {
	a, err := s.Adapter()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("#!/bin/sh\n# agentyard template init: toolchain only. Never writes credentials.\nset -eux\n")
	// The base tools on Debian (the default image, P5). Other images bring
	// their own (an image without apt-get must have curl and git already).
	b.WriteString("if command -v apt-get >/dev/null 2>&1; then\n")
	b.WriteString("  export DEBIAN_FRONTEND=noninteractive\n  apt-get update -qq\n")
	pkgs := strings.Join(toollayer.BasePackages, " ")
	if len(s.Toolchain.MCPPackages) > 0 {
		pkgs += " nodejs npm"
	}
	fmt.Fprintf(&b, "  apt-get install -yqq --no-install-recommends %s >/dev/null\nfi\n", pkgs)
	b.WriteString("id agent >/dev/null 2>&1 || useradd -m -u 1000 -s /bin/bash agent\n")
	b.WriteString("mkdir -p /state /workspace && chown agent:agent /state\n")
	b.WriteString("set +x\n" + toollayer.Retry + "set -x\n")
	for _, step := range s.initSteps() {
		b.WriteString(step + "\n")
	}
	if !s.HarnessLayered() { // a layer is mounted from <home>/layers at every start (ToolLayers)
		ins, err := s.install()
		if err != nil {
			return "", err
		}
		b.WriteString(ins.Template)
	}
	if len(s.Toolchain.MCPPackages) > 0 {
		args := make([]string, len(s.Toolchain.MCPPackages))
		for i, p := range s.Toolchain.MCPPackages {
			args[i] = harness.ShellQuote(p)
		}
		fmt.Fprintf(&b, "npm install -g %s\n", strings.Join(args, " "))
	}
	if s.Toolchain.RexVersion != "" {
		layer, err := RexLayerScript(s.Toolchain.RexVersion)
		if err != nil {
			return "", err
		}
		b.WriteString(layer)
	}
	b.WriteString(toollayer.RetryEnd)
	b.WriteString("git config --system --add safe.directory '*'\n")
	b.WriteString("cat > /etc/profile.d/agentyard-layers.sh <<'AGENTYARD_EOF'\n" + toollayer.ProfileHook + "AGENTYARD_EOF\n")
	marker := `echo "harness=$(su - agent -c '` + a.Info().Binary + ` --version')"; echo "built=$(date -u +%Y-%m-%dT%H:%M:%SZ)"`
	if s.HarnessLayered() {
		marker = `echo "harness=layer"; echo "built=$(date -u +%Y-%m-%dT%H:%M:%SZ)"`
	}
	if s.Toolchain.RexVersion != "" {
		marker += `; echo "rex=$(rex version | head -1)"`
	}
	b.WriteString("{ " + marker + "; } > /etc/agentyard-template\n")
	b.WriteString("if command -v apt-get >/dev/null 2>&1; then apt-get clean; rm -rf /var/lib/apt/lists/*; fi\n")
	b.WriteString("rm -rf " + strings.Join(append(cleanup(), "/tmp/*", "/root/.cache", "/home/agent/.cache", "/root/.config/go"), " ") + "\n")
	return b.String(), nil
}

func tomlString(s string) string {
	b, _ := json.Marshal(s) // JSON string escapes are valid TOML basic strings
	return string(b)
}

// RexDebs pins the Linux arm64 Rex package of each Rex version agentyard
// knows, by its SHA-256 in the apt repo's Packages index (P8). rex: vm
// needs the host's version here.
var RexDebs = map[string]string{
	"1.0.1": "17e27134ab9568cac696ab0661597b4d7789d606fb035dc684b6e2d9e86f280a",
}

// RexDebURL is where the build VM downloads a Rex .deb (it needs only this
// host; every dependency is already in debian:trixie).
func RexDebURL(version string) string {
	return "https://pkgs.superlogical.com/rex/apt/pool/main/r/rex/" + RexDebName(version)
}

// RexDebName is the package's file name.
func RexDebName(version string) string { return "rex_" + version + "_arm64.deb" }

// RexDebMount is where a build may find the .deb already downloaded (a
// read-only mount of a host dir holding RexDebName); without it the build
// VM downloads it from RexDebURL.
const RexDebMount = "/agentyard-rex"

// RexSocket is the in-VM Rex server's socket: guest root's default, which
// the agent user can't open (/root is 0700).
const RexSocket = "/root/.local/state/rex/run/server.sock"

// AgentLogin is root's login shell in a rex: vm template, so every terminal
// the in-VM Rex server starts runs as agent.
const AgentLogin = "/usr/local/bin/agent-login"

// RexLayerScript is the init.sh part that layers a Rex server into the
// template (rex: vm, the hardened variant of P8): the sha-pinned .deb, a
// root-owned server state dir, root's login shell dropping every terminal
// to agent in the project folder with REX_AUTOSTART=0, and a profile hook
// for terminals that start in $HOME. It runs as root, once.
func RexLayerScript(version string) (string, error) {
	sha, ok := RexDebs[version]
	if !ok {
		return "", fmt.Errorf("rex: vm: agentyard has no pinned Linux package for Rex %s (it knows %s)", version, strings.Join(knownRex(), ", "))
	}
	name := RexDebName(version)
	var b strings.Builder
	b.WriteString("# Rex server layer (rex: vm): Rex " + version + " for linux/arm64, sha-pinned.\n")
	fmt.Fprintf(&b, "deb=%s/%s\n", RexDebMount, name)
	fmt.Fprintf(&b, "if [ ! -f \"$deb\" ]; then deb=/tmp/%s; curl -fsSL -o \"$deb\" %s; fi\n", name, harness.ShellQuote(RexDebURL(version)))
	fmt.Fprintf(&b, "echo \"%s  $deb\" | sha256sum -c -\n", sha)
	b.WriteString("dpkg -i \"$deb\" >/dev/null\nrm -f /tmp/" + name + "\n")
	fmt.Fprintf(&b, "rex version | grep -F %s\n", harness.ShellQuote("rex "+version))
	b.WriteString("install -d -m 0700 /root/.local /root/.local/state /root/.local/state/rex\n")
	b.WriteString("cat > " + AgentLogin + " <<'AGENTYARD_EOF'\n" + agentLoginScript + "AGENTYARD_EOF\n")
	b.WriteString("chmod 0755 " + AgentLogin + "\n")
	b.WriteString("grep -qx " + AgentLogin + " /etc/shells || echo " + AgentLogin + " >> /etc/shells\n")
	b.WriteString("usermod -s " + AgentLogin + " root\n")
	b.WriteString("cat > /etc/profile.d/agentyard-workspace.sh <<'AGENTYARD_EOF'\n" + workspaceHook + "AGENTYARD_EOF\n")
	return b.String(), nil
}

func knownRex() []string {
	var out []string
	for v := range RexDebs {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// agentLoginScript is root's login shell under rex: vm. The Rex server runs
// as root, so every terminal it starts (new tabs, splits, commands, blocks
// restored after a restart) comes through here and runs as agent, which
// can't open /root: nothing in a tab can reach the server or the clients
// attached to it (P8, hardened variant).
const agentLoginScript = `#!/bin/sh
# agentyard (rex: vm): every terminal of the in-VM Rex server runs as agent.
case "$PWD" in ""|/|/root|/root/*) cd /workspace 2>/dev/null || cd /projects 2>/dev/null || cd /home/agent ;; esac
# REX_AUTOSTART=0: a rex command in a tab must not start a private server for agent.
exec setpriv --reuid=agent --regid=agent --init-groups \
  env HOME=/home/agent USER=agent LOGNAME=agent SHELL=/bin/bash REX_AUTOSTART=0 /bin/bash -l "$@"
`

// workspaceHook sends a Rex terminal that starts in $HOME (no cwd, or a
// Mac path from the host CLI) to the project folder.
const workspaceHook = `# agentyard: Rex terminals that would start in $HOME start in the project instead.
if [ -n "${REX_BLOCK:-}" ] && [ "$PWD" = "$HOME" ]; then
  if [ -d /workspace ]; then cd /workspace; elif [ -d /projects ]; then cd /projects; fi
fi
`

// HostRexVersion is the host's Rex version, from `rex version` ("" when
// rex isn't on the PATH). It is asked once per process; tests replace it.
var HostRexVersion = sync.OnceValue(func() string {
	out, err := sys.Command("rex", "version").Output()
	if err != nil {
		return ""
	}
	return ParseRexVersion(string(out))
})

// ParseRexVersion reads the version from `rex version` output ("rex 1.0.1").
func ParseRexVersion(out string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	f := strings.Fields(first)
	if len(f) >= 2 && f[0] == "rex" {
		return f[1]
	}
	return ""
}
