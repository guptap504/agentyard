package spec

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	toollayer "github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/sys"
)

// ErrNoGVisor: the spec asks for gVisor, and this machine can't run it.
var ErrNoGVisor = errors.New("isolation: gvisor can't run here")

// GVisorEnv is this machine's gVisor (runsc), as a plan needs it.
type GVisorEnv struct {
	Runsc string // the runsc binary setup installed: what starts a sandbox is Bin
	Root  string // runsc's state dir (--root), per agentyard home
	Arch  string // the image architecture to pull (amd64, arm64)
	// Why says why gVisor can't run here; "" when it can.
	Why string
}

// GVisorTool is gVisor's name where versions are looked after
// (internal/versions).
const GVisorTool = "gvisor"

// Bin is the runsc that new sandboxes start with: the version in use, in
// the folder beside setup's.
func (g *GVisorEnv) Bin() string {
	if v := harness.InUse(GVisorTool, ""); v != "" {
		if p := filepath.Join(filepath.Dir(filepath.Dir(g.Runsc)), v, "runsc"); isFile(p) {
			return p
		}
		if p := g.Last(); isFile(p) {
			return p
		}
	}
	return g.Runsc
}

// Last is the runsc that started the last sandbox here ("": none did). It's
// used when the version in use isn't there and can't be had.
func (g *GVisorEnv) Last() string {
	b, _ := os.ReadFile(g.lastFile())
	return string(b)
}

func (g *GVisorEnv) lastFile() string { return filepath.Join(filepath.Dir(g.Root), "last") }

// BinOf is the runsc for sandbox name: while it runs, the one that started
// it, whatever version is in use since. Versions needn't understand each
// other's sandboxes this way.
func (g *GVisorEnv) BinOf(name string) string {
	b, err := os.ReadFile(g.startedFile(name))
	if err != nil {
		return g.Bin()
	}
	pid, bin, _ := strings.Cut(string(b), " ")
	exe, err := os.Readlink("/proc/" + pid + "/exe")
	if dir := filepath.Dir(bin); err != nil || !isFile(bin) || !strings.HasPrefix(exe, dir+"/") {
		return g.Bin() // it ended: the number may be another program's now
	}
	return bin
}

// Started notes that bin started sandbox name, whose process is pid.
func (g *GVisorEnv) Started(name, bin string, pid int) error {
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real // as /proc has it
	}
	f := g.startedFile(name)
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	if g.Last() != bin {
		if err := sys.WriteAtomic(g.lastFile(), []byte(bin), 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(f, fmt.Appendf(nil, "%d %s", pid, bin), 0o600)
}

// StartedAt is when sandbox name was last started here, if that was noted.
func (g *GVisorEnv) StartedAt(name string) (time.Time, bool) {
	fi, err := os.Stat(g.startedFile(name))
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

func (g *GVisorEnv) startedFile(name string) string {
	return filepath.Join(filepath.Dir(g.Root), "started", name)
}

// VersionOf is the version of gVisor that sandbox name runs under, or would
// ("": it runs since before agentyard noted it).
func (g *GVisorEnv) VersionOf(name string) string {
	if !isFile(g.startedFile(name)) && isFile(filepath.Join(g.Root, name+"_sandbox:"+name+".state")) {
		return ""
	}
	return filepath.Base(filepath.Dir(g.BinOf(name)))
}

func isFile(p string) bool { fi, err := os.Stat(p); return err == nil && fi.Mode().IsRegular() }

// GVisorDir holds a gVisor sandbox's bundle (config.json) and relay.json,
// by sandbox name: in the agentyard home, out of the agent's reach.
func GVisorDir(home, sandbox string) string { return filepath.Join(home, "sandboxes", sandbox) }

// GVisorRootfs is a template's root filesystem: a plain folder, shared
// read-only by every sandbox of that template (each writes to its own
// overlay).
func GVisorRootfs(home, hash string) string { return filepath.Join(home, "templates", hash+".rootfs") }

// RunscGlobal is runsc, for sandbox name ("": a new one), with its global
// flags for this home: rootless, with its state in the home. A rootless
// sandbox gets no cgroup of its own: since 20261221 runsc fails to start
// where it can't make one, unless it's told not to.
func RunscGlobal(g *GVisorEnv, name string) []string {
	return []string{g.BinOf(name), "--root", g.Root, "--rootless", "--ignore-cgroups"}
}

// GVisorExec runs argv in the agent's sandbox, interactively (its Rex
// windows; runsc gives the process the window's terminal). No argv: a
// login shell.
func GVisorExec(g *GVisorEnv, name, tz, workdir string, argv []string) []string {
	if workdir == "" {
		workdir = "/workspace"
	}
	out := append(append(RunscGlobal(g, name), "exec", "--cwd", workdir), guestEnv("--env", tz)...)
	if len(argv) == 0 {
		out = append(out, "--env", ReportDir, name)
		return sandboxWindow(append(out, LoginShell...))
	}
	return sandboxWindow(append(append(out, name), argv...))
}

// gvisorUnsupported says what a gVisor sandbox can't do yet, "" if it can
// run s.
func gvisorUnsupported(s *Spec) string {
	switch {
	case !runs(s, IsolationGVisor):
		return s.Harness + " doesn't run in a gVisor sandbox yet; one runs " + runsUnder(IsolationGVisor)
	case s.RexInVM():
		return "rex: vm puts a Rex server in a VM; use rex: host"
	case s.Worker() || s.Lifecycle == "ephemeral":
		return "ephemeral workers (a fresh clone per task) need a microVM"
	}
	return ""
}

// GVisorNote is what a gVisor agent doesn't get that a VM does.
const GVisorNote = "cpus and memory aren't enforced (a rootless sandbox gets no cgroup of its own)"

// PlanGVisor lays out the spawn of an agent in a rootless gVisor sandbox
// (P16): a template rootfs folder pulled and built without docker, an OCI
// bundle from the spec, no network of its own, and the same relay, swap
// proxy and tool layers as a dev container.
func PlanGVisor(s *Spec, env Env) (*Plan, error) {
	g := env.GVisor
	if g == nil || g.Runsc == "" {
		return nil, fmt.Errorf("%w: gVisor isn't installed (agentyard setup installs it on Linux)", ErrNoGVisor)
	}
	a, err := s.Adapter()
	if err != nil {
		return nil, err
	}
	if why := gvisorUnsupported(s); why != "" {
		return nil, fmt.Errorf("isolation: gvisor: %s", why)
	}
	hash := s.TemplateHash()
	rootfs := GVisorRootfs(env.Dir, hash)
	state := s.StateDir(env.Dir)
	workdir := s.Workdir()
	guestDir := env.GuestDir
	if guestDir == "" {
		guestDir = filepath.Join(env.Dir, "guest")
	}
	name := s.VMName()
	dir := GVisorDir(env.Dir, name)
	p := &Plan{Address: s.Address(), Isolation: IsolationGVisor}

	// 1. Template: the image pulled into a folder, then the same init.sh
	// as a VM template, in a sandbox with the host's network, on an
	// overlay (only there can apt and dpkg chown to other users), copied
	// out into the template folder.
	buildDir := filepath.Join(env.Dir, "templates", "build", hash+"-gvisor")
	initSh, err := s.InitScript()
	if err != nil {
		return nil, err
	}
	build := []string{"gvisor", "run", "--net", "host", "-v", buildDir + ":/agentyard-build:ro", "-v", rootfs + ".new:/out"}
	build = append(build, rootfs+".base", "--", "sh", "-c", "sh /agentyard-build/init.sh && sh /agentyard-build/export.sh")
	p.Template = TemplatePlan{
		Hash: hash, Image: rootfs,
		Path:     filepath.Join(env.Dir, "templates", hash+".gvisor"),
		Inputs:   s.TemplateInputs(),
		BuildDir: buildDir,
		Files: []RenderedFile{
			{Path: filepath.Join(buildDir, "init.sh"), Purpose: initPurpose(s), Content: initSh},
			{Path: filepath.Join(buildDir, "export.sh"), Purpose: "copies the built root filesystem out of the build sandbox's overlay", Content: gvisorExport},
		},
		Build: []Cmd{
			{Argv: []string{"gvisor", "pull", s.Toolchain.Image, rootfs + ".base"}},
			{Argv: build},
			{Argv: []string{"gvisor", "commit", rootfs + ".new", rootfs, rootfs + ".base"}},
		},
	}
	tools, err := s.ToolLayers()
	if err != nil {
		return nil, err
	}
	if p.Runs, err = s.runsLayer(env, tools); err != nil {
		return nil, err
	}

	// 2. The harness's config. Credentials: placeholders, swapped in by
	// the daemon's proxy.
	hc, err := a.Configure(s.harnessInput(env, IsolationGVisor, "a gVisor sandbox"))
	if err != nil {
		return nil, err
	}
	p.applyConfig(s, env.Dir, hc)
	p.Warnings = append(p.Warnings, s.notRemoved(a.Info().Label, hc.Egress)...)
	subs := s.subNeeds(env, IsolationGVisor, "a gVisor sandbox", p)
	tools = withTools(tools, subs.tools)
	p.Template.Layers = gvisorLayerPlans(env.Dir, rootfs, tools)

	// 3. The sandbox: config.json (the OCI bundle) and relay.json.
	ws := s.Path
	if s.Kind != KindProject {
		ws = filepath.Join(dir, "workspace") // it has no folder of its own
	}
	binds := append([][3]string{{ws, "/workspace", ""}}, sandboxBinds(s, env, state, guestDir, tools)...)
	var shown []string
	for _, b := range binds {
		m := b[0] + ":" + b[1]
		if b[2] == "ro" {
			m += ":ro"
		}
		shown = append(shown, m)
	}
	cenv := sandboxEnv(s, env, tools, name, hc)
	// Only this user's uid is mapped, so the agent is the sandbox's root
	// (a non-root uid couldn't write /workspace); a harness's skip mode
	// may allow root when it knows it's sandboxed (IS_SANDBOX says so to one that looks).
	cenv["USER"], cenv["HOME"], cenv["IS_SANDBOX"] = "root", "/root", "1"
	if cenv["PATH"] == "" {
		cenv["PATH"] = toollayer.BasePath
	}
	relay := sandboxRelay(s, env, name, hc)
	relay.Allow = dedupe(append(relay.Allow, subs.egress...))
	labels := map[string]string{LabelAgent: s.Name, LabelTemplate: hash}
	bundle := Bundle{Rootfs: rootfs, Args: []string{"sleep", "infinity"}, Env: cenv, Cwd: workdir, Hostname: name, Binds: binds, Annotations: labels}
	pre, err := bundle.JSON()
	if err != nil {
		return nil, err
	}
	relayJSON, err := harness.IndentJSON(relay)
	if err != nil {
		return nil, err
	}
	// agentyard.create hashes everything the sandbox is made with.
	labels[LabelCreate] = argvHash([]string{pre, relayJSON})
	bundle.Annotations = map[string]string{LabelHome: HomeID(env.Dir)}
	maps.Copy(bundle.Annotations, labels)
	cfg, err := bundle.JSON()
	if err != nil {
		return nil, err
	}
	p.Container = &ContainerPlan{
		Engine: g.BinOf(name), Dir: dir, EnvFile: filepath.Join(state, "env"), Mounts: shown, Relay: relay, Note: GVisorNote,
		Files: []RenderedFile{
			{Path: filepath.Join(dir, "config.json"), Purpose: "the gVisor sandbox, from the spec: rootfs, mounts, env, labels (no network: runsc --network=none)", Content: cfg},
			{Path: filepath.Join(dir, "relay.json"), Purpose: "what the daemon's end of the relay connects: the agent socket, the egress allowlist, the ports", Content: relayJSON},
		},
	}
	p.Instance = InstancePlan{
		Name: name, Labels: labels,
		Start: Cmd{Argv: []string{"gvisor", "start", name}},
		Recreate: []Cmd{
			{Argv: []string{"gvisor", "delete", name}},
			{Argv: []string{"gvisor", "create", dir}},
			{Argv: []string{"gvisor", "start", name}},
		},
	}

	// 4. The harness's config, as in a VM (p.Render): the state dir is
	// /state. 5. Rex: the agent window runs the harness in the sandbox.
	sandboxRex(s, p, hc, cenv, func(argv []string) []string { return GVisorExec(g, name, env.TZ, workdir, argv) })
	return p, nil
}

// gvisorExport copies the build sandbox's root (its overlay on the
// pulled image) into /out, the new template folder, without owners: the
// host folder is this user's, and in a rootless sandbox every file is
// root's anyway.
const gvisorExport = `set -eu
find /out -mindepth 1 -delete
for d in /*; do
  case "$d" in /proc|/sys|/dev|/tmp|/out|/agentyard-build) continue ;; esac
  cp -a --no-preserve=ownership "$d" /out/
done
mkdir -p /out/proc /out/sys /out/dev /out/tmp
chmod 1777 /out/tmp
rm -f /out/etc/resolv.conf
echo "== template rootfs: $(du -sh /out | cut -f1)"
`

// gvisorLayerPlans plans the fills of ls in sandboxes of the template's
// rootfs, into the same folders as a VM's or a dev container's.
func gvisorLayerPlans(home, rootfs string, ls []toollayer.Layer) []LayerPlan {
	dir := filepath.Join(home, toollayer.Dir)
	byRef := map[string]toollayer.Layer{}
	for _, l := range ls {
		byRef[l.Ref()] = l
	}
	out := make([]LayerPlan, 0, len(ls))
	for _, l := range ls {
		var needs []string
		for _, n := range l.Needs {
			needs = append(needs, byRef[n].PathDirs()...)
		}
		staging := filepath.Join(dir, ".fill-"+l.Key())
		run := []string{"gvisor", "run", "--net", "host", "-v", staging + ":/out"}
		if !l.Fixed {
			run = append(run, "-v", dir+":"+toollayer.Mount+":ro")
		}
		run = append(run, rootfs, "--", "sh", "-c", toollayer.FillScript(l, "/out", needs))
		out = append(out, LayerPlan{Layer: l, Key: l.Key(), Path: filepath.Join(dir, l.Key()), Staging: staging, Cmds: []Cmd{{Argv: run}}})
	}
	return out
}

// Bundle is an OCI runtime bundle's config.json for rootless runsc: the
// process runs as the sandbox's root (only this user is mapped), with
// the default mounts and binds (host, guest, "ro" or "").
type Bundle struct {
	Rootfs      string
	Args        []string
	Env         map[string]string
	Cwd         string
	Hostname    string
	Binds       [][3]string
	Annotations map[string]string
	Terminal    bool
	// HostNet leaves out the network namespace: runsc --network=host
	// needs the caller's (in one of its own, the sandbox has only lo).
	HostNet bool
}

type ociMount struct {
	Destination string   `json:"destination"`
	Type        string   `json:"type"`
	Source      string   `json:"source"`
	Options     []string `json:"options,omitempty"`
}

// JSON renders config.json.
func (b Bundle) JSON() (string, error) {
	mounts := []ociMount{
		{"/proc", "proc", "proc", nil},
		{"/dev", "tmpfs", "tmpfs", []string{"nosuid", "strictatime", "mode=755", "size=65536k"}},
		{"/dev/pts", "devpts", "devpts", []string{"nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620"}},
		{"/dev/shm", "tmpfs", "shm", []string{"nosuid", "noexec", "nodev", "mode=1777", "size=65536k"}},
		{"/sys", "sysfs", "sysfs", []string{"nosuid", "noexec", "nodev", "ro"}},
		{"/tmp", "tmpfs", "tmpfs", []string{"nosuid", "nodev", "mode=1777"}},
	}
	for _, bd := range b.Binds {
		mode := "rw"
		if bd[2] == "ro" {
			mode = "ro"
		}
		mounts = append(mounts, ociMount{bd[1], "bind", bd[0], []string{"rbind", mode}})
	}
	env := make([]string, 0, len(b.Env)+2)
	for k, v := range b.Env {
		env = append(env, k+"="+v)
	}
	if b.Env["TERM"] == "" {
		env = append(env, "TERM=xterm-256color")
	}
	if b.Env["LANG"] == "" {
		env = append(env, "LANG=C.UTF-8")
	}
	sort.Strings(env)
	caps := []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_FSETID", "CAP_KILL", "CAP_SETGID", "CAP_SETUID",
		"CAP_SETPCAP", "CAP_NET_BIND_SERVICE", "CAP_SYS_CHROOT", "CAP_AUDIT_WRITE"}
	var ns []map[string]string
	for _, t := range []string{"pid", "network", "ipc", "uts", "mount"} {
		if t == "network" && b.HostNet {
			continue
		}
		ns = append(ns, map[string]string{"type": t})
	}
	cwd := b.Cwd
	if cwd == "" {
		cwd = "/"
	}
	host := b.Hostname
	if host == "" {
		host = "sandbox"
	}
	cfg := map[string]any{
		"ociVersion": "1.0.0",
		"process": map[string]any{
			"terminal": b.Terminal,
			"user":     map[string]int{"uid": 0, "gid": 0},
			"args":     b.Args,
			"env":      env,
			"cwd":      cwd,
			"capabilities": map[string][]string{
				"bounding": caps, "effective": caps, "permitted": caps,
			},
			"rlimits":         []map[string]any{{"type": "RLIMIT_NOFILE", "hard": 65536, "soft": 65536}},
			"noNewPrivileges": true,
		},
		"root":        map[string]any{"path": b.Rootfs, "readonly": false},
		"hostname":    host,
		"mounts":      mounts,
		"annotations": b.Annotations,
		"linux":       map[string]any{"namespaces": ns},
	}
	return harness.IndentJSON(cfg)
}

// GVisorCreate is a plan's create step, for the driver: the bundle dir.
func GVisorCreate(argv []string) (dir string, ok bool) {
	if len(argv) == 3 && argv[0] == "gvisor" && argv[1] == "create" {
		return argv[2], true
	}
	return "", false
}

// GVisorRun is a parsed `gvisor run` step (a template build or a layer
// fill): [--net host|none] [-v host:guest[:ro]]... [-e K=V]... ROOTFS --
// ARGV... The sandbox writes to an overlay; only its binds reach the
// host.
type GVisorRun struct {
	Net    string
	Binds  [][3]string
	Env    map[string]string
	Rootfs string
	Argv   []string
}

// ParseGVisorRun parses argv (from "run").
func ParseGVisorRun(argv []string) (GVisorRun, error) {
	r := GVisorRun{Net: "none", Env: map[string]string{}}
	i := 0
	for ; i < len(argv); i++ {
		switch a := argv[i]; a {
		case "--net", "-v", "-e":
			if i+1 >= len(argv) {
				return r, fmt.Errorf("gvisor run: %s needs a value", a)
			}
			i++
			v := argv[i]
			switch a {
			case "--net":
				r.Net = v
			case "-v":
				parts := strings.SplitN(v, ":", 3)
				if len(parts) < 2 {
					return r, fmt.Errorf("gvisor run: -v %s isn't host:guest[:ro]", v)
				}
				ro := ""
				if len(parts) == 3 && parts[2] == "ro" {
					ro = "ro"
				}
				r.Binds = append(r.Binds, [3]string{parts[0], parts[1], ro})
			case "-e":
				k, val, _ := strings.Cut(v, "=")
				r.Env[k] = val
			}
		default:
			if r.Rootfs == "" {
				r.Rootfs = a
				continue
			}
			if a == "--" {
				r.Argv = argv[i+1:]
				i = len(argv)
				continue
			}
			return r, fmt.Errorf("gvisor run: unexpected %q", a)
		}
	}
	if r.Rootfs == "" || len(r.Argv) == 0 {
		return r, errors.New("gvisor run: needs ROOTFS -- ARGV")
	}
	return r, nil
}
