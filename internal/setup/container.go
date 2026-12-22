package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
)

// DevcontainerCLIVersion is the devcontainer CLI (@devcontainers/cli) that
// isolation: devcontainer runs, installed with npm into runtime/devcontainer.
const DevcontainerCLIVersion = "0.93.0"

// StepContainer is setup's container engine step.
const StepContainer = "container"

// Container is the container engine dev containers run on, and the
// devcontainer CLI that brings them up.
type Container struct {
	Engine string `json:"engine,omitempty"` // the docker or podman binary
	Kind   string `json:"kind,omitempty"`   // docker | podman
	// Rootless: the engine runs as this user, so a container escape is this
	// account. Otherwise it is root on the engine's machine: this one on
	// Linux; on macOS, the engine's own Linux VM (OrbStack, Docker Desktop).
	Rootless bool   `json:"rootless,omitempty"`
	InVM     bool   `json:"in_vm,omitempty"` // the engine runs in a Linux VM of its own (macOS)
	Version  string `json:"version,omitempty"`
	// Node and CLI run the devcontainer CLI: node <CLI> up …
	Node string `json:"node,omitempty"`
	CLI  string `json:"cli,omitempty"`
	// Why says why dev containers can't run here ("" when they can).
	Why string `json:"why,omitempty"`
	// Fix is what would make them run (installing Docker, starting it).
	Fix string `json:"fix,omitempty"`
	// Upgrade is the admin command among those fixes, if there is one.
	Upgrade *Upgrade `json:"upgrade,omitempty"`
	// AgentUID: under rootless Docker on Linux, the uid the container's
	// agent (1000 inside) is on this machine; its folders are shared with
	// it through ACLs.
	AgentUID int `json:"agent_uid,omitempty"`
}

// podmanInstall is the admin step that installs rootless Podman with this
// Linux machine's package manager ("" if it has none agentyard knows).
func podmanInstall(o Options) *Upgrade {
	for _, pm := range []struct{ bin, cmd string }{
		{"apt-get", "sudo apt-get install -y podman"},
		{"dnf", "sudo dnf install -y podman"},
		{"zypper", "sudo zypper install -y podman"},
		{"pacman", "sudo pacman -S --noconfirm podman"},
		{"apk", "sudo apk add podman"},
	} {
		if _, err := o.LookPath(pm.bin); err == nil {
			return &Upgrade{Command: pm.cmd, Then: "run agentyard setup", Gives: "dev containers in rootless Podman (an escape stays your account)"}
		}
	}
	return nil
}

// Ready says whether dev containers can run.
func (c *Container) Ready() bool { return c != nil && c.Why == "" && c.Engine != "" && c.CLI != "" }

// candidates is engineCandidates (a test's machine has its own).
var candidates = engineCandidates

// engineCandidates are where Docker and Podman live besides the PATH: an
// app opened from the Dock has no Homebrew or OrbStack PATH.
func engineCandidates(user string) []string {
	return []string{
		filepath.Join(user, ".orbstack", "bin", "docker"),
		"/usr/local/bin/docker", "/opt/homebrew/bin/docker", "/usr/bin/docker",
		"/Applications/Docker.app/Contents/Resources/bin/docker",
		"/opt/homebrew/bin/podman", "/usr/local/bin/podman", "/usr/bin/podman",
	}
}

// DetectContainer finds a container engine that answers, as this user,
// and the devcontainer CLI. It never installs anything.
func DetectContainer(ctx context.Context, o Options) *Container {
	o.fill()
	c := &Container{}
	var found []string
	for _, name := range []string{"docker", "podman"} {
		if p, err := o.LookPath(name); err == nil {
			found = append(found, p)
		}
	}
	for _, p := range candidates(o.User) {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && !contains(found, p) {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		c.Why = "no Docker or Podman on this machine"
		c.Fix = "install OrbStack or Docker Desktop"
		if o.GOOS == "linux" {
			c.Fix = "an admin installs Podman, which runs rootless"
			c.Upgrade = podmanInstall(o)
		}
		return c
	}
	var down []string
	for _, p := range found {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		kind, rootless, version, err := engineInfo(cctx, o, p)
		cancel()
		if err != nil {
			down = append(down, p)
			continue
		}
		// A rootless engine beats one that runs as root, and on Linux
		// Podman beats rootless Docker (which can't map the folder).
		better := rootless && !c.Rootless
		if o.GOOS == "linux" && kind == "podman" && c.Kind == "docker" && c.Rootless {
			better = rootless
		}
		if c.Engine == "" || better {
			c.Engine, c.Kind, c.Rootless, c.Version = p, kind, rootless, version
		}
	}
	if c.Engine == "" {
		c.Engine = found[0]
		c.Why = filepath.Base(found[0]) + " is installed but doesn't answer (" + strings.Join(down, ", ") + ")"
		c.Fix = "start it (OrbStack or Docker Desktop on a Mac), then agentyard setup"
		if o.GOOS == "linux" {
			c.Fix = "start it, or for Docker an admin adds this account to the docker group (which is root on this machine), then agentyard setup"
			if filepath.Base(c.Engine) == "docker" {
				c.Upgrade = &Upgrade{Command: "sudo usermod -aG docker " + o.Username, Then: "log in again, then run agentyard setup",
					Gives: "dev containers in Docker, which runs as root here (the docker group is root on this machine)", Relogin: true}
			}
		}
		return c
	}
	if o.GOOS == "linux" && c.Kind == "docker" && c.Rootless {
		// The agent is a subordinate uid here: agentyard shares its
		// folders with it (internal/userns).
		if o.AgentUID != nil {
			c.AgentUID, _ = o.AgentUID()
		}
	}
	c.InVM = o.GOOS == "darwin"
	c.Node, c.CLI = findCLI(o)
	if c.CLI == "" {
		c.Why = cliMissing
		c.Fix = "agentyard setup installs it (it needs Node.js and npm)"
	}
	return c
}

// engineInfo asks an engine what it is: docker or podman, and whether it
// runs rootless.
func engineInfo(ctx context.Context, o Options, path string) (kind string, rootless bool, version string, err error) {
	out, err := o.Run(ctx, path, "version", "--format", "{{.Client.Version}}")
	version = strings.TrimSpace(firstLine(string(out)))
	if strings.Contains(filepath.Base(path), "podman") {
		out, err := o.Run(ctx, path, "info", "--format", "{{.Host.Security.Rootless}}")
		if err != nil {
			return "", false, "", err
		}
		return "podman", strings.TrimSpace(string(out)) == "true", version, nil
	}
	if err != nil {
		return "", false, "", err
	}
	out, err = o.Run(ctx, path, "info", "--format", "{{json .SecurityOptions}}")
	if err != nil {
		return "", false, "", err
	}
	return "docker", strings.Contains(string(out), "rootless"), version, nil
}

const cliMissing = "the devcontainer CLI isn't installed"

// cliAsset is the devcontainer CLI's npm tarball. It has no
// dependencies, so setup unpacks it without npm.
var cliAsset = asset{
	URL:  "https://registry.npmjs.org/@devcontainers/cli/-/cli-" + DevcontainerCLIVersion + ".tgz",
	SHA:  "96000b6035ba7052213827f7ee0cefa30fb29531f7485384dfe7b1da3d5556d9",
	Size: 719172,
}

// NodeVersion is the Node.js setup fetches for the CLI when the machine's
// own is missing or older than it needs (22.12).
const NodeVersion = "26.15.1"

var nodeAssets = map[string]asset{
	"darwin/arm64": {nodeURL("darwin-arm64"), "61736b6519adcc3142aba5a7cffe0763cd750f96b58a27ea4c95f109d9fe6515", 64168271},
	"linux/arm64":  {nodeURL("linux-arm64"), "445cbe20f8dd106dabd470c81bcb0f7758684dac81dc2b68dffcb8af6de927b5", 63387939},
	"linux/amd64":  {nodeURL("linux-x64"), "1866b4e5a0116e006cdffd40c32980429760613406df18fa5e8900efd0a662cd", 58495756},
}

func nodeURL(platform string) string {
	return "https://nodejs.org/dist/v" + NodeVersion + "/node-v" + NodeVersion + "-" + platform + ".tar.gz"
}

// cliDir is where setup installs the devcontainer CLI.
func cliDir(home string) string {
	return filepath.Join(Dir(home), "devcontainer", DevcontainerCLIVersion)
}

func cliScript(home string) string { return filepath.Join(cliDir(home), "devcontainer.js") }

// nodeDir holds the Node setup fetched (only its bin/node).
func nodeDir(home string) string { return filepath.Join(Dir(home), "node", NodeVersion) }

// nodeOK says whether a node binary is new enough for the CLI.
func nodeOK(ctx context.Context, o Options, path string) bool {
	out, err := o.Run(ctx, path, "--version")
	if err != nil {
		return false
	}
	var major, minor int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "v%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > 22 || major == 22 && minor >= 12
}

// findNode is a node new enough for the CLI: the machine's own, else the
// one setup fetched.
func findNode(ctx context.Context, o Options) string {
	var cands []string
	if p, err := o.LookPath("node"); err == nil {
		cands = append(cands, p)
	}
	cands = append(cands, "/opt/homebrew/bin/node", "/usr/local/bin/node", "/usr/bin/node", filepath.Join(nodeDir(o.Home), "node"))
	for _, p := range cands {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && nodeOK(ctx, o, p) {
			return p
		}
	}
	return ""
}

// findCLI is node and the pinned devcontainer CLI, when both are there.
func findCLI(o Options) (node, cli string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	node = findNode(ctx, o)
	if node == "" {
		return "", ""
	}
	if _, err := os.Stat(cliScript(o.Home)); err != nil {
		return node, ""
	}
	return node, cliScript(o.Home)
}

// ensureContainer finds the engine and, when there is one, installs the
// devcontainer CLI (and, if the machine's is missing or too old, Node),
// as the user. No engine isn't an error: dev containers are one isolation
// level of several.
func ensureContainer(ctx context.Context, o Options, rep *progress.Reporter, install bool) *Container {
	rep.Begin(StepContainer)
	if o.GOOS == "windows" {
		c := &Container{Why: "not supported on Windows yet", Fix: "agents here run in smolvm microVMs"}
		rep.Skip(StepContainer, "dev containers: "+c.Why, nil)
		return c
	}
	c := DetectContainer(ctx, o)
	if c.Why != "" && c.CLI == "" && c.Why != cliMissing || c.Engine == "" {
		msg := "dev containers: " + c.Why + " (" + c.Fix + ")"
		if u := c.Upgrade; u != nil {
			msg = "dev containers: " + c.Why + "; for " + u.Gives + ", an admin runs once: " + u.Command + "; then " + u.Then
		}
		rep.Skip(StepContainer, msg, nil)
		return c
	}
	if c.CLI == "" {
		if !install {
			rep.Info(StepContainer, "the devcontainer CLI "+DevcontainerCLIVersion+" will be installed into "+cliDir(o.Home), nil)
			return c
		}
		if err := installCLI(ctx, o, rep); err != nil {
			c.Why, c.Fix = "the devcontainer CLI couldn't be installed: "+err.Error(), "agentyard setup again"
			rep.Warn(StepContainer, "dev containers: "+c.Why, nil)
			return c
		}
		c.Why, c.Fix = "", ""
		c.Node, c.CLI = findCLI(o)
	}
	how := "as root in its own Linux VM"
	switch {
	case c.Rootless:
		how = "rootless, as " + o.Username
	case o.GOOS == "linux":
		how = "as root on this machine: a container escape would be root here"
	}
	if o.GOOS == "linux" && c.Kind == "docker" && c.Rootless {
		if c.AgentUID <= 0 {
			rep.Warn(StepContainer, "dev containers: rootless Docker "+c.Version+", but agentyard couldn't find which uid the agent is on this machine (its daemon's uid_map)", nil)
			return c
		}
		rep.Warn(StepContainer, fmt.Sprintf("dev containers: rootless Docker %s, with a difference: the agent is uid %d on this machine, so agentyard shares its folders with it through ACLs, and what it creates shows as owned by %d until it stops (rootless Podman or the kvm group avoid this)", c.Version, c.AgentUID, c.AgentUID), map[string]any{"engine": c.Engine, "rootless": true, "agent_uid": c.AgentUID})
		return c
	}
	rep.OK(StepContainer, fmt.Sprintf("dev containers: %s %s (%s), devcontainer CLI %s", c.Kind, c.Version, how, DevcontainerCLIVersion), map[string]any{"engine": c.Engine, "rootless": c.Rootless})
	return c
}

// installCLI unpacks the pinned CLI tarball, and Node's binary when the
// machine has no node new enough.
func installCLI(ctx context.Context, o Options, rep *progress.Reporter) error {
	rep.Start(StepContainer, "installing the devcontainer CLI "+DevcontainerCLIVersion+" (pinned, "+mb(cliAsset.Size)+"), as you, into "+cliDir(o.Home), nil)
	file, err := fetch(ctx, o.HTTP, cliAsset, Dir(o.Home), rep.Bytes(StepContainer, "downloading the devcontainer CLI "+DevcontainerCLIVersion, cliAsset.Size, nil))
	if err != nil {
		return err
	}
	defer os.Remove(file)
	if err := untarGz(file, cliDir(o.Home), 1); err != nil { // package/…
		return err
	}
	if _, err := os.Stat(cliScript(o.Home)); err != nil {
		return errors.New("the CLI tarball has no devcontainer.js")
	}
	if findNode(ctx, o) != "" {
		return nil
	}
	a, ok := nodeAssets[o.platform()]
	if !ok {
		return fmt.Errorf("no Node.js for %s", o.platform())
	}
	rep.Start(StepContainer, "this machine's Node.js is missing or older than 22.12: fetching Node "+NodeVersion+" for the CLI ("+mb(a.Size)+", only its node binary is kept)", nil)
	nf, err := fetch(ctx, o.HTTP, a, Dir(o.Home), rep.Bytes(StepContainer, "downloading Node.js "+NodeVersion, a.Size, nil))
	if err != nil {
		return err
	}
	defer os.Remove(nf)
	if err := untarGzWith(nf, nodeDir(o.Home), func(name string) string {
		if strings.HasSuffix(name, "/bin/node") && strings.Count(name, "/") == 2 {
			return "node"
		}
		return ""
	}); err != nil {
		return err
	}
	if !nodeOK(ctx, o, filepath.Join(nodeDir(o.Home), "node")) {
		return errors.New("the fetched node doesn't run")
	}
	return nil
}

func contains(list []string, s string) bool {
	return slices.Contains(list, s)
}
