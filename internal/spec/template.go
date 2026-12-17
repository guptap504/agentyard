package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// TemplateFormat versions the template layout itself (what init.sh does
// besides the spec's own steps). Bump it to rebuild every template.
const TemplateFormat = 3

// TemplateInputs is everything that goes into a template, and so into its
// hash: the toolchain section plus the harness and its pinned version.
// Model, MCP servers, permissions, mounts, egress and credentials are not
// inputs: they're rendered at every start (§2.1). Nor are cpus and memory
// (create-time) or the smolmesh guest binary (mounted at /opt/smolmesh).
type TemplateInputs struct {
	Format         int      `json:"format"`
	Harness        string   `json:"harness"`
	HarnessVersion string   `json:"harness_version"`
	Image          string   `json:"image"`
	Init           []string `json:"init"`
	MCPPackages    []string `json:"mcp_packages"`
}

// TemplateInputs returns the template's inputs.
func (s *Spec) TemplateInputs() TemplateInputs {
	return TemplateInputs{
		Format:         TemplateFormat,
		Harness:        s.Harness,
		HarnessVersion: s.Toolchain.HarnessVersion,
		Image:          s.Toolchain.Image,
		Init:           s.Toolchain.Init,
		MCPPackages:    s.Toolchain.MCPPackages,
	}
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

// GuestMount is where the host's smolmesh guest binary is mounted read-only
// in every VM, so guest and daemon always speak the same wire version and an
// upgrade never rebuilds a template (§2.1).
const GuestMount = "/opt/smolmesh"

// guestBinary runs the guest subcommands (hooks and the MCP shim).
const guestBinary = GuestMount + "/smolmesh"

// Smolfile renders the build machine's Smolfile. buildDir holds init.sh;
// it's mounted by absolute path, because a relative Smolfile volume
// resolves against the caller's CWD (P5). cpus and memory are left to
// smolvm: they're create-time settings of each instance.
func (s *Spec) Smolfile(buildDir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# smolmesh template %s: toolchain only, no secrets, no logins.\n", s.TemplateHash())
	fmt.Fprintf(&b, "image = %s\n", tomlString(s.Toolchain.Image))
	b.WriteString("net = true  # for init only; every instance gets an explicit egress allowlist\n")
	env := make([]string, len(claudeEnv))
	for i, e := range claudeEnv {
		env[i] = tomlString(e)
	}
	fmt.Fprintf(&b, "env = [%s]  # baked in too, so the harness never updates itself away from its pin\n", strings.Join(env, ", "))
	b.WriteString("workdir = \"/workspace\"\n\n[dev]\n")
	fmt.Fprintf(&b, "volumes = [%s]\n", tomlString(buildDir+":/smolmesh-build:ro"))
	b.WriteString("init = [\"sh /smolmesh-build/init.sh\"]\n")
	return b.String()
}

// InitScript renders init.sh, which runs once as root on the build
// machine's first start. Only the claude adapter exists so far.
func (s *Spec) InitScript() (string, error) {
	if s.Harness != "claude" {
		return "", fmt.Errorf("%w: %s", ErrNoAdapter, s.Harness)
	}
	var b strings.Builder
	v := s.Toolchain.HarnessVersion
	b.WriteString("#!/bin/sh\n# smolmesh template init: toolchain only. Never writes credentials.\nset -eux\n")
	// The base tools on Debian (the default image, P5). Other images bring
	// their own (an image without apt-get must have curl and git already).
	b.WriteString("if command -v apt-get >/dev/null 2>&1; then\n")
	b.WriteString("  export DEBIAN_FRONTEND=noninteractive\n  apt-get update -qq\n")
	pkgs := "ca-certificates curl git ripgrep openssh-client procps less jq util-linux"
	if len(s.Toolchain.MCPPackages) > 0 {
		pkgs += " nodejs npm"
	}
	fmt.Fprintf(&b, "  apt-get install -yqq --no-install-recommends %s >/dev/null\nfi\n", pkgs)
	b.WriteString("id agent >/dev/null 2>&1 || useradd -m -u 1000 -s /bin/bash agent\n")
	b.WriteString("mkdir -p /state /workspace && chown agent:agent /state\n")
	for _, step := range s.Toolchain.Init {
		b.WriteString(step + "\n")
	}
	fmt.Fprintf(&b, "su - agent -c 'curl -fsSL https://claude.ai/install.sh | bash -s -- %s'\n", shellQuote(v))
	b.WriteString("ln -sf /home/agent/.local/bin/claude /usr/local/bin/claude\n")
	if v != "" && v != "latest" && v != "stable" {
		// A pinned version that didn't install fails the build here, not
		// at the first spawn.
		fmt.Fprintf(&b, "su - agent -c 'claude --version' | grep -F %s\n", shellQuote(v))
	}
	if len(s.Toolchain.MCPPackages) > 0 {
		args := make([]string, len(s.Toolchain.MCPPackages))
		for i, p := range s.Toolchain.MCPPackages {
			args[i] = shellQuote(p)
		}
		fmt.Fprintf(&b, "npm install -g %s\n", strings.Join(args, " "))
	}
	b.WriteString("git config --system --add safe.directory '*'\n")
	b.WriteString("{ echo \"harness=$(su - agent -c 'claude --version')\"; echo \"built=$(date -u +%Y-%m-%dT%H:%M:%SZ)\"; } > /etc/smolmesh-template\n")
	b.WriteString("if command -v apt-get >/dev/null 2>&1; then apt-get clean; rm -rf /var/lib/apt/lists/*; fi\n")
	b.WriteString("rm -rf /home/agent/.claude /home/agent/.claude.json /root/.claude /root/.claude.json /tmp/* /root/.cache /home/agent/.cache /root/.config/go\n")
	return b.String(), nil
}

func tomlString(s string) string {
	b, _ := json.Marshal(s) // JSON string escapes are valid TOML basic strings
	return string(b)
}
