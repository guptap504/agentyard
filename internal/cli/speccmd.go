package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/guptap504/agentyard/internal/setup"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/plaintext"
	"github.com/guptap504/agentyard/internal/spec"
)

// specOutput is `agentyard spec --json`.
type specOutput struct {
	Spec     *spec.Spec   `json:"spec"`
	Template templateInfo `json:"template"`
	Plan     *spec.Plan   `json:"plan"`
	PlanNote *string      `json:"plan_note"` // why there's no plan, if there isn't
}

type templateInfo struct {
	Hash   string              `json:"hash"`
	Path   string              `json:"path"`
	Inputs spec.TemplateInputs `json:"inputs"`
}

// runSpec is `agentyard spec <project>`: the resolved spec, the template
// hash and what a spawn would run.
func runSpec(args []string, env Env) error {
	fs := newFlagSet("spec", "spec <project> [--json]", env)
	asJSON := fs.Bool("json", false, "print one JSON object")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("spec takes one agent name or address, e.g. agentyard spec backend")
	}
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	s, err := spec.Resolve(m, pos[0])
	if err != nil {
		return err
	}
	// With a daemon to say what you allowed: what its repo spec asks for
	// beyond that, which this shows as written.
	if env.Dial != nil {
		src, _ := env.Dial(context.Background(), env.dir())
		if ra, ok := src.(repoAsker); ok {
			r, _ := ra.RepoSpec(context.Background(), s.Address())
			for _, c := range r.Asks() {
				s.Held = append(s.Held, c.Short())
			}
		}
	}
	out := specOutput{
		Spec:     s,
		Template: templateInfo{Hash: s.TemplateHash(), Path: s.TemplatePath(env.dir()), Inputs: s.TemplateInputs()},
	}
	if p, err := spec.PlanSpawn(s, specPlanEnv(env, s)); err != nil {
		note := err.Error()
		out.PlanNote = &note
	} else {
		out.Plan = p
	}
	if *asJSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	writeSpecText(env.Stdout, out, env.UserHome)
	return nil
}

// specPlanEnv is what `agentyard spec` (and the app's agent settings)
// plan s's start with: the daemon's last projected logins, read from the
// agentyard home, and this machine's isolation.
func specPlanEnv(env Env, s *spec.Spec) spec.Env {
	penv := spec.Env{Dir: env.dir(), TZ: env.TZ, HasConversation: spec.HasConversation(s.StateDir(env.dir()), s.Workdir()),
		HostLogin: creds.ProjectedFresh(env.dir(), time.Now()), HostMeta: creds.ProjectedMeta(env.dir()),
		HostLogins: creds.OwnLogins(env.Getenv, runtime.GOOS, env.UserHome)}
	hostIsolation(env, &penv)
	return penv
}

// specWarnings are s's warnings and its plan's (what its harness says
// about this start), as `agentyard spec` lists them.
func specWarnings(env Env, s *spec.Spec) []string {
	out := slices.Clone(s.Warnings)
	if p, err := spec.PlanSpawn(s, specPlanEnv(env, s)); err == nil {
		out = append(out, p.Warnings...)
	}
	return out
}

func writeSpecText(w io.Writer, o specOutput, home string) {
	s := o.Spec
	short := func(p string) string { return config.AbbrevPath(p, home) }
	where := "local"
	if !s.Local() {
		where = "host " + s.Host
	}
	fmt.Fprintf(w, "%s  (%s, %s)\n", s.Address(), s.Kind, where)
	if s.Path != "" {
		fmt.Fprintf(w, "  path       %s\n", short(s.Path))
	}
	if s.SpecFile != "" {
		fmt.Fprintf(w, "  spec file  %s\n", s.SpecFile)
	} else if s.Kind == spec.KindProject && s.Local() {
		fmt.Fprintf(w, "  spec file  none (%s not found)\n", config.SpecFileName)
	}

	kv := &kvWriter{w: w, s: s}
	fmt.Fprintln(w, "\nagent")
	kv.line("harness", s.Harness)
	kv.line("model", or(s.Model, "(the harness's default)"))
	kv.line("description", s.Description)
	perm := s.Permissions.Mode
	if perm == config.PermAllow {
		perm = "allow " + strings.Join(s.Permissions.Allow, ", ")
	}
	if h, ok := harness.Get(s.Harness); ok {
		if what := h.Info().Permissions.Of(s.Permissions.Mode); what != "" {
			perm += " (" + what + ")"
		}
	}
	kv.line("permissions", perm)
	kv.line("session", s.Session)
	if s.Kind == spec.KindProject {
		kv.line("land", s.Land)
	}
	kv.line("instructions", firstLine(s.Instructions))
	var mcp []string
	for _, srv := range s.MCP {
		if srv.URL != "" {
			mcp = append(mcp, srv.Name+" ("+srv.URL+")")
		} else {
			mcp = append(mcp, srv.Name+" ("+spec.ShellJoin(srv.Command)+")")
		}
	}
	kv.entries("mcp", mcp, "; ")
	kv.line("lifecycle", s.Lifecycle)
	kv.line("idle_timeout", s.IdleTimeout.String())
	if len(s.Subs) > 0 {
		kv.line("subagent_idle_timeout", s.SubIdle.String())
		up := "no limit"
		if s.SubsUp > 0 {
			up = fmt.Sprint(s.SubsUp)
		}
		kv.line("max_running_subagents", up)
	}
	if s.Instances > 1 {
		kv.line("instances", fmt.Sprint(s.Instances))
	}
	if s.Check != "" {
		kv.line("check", s.Check)
	}
	if s.Starts() {
		kv.line("shell_start", firstLine(s.ShellStart))
	}
	kv.line("inbound", s.Inbound)
	kv.line("approval_required", fmt.Sprint(s.Approval))
	auth := "reuse the host's " + s.Harness + " login"
	switch {
	case s.Auth.Mode == spec.AuthAPIKey:
		auth = "api_key " + s.Auth.APIKey.String()
	case s.Auth.Mode == spec.AuthLogin:
		auth = "login: log in once in the agent's window; the login is kept in its state dir"
	}
	if p := o.Plan; p != nil && p.AuthNote != "" {
		auth = p.AuthMode + " (" + p.AuthNote + ")"
	}
	kv.line("auth", auth)
	kv.plain("peers", strings.Join(s.Peers, ", "))
	if s.Kind == spec.KindProject {
		kv.line("reads", strings.Join(s.Reads, ", "))
		if len(s.Mounts) > 0 {
			var ms []string
			for _, m := range s.Mounts {
				d := m.At + " ← " + config.AbbrevPath(m.Path, home)
				if m.Writable {
					d += " (writable)"
				}
				ms = append(ms, d)
			}
			kv.line("folders", strings.Join(ms, ", "))
		}
		if s.SSH.On() {
			kv.line("ssh", fmt.Sprintf("%d of your SSH keys, for %s (through agentyard; the keys stay on this machine)", len(s.SSH.Keys), strings.Join(s.SSH.Hosts, ", ")))
		}
	}

	fmt.Fprintf(w, "\ntoolchain  template %s\n", o.Template.Hash)
	kv.line("image", s.Toolchain.Image)
	kv.entries("init", s.Toolchain.Init, "; ")
	kv.line("mcp_packages", strings.Join(s.Toolchain.MCPPackages, ", "))
	if s.Toolchain.Node != "" {
		kv.line("node", "the "+s.Toolchain.NodeLayer+" layer joins the agent: "+s.Toolchain.Node)
	}
	kv.line("harness_version", s.Toolchain.HarnessVersion)
	if tools, err := s.ToolLayers(); err == nil && len(tools) > 0 {
		var ts []string
		for _, l := range tools {
			ts = append(ts, l.Title)
		}
		kv.line("layers", strings.Join(ts, ", ")+"  (shared, read-only at "+layer.Mount+"; not in the template)")
	} else if err != nil {
		kv.line("layers", "✗ "+err.Error())
	}

	fmt.Fprintln(w, "\nresources  (create-time; a change recreates the instance, not the template)")
	kv.line("cpus", intOr(s.Resources.CPUs, "(smolvm's default)"))
	kv.line("memory", intOr(s.Resources.Memory, "(smolvm's default)"))

	fmt.Fprintln(w, "\naccess")
	kv.entries("egress", s.Egress, ", ")
	if len(s.EgressRemove) > 0 {
		kv.line("egress_remove", strings.Join(s.EgressRemove, ", "))
	}
	var ports []string
	for _, p := range s.Ports {
		ports = append(ports, p.String())
	}
	kv.entries("ports", ports, ", ")
	var wins []string
	for _, win := range s.Windows {
		cmd := "(shell)"
		if len(win.Command) > 0 {
			cmd = spec.ShellJoin(win.Command)
		}
		where := ""
		if win.Host {
			where = " (on the Mac)"
		}
		wins = append(wins, win.Name+": "+cmd+where)
	}
	kv.line("windows", strings.Join(wins, "; "))
	kv.line("rex", s.Rex)
	kv.line("tabs", s.Tabs)

	warns := slices.Clone(s.Warnings)
	for _, h := range s.Held {
		warns = append(warns, "waits for you to allow it (agentyard approve "+s.Address()+"): "+plaintext.Visible(h))
	}
	if o.Plan != nil {
		warns = append(slices.Clip(warns), o.Plan.Warnings...)
	}
	if len(warns) > 0 {
		fmt.Fprintln(w, "\nwarnings")
		for _, wn := range warns {
			fmt.Fprintf(w, "  %s\n", wn)
		}
	}

	fmt.Fprintln(w, "\nspawn plan (what starting this agent from stopped would run)")
	p := o.Plan
	if p == nil {
		fmt.Fprintf(w, "  it can't start here: %s\n", *o.PlanNote)
		return
	}
	if p.Template.Path == "" && p.Instance.Start.Argv == nil && len(p.Instance.Recreate) == 0 {
		// No sandbox: nothing to build or create.
		fmt.Fprintln(w, "1. template: none (no sandbox: the harness runs on this machine, as you)")
		fmt.Fprintln(w, "2. instance: none")
	} else {
		writeSandboxPlan(w, p, short)
	}
	writeHostPlan(w, p, short)
}

// writeSandboxPlan is the plan's template and instance steps.
func writeSandboxPlan(w io.Writer, p *spec.Plan, short func(string) string) {
	fmt.Fprintf(w, "1. template %s\n", short(p.Template.Path))
	fmt.Fprintln(w, "   if it doesn't exist, build it (a few minutes; the message waits, the sender sees building):")
	for _, f := range p.Template.Files {
		fmt.Fprintf(w, "     write %s  (%s)\n", short(f.Path), f.Purpose)
	}
	for _, c := range p.Template.Build {
		writeCmd(w, c.Argv)
	}
	for _, l := range p.Template.Layers {
		fmt.Fprintf(w, "   layer %s  %s\n", l.Title, short(l.Path))
		fmt.Fprintf(w, "   if it doesn't exist, fill it once (seconds plus the download from %s; shared, read-only at %s):\n", strings.Join(l.Hosts, ", "), l.Guest())
		for _, c := range l.Cmds {
			argv := c.Argv
			if i := slices.Index(argv, "-c"); i > 0 && len(argv) == i+2 {
				argv = append(append([]string{}, argv[:i+1]...), "<install, then copy to /out and compare file by file>")
			}
			writeCmd(w, argv)
		}
		fmt.Fprintln(w, "     the install:")
		for line := range strings.SplitSeq(l.Fill, "\n") {
			fmt.Fprintf(w, "       %s\n", line)
		}
	}
	fmt.Fprintf(w, "2. instance %s\n", p.Instance.Name)
	var labels []string
	for _, k := range []string{spec.LabelAgent, spec.LabelTemplate, spec.LabelCreate} {
		labels = append(labels, k+"="+p.Instance.Labels[k])
	}
	fmt.Fprintf(w, "   if it exists with labels %s:\n", strings.Join(labels, ", "))
	writeCmd(w, p.Instance.Start.Argv)
	fmt.Fprintln(w, "   otherwise (recreate from the template; delete only if it exists):")
	for _, c := range p.Instance.Recreate {
		writeCmd(w, c.Argv)
	}
}

// writeHostPlan is the plan's steps on the host: render, credentials,
// Rex and the start.
func writeHostPlan(w io.Writer, p *spec.Plan, short func(string) string) {
	fmt.Fprintln(w, "3. render on the host, before the harness starts:")
	for _, f := range p.Render {
		fmt.Fprintf(w, "     %s  (%s)\n", short(f.Path), f.Purpose)
	}
	fmt.Fprintln(w, "4. credentials (references only; agentyard reads the value on the host at spawn):")
	for _, c := range p.Credentials {
		fmt.Fprintf(w, "     %s for %s\n", c.Env, strings.Join(c.Hosts, ", "))
		fmt.Fprintf(w, "       from   %s\n", c.Source)
		fmt.Fprintf(w, "       file   %s (0600, host only)\n", short(c.File))
		fmt.Fprintf(w, "       in VM  %s\n", c.InVM)
		if c.Extra {
			fmt.Fprintln(w, "       extra  its model doesn't need this one: a start that can't have it goes on without it")
		}
		for _, h := range c.Hosts {
			if ps := c.Paths[h]; len(ps) > 0 {
				fmt.Fprintf(w, "       paths  %s: %s only\n", h, strings.Join(ps, ", "))
			}
		}
		if c.Warn != "" {
			fmt.Fprintf(w, "       WARN   %s\n", c.Warn)
		}
	}
	fmt.Fprintf(w, "5. rex: window %s in session %s\n", p.Rex.Window, p.Rex.Session)
	fmt.Fprintf(w, "   if session %s doesn't exist:\n", p.Rex.Session)
	writeCmd(w, p.Rex.NewSession.Argv)
	fmt.Fprintln(w, "   otherwise:")
	writeCmd(w, p.Rex.NewWindow.Argv)
	if p.Rex.Note != "" {
		fmt.Fprintf(w, "   (%s)\n", p.Rex.Note)
	}
	fmt.Fprintln(w, "6. starting until SessionStart; then the input box must read empty within 5 s, or the agent is blocked")
}

// kvWriter prints aligned "key  value  (source)" lines.
type kvWriter struct {
	w io.Writer
	s *spec.Spec
}

func (k *kvWriter) line(key, value string) {
	src := ""
	if from, ok := k.s.Sources[key]; ok {
		src = "  [" + string(from) + "]"
	}
	value = strings.Join(strings.Fields(value), " ") // one line, whatever the YAML held
	fmt.Fprintf(k.w, "  %-18s %s%s\n", key, or(value, "-"), src)
}

// entries prints a unioned list with the layer of every entry
// ("github.com [defaults], proxy.golang.org [repo]").
func (k *kvWriter) entries(key string, values []string, sep string) {
	if len(values) == 0 {
		k.line(key, "")
		return
	}
	srcs := k.s.EntrySources[key]
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strings.Join(strings.Fields(v), " ")
		if i < len(srcs) {
			parts[i] += " [" + string(srcs[i]) + "]"
		}
	}
	fmt.Fprintf(k.w, "  %-18s %s\n", key, strings.Join(parts, sep))
}

func (k *kvWriter) plain(key, value string) {
	fmt.Fprintf(k.w, "  %-18s %s  [mesh]\n", key, or(value, "-"))
}

// writeCmd prints a command for copying into a shell; long ones wrap with
// one flag (and its value) per continuation line.
func writeCmd(w io.Writer, argv []string) {
	line := spec.ShellJoin(argv)
	if len(line) <= 100 {
		fmt.Fprintf(w, "     $ %s\n", line)
		return
	}
	var parts []string
	i := 0
	for i < len(argv) && !strings.HasPrefix(argv[i], "-") {
		i++
	}
	parts = append(parts, spec.ShellJoin(argv[:i]))
	for i < len(argv) {
		j := i + 1
		if argv[i] == "--" {
			j = len(argv)
		}
		for j < len(argv) && argv[j] != "--" && !strings.HasPrefix(argv[j], "-") {
			j++ // the flag's value, and any positional arguments after it
		}
		parts = append(parts, spec.ShellJoin(argv[i:j]))
		i = j
	}
	fmt.Fprintf(w, "     $ %s\n", strings.Join(parts, " \\\n         "))
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " …"
	}
	return s
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func intOr(n int, def string) string {
	if n == 0 {
		return def
	}
	return fmt.Sprint(n)
}

// hostIsolation fills a plan env for a machine with no sandbox (setup's
// manifest says so): its agents run on the host, as the user.
func hostIsolation(env Env, penv *spec.Env) {
	if m, ok := setup.Load(env.dir()); ok {
		penv.Container = container.EnvOf(m.Container)
		penv.GVisor = m.GVisor.Env()
		if m.Sandbox == setup.SandboxGVisor {
			penv.Isolation = spec.IsolationGVisor
		}
	}
	// An agent with isolation: none runs on the host on any machine.
	penv.HostExe, _ = os.Executable()
	penv.UserHome = env.UserHome
	if unisolated(env) {
		penv.Isolation = spec.IsolationNone
	}
}

// unisolated reports whether this machine's agents run without a sandbox.
func unisolated(env Env) bool {
	m, ok := setup.Load(env.dir())
	return ok && m.Sandbox == setup.SandboxNone
}
