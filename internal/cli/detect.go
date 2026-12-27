package cli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/spec"
)

// toolPlan is what toolchain detection would change in a project's
// mesh.yaml entry (PLAN.md §2.1: the template). Detected init lines go
// first in the entry, then any you wrote yourself; lines and hosts in other
// layers (mesh defaults, the repo spec) are never repeated, since list keys
// union across layers (§8 "Spec rules").
type toolPlan struct {
	Skipped    string           `json:"skipped,omitempty"` // why detection didn't run
	Proposal   detect.Proposal  `json:"proposal"`          // what the project needs, minus what other layers install
	Covered    []detect.Finding `json:"covered"`           // found, but other layers' init already installs it
	Image      string           `json:"image"`
	ImageOK    bool             `json:"image_ok"` // the commands are written for debian:trixie
	Init       []string         `json:"init"`     // the entry's init after the change
	Layers     []string         `json:"layers"`   // the entry's layers after the change
	Egress     []string         `json:"egress"`   // the entry's egress after the change
	AddInit    []string         `json:"add_init"`
	DropInit   []string         `json:"drop_init"`
	AddLayers  []string         `json:"add_layers"`
	DropLayers []string         `json:"drop_layers"`
	AddEgress  []string         `json:"add_egress"`
	DropEgress []string         `json:"drop_egress"`
	HashBefore string           `json:"template_before"`
	HashAfter  string           `json:"template_after"`
}

func (tp toolPlan) changed() bool {
	return tp.toolchainChanged() || len(tp.AddEgress)+len(tp.DropEgress) > 0
}

func (tp toolPlan) toolchainChanged() bool {
	return len(tp.AddInit)+len(tp.DropInit)+len(tp.AddLayers)+len(tp.DropLayers) > 0
}

// planToolchain runs detection on dir for the resolved spec s, whose mesh
// entry is p (its current init and egress, if any).
func planToolchain(s *spec.Spec, p *config.Project, rs *config.RepoSpec, dir string, o detect.Options) toolPlan {
	tp := toolPlan{Image: s.Toolchain.Image, HashBefore: s.TemplateHash(), HashAfter: s.TemplateHash(),
		Init: []string{}, Layers: []string{}, Egress: []string{}, AddInit: []string{}, DropInit: []string{}, AddLayers: []string{}, DropLayers: []string{},
		AddEgress: []string{}, DropEgress: []string{}, Covered: []detect.Finding{}}
	tp.ImageOK = strings.HasPrefix(s.Toolchain.Image, "debian:trixie") || strings.HasPrefix(s.Toolchain.Image, "debian:13")
	entryInit, entryEgress, entryLayers := p.Overrides.Init.V, p.Overrides.Egress.V, p.Overrides.ToolLayers.V
	tp.Init, tp.Egress, tp.Layers = append(tp.Init, entryInit...), append(tp.Egress, entryEgress...), append(tp.Layers, entryLayers...)
	if rs != nil && (rs.Layer.Init.Set || rs.Layer.Image.Set || rs.Layer.ToolLayers.Set) {
		tp.Skipped = "the repo's " + config.SpecFileName + " sets its toolchain"
		tp.Proposal = detect.Propose(nil)
		return tp
	}
	other := func(key string, values []string) []string {
		var out []string
		srcs := s.EntrySources[key]
		for i, v := range values {
			if i < len(srcs) && srcs[i] != spec.FromMesh {
				out = append(out, v)
			}
		}
		return out
	}
	otherInit, otherEgress, otherLayers := other("init", s.Toolchain.Init), other("egress", s.Egress), other("layers", s.Toolchain.Layers)
	layered := func(tool string) bool {
		return slices.ContainsFunc(otherLayers, func(r string) bool { return layerTool(r) == tool })
	}

	var keep []detect.Finding
	for _, f := range detect.ScanWith(dir, o) {
		if slices.ContainsFunc(otherInit, f.Covered) || layered(f.Tool) {
			tp.Covered = append(tp.Covered, f)
			continue
		}
		keep = append(keep, f)
	}
	tp.Proposal = detect.Propose(keep)

	// init: the detected lines (minus those other layers have), then yours.
	init := []string{}
	for _, l := range tp.Proposal.Init {
		if !slices.Contains(otherInit, l) {
			init = append(init, l)
		}
	}
	for _, l := range entryInit {
		if !detect.Owns(l) && !slices.Contains(init, l) {
			init = append(init, l)
		}
	}
	// egress: the run-time hosts not already allowed by another layer (or
	// taken out with egress_remove); the entry's other hosts stay.
	var want []string
	for _, h := range tp.Proposal.EgressNames() {
		if !slices.Contains(otherEgress, h) && !slices.Contains(s.EgressRemove, h) {
			want = append(want, h)
		}
	}
	egress := []string{}
	for _, h := range entryEgress {
		if !detect.KnownHost(h) || slices.Contains(want, h) {
			egress = append(egress, h)
		}
	}
	for _, h := range want {
		if !slices.Contains(egress, h) {
			egress = append(egress, h)
		}
	}
	// layers: the detected ones, then the entry's others (detection
	// replaces the entry's layers of the tools it installs).
	layers := append([]string{}, tp.Proposal.Layers...)
	for _, r := range entryLayers {
		if !slices.Contains(detect.LayerTools, layerTool(r)) && !slices.Contains(layers, r) {
			layers = append(layers, r)
		}
	}
	tp.Init, tp.Egress, tp.Layers = init, egress, layers
	tp.AddInit, tp.DropInit = diff(init, entryInit), diff(entryInit, init)
	tp.AddLayers, tp.DropLayers = diff(layers, entryLayers), diff(entryLayers, layers)
	tp.AddEgress, tp.DropEgress = diff(egress, entryEgress), diff(entryEgress, egress)

	after := *s
	after.Toolchain.Init = append(append([]string{}, otherInit...), init...)
	after.Toolchain.Layers = append(append([]string{}, otherLayers...), layers...)
	tp.HashAfter = after.TemplateHash()
	return tp
}

// layerTool is a layer ref's tool name.
func layerTool(ref string) string { n, _, _ := strings.Cut(ref, "@"); return strings.TrimSpace(n) }

// diff is the items of a that aren't in b, in a's order.
func diff(a, b []string) []string {
	out := []string{}
	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}
	return out
}

// entry is the change as a config.Entry, with comments that say where
// it came from.
func (tp toolPlan) entry(name, by string) config.Entry {
	e := config.Entry{Init: tp.Init, Layers: tp.Layers, Egress: tp.Egress}
	if len(tp.Proposal.Findings) > 0 && len(tp.AddInit) > 0 {
		e.InitComment = fmt.Sprintf("# toolchain detected by %s: %s\n# (agentyard detect %s re-checks it; the template build fetches from %s)",
			by, tp.Proposal.Titles(), name, strings.Join(tp.Proposal.Build, ", "))
	}
	if len(tp.Proposal.Findings) > 0 && len(tp.AddLayers) > 0 {
		e.LayersComment = fmt.Sprintf("# toolchain detected by %s: %s\n# (tool layers: filled once into layers/ beside this file, shared read-only; agentyard detect %s re-checks them)",
			by, tp.Proposal.Titles(), name)
	}
	if len(tp.AddEgress) > 0 {
		var why []string
		for _, h := range tp.Proposal.Egress {
			if slices.Contains(tp.AddEgress, h.Name) {
				why = append(why, h.Why)
			}
		}
		e.EgressComment = "# at run time: " + strings.Join(why, ", ")
	}
	return e
}

// found reports whether detection found any toolchain.
func (tp toolPlan) found() bool { return len(tp.Proposal.Findings) > 0 || len(tp.Covered) > 0 }

// write prints the plan as indented "key  value" lines (line is add's
// line printer).
func (tp toolPlan) write(line func(key, value string), name string) {
	switch {
	case tp.Skipped != "":
		line("toolchain", tp.Skipped+": detection skipped")
		return
	case !tp.found():
		line("toolchain", "none detected: the template has git, curl, ripgrep, jq, vim, make, a C compiler and python3 (add toolchain init for more)")
		return
	}
	var found []string
	for _, f := range tp.Proposal.Findings {
		t := f.Title + " (" + f.From + ")"
		if !f.Pinned {
			t += " [not pinned]"
		}
		found = append(found, t)
	}
	for _, f := range tp.Covered {
		found = append(found, f.Title+" ("+f.From+"; already installed by your other init lines)")
	}
	line("toolchain", strings.Join(found, ", "))
	for i, l := range tp.AddInit {
		key := ""
		if i == 0 {
			key = "init"
		}
		line(key, "+ "+l)
	}
	for i, l := range tp.DropInit {
		key := ""
		if i == 0 && len(tp.AddInit) == 0 {
			key = "init"
		}
		line(key, "- "+l)
	}
	for i, l := range tp.AddLayers {
		key := ""
		if i == 0 {
			key = "layers"
		}
		line(key, "+ "+l)
	}
	for i, l := range tp.DropLayers {
		key := ""
		if i == 0 && len(tp.AddLayers) == 0 {
			key = "layers"
		}
		line(key, "- "+l)
	}
	if len(tp.AddInit) > 0 && len(tp.Proposal.Build) > 0 {
		line("build", "the template build fetches from "+strings.Join(tp.Proposal.Build, ", ")+" (its network is open; only agents get an allowlist)")
	}
	if len(tp.AddLayers) > 0 {
		line("layers", "shared and read-only: each is filled once into the agentyard home's layers folder, and later agents with it start at once")
	}
	if len(tp.AddEgress) > 0 {
		var parts []string
		for _, h := range tp.Proposal.Egress {
			if slices.Contains(tp.AddEgress, h.Name) {
				parts = append(parts, h.Name+" ("+h.Why+")")
			}
		}
		line("egress", "+ "+strings.Join(parts, ", ")+": at run time")
	}
	if len(tp.DropEgress) > 0 {
		line("egress", "- "+strings.Join(tp.DropEgress, ", "))
	}
	for _, f := range tp.Proposal.Findings {
		if f.Note != "" {
			line("note", f.Note)
		}
	}
	if !tp.ImageOK && tp.changed() {
		line("note", fmt.Sprintf("these commands are for debian:trixie, and %s's image is %s", name, tp.Image))
	}
}

// runDetect is `agentyard detect <project> [--apply] [--json]`: run
// toolchain detection again and show what would change in the project's
// mesh.yaml entry; --apply writes it.
func runDetect(args []string, env Env) error {
	fs := newFlagSet("detect", "detect <project> [--python uv|pyenv|conda] [--apply] [--json]", env)
	apply := fs.Bool("apply", false, "write the change to the project's entry in mesh.yaml")
	python := fs.String("python", "", "a Python project's environment: uv, pyenv or conda (default: what its entry has, else conda for an environment.yml, else uv)")
	asJSON := fs.Bool("json", false, "print the plan as one JSON object")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("usage: agentyard detect <project> [--python uv|pyenv|conda] [--apply]")
	}
	if msg := detect.PyFlavorProblem(*python); msg != "" {
		return usagef("--%s", msg)
	}
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	if err := m.CheckAgent(pos[0]); err != nil {
		return err
	}
	at, _ := config.ParseAddress(pos[0])
	p := m.ProjectAt(at)
	if p == nil {
		return fmt.Errorf("%s is an orchestrator: it has no project folder to detect a toolchain in", pos[0])
	}
	if p.Host != "" {
		return fmt.Errorf("%s runs on %s; run this there", p.Address(), p.Host)
	}
	rs, err := config.LoadRepoSpec(p.Path, env.UserHome)
	if err != nil {
		return err
	}
	s, err := spec.Resolve(m, p.Name)
	if err != nil {
		return err
	}
	o := detect.Options{Python: *python, Releases: detect.LoadReleases(env.dir())}
	if o.Python == "" {
		o.Python = detect.PyFlavorOf(p.Overrides.ToolLayers.V) // keep the one it has
	}
	tp := planToolchain(s, p, rs, p.Path, o)
	file := config.AbbrevPath(config.MeshFile(env.dir()), env.UserHome)
	write := func() error {
		return config.SetEntryLists(config.MeshFile(env.dir()), env.UserHome, p.Name, tp.entry(p.Name, "agentyard detect"),
			tp.toolchainChanged(), len(tp.AddEgress)+len(tp.DropEgress) > 0)
	}
	if *asJSON {
		if *apply && tp.changed() {
			if err := write(); err != nil {
				return err
			}
		}
		enc := json.NewEncoder(env.Stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(struct {
			Agent   string `json:"agent"`
			Applied bool   `json:"applied"`
			toolPlan
		}{p.Name, *apply && tp.changed(), tp})
	}
	paint := painter(env)
	line := func(key, value string) {
		fmt.Fprintf(env.Stdout, "  %s %s\n", paint("\x1b[2m", fmt.Sprintf("%-9s", key)), value)
	}
	fmt.Fprintf(env.Stdout, "%s %s\n", paint("\x1b[1m", p.Name), config.AbbrevPath(p.Path, env.UserHome))
	tp.write(line, p.Name)
	if !tp.changed() {
		fmt.Fprintf(env.Stdout, "nothing to change: %s's entry in %s is up to date\n", p.Name, file)
		return nil
	}
	cost := "the agent's VM is recreated at its next start (about half a second)"
	if len(tp.AddLayers) > 0 {
		cost = "the next start fills " + strings.Join(tp.AddLayers, ", ") + " once if no other agent has (seconds plus the download), and recreates the VM (about half a second)"
	}
	if tp.HashAfter != tp.HashBefore {
		cost = fmt.Sprintf("template %s → %s: built once at the next start or agentyard build %s (a few minutes, plus downloads)", tp.HashBefore, tp.HashAfter, p.Name)
	}
	line("cost", cost)
	if !*apply {
		fmt.Fprintf(env.Stdout, "%s agentyard detect %s --apply writes this to %s (projects.%s)\n", paint("\x1b[1m", "next:"), p.Name, file, p.Name)
		return nil
	}
	if err := write(); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s %s (projects.%s); a running agent picks it up at agentyard restart %s\n", paint("\x1b[32m", "wrote"), file, p.Name, p.Name)
	return nil
}

// painter returns a function that wraps text in an SGR style when colour
// is on (a terminal, no NO_COLOR).
func painter(env Env) func(style, s string) string {
	color := useColor(env)
	return func(style, s string) string {
		if !color {
			return s
		}
		return style + s + "\x1b[0m"
	}
}
