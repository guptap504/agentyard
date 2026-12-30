package cli

import (
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/plaintext"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

func runAdd(args []string, env Env) error {
	fs := newFlagSet("add", "add <path> [--name NAME] [--peer AGENT]… [--isolation vm|gvisor|devcontainer|none] [--python uv|pyenv|conda] [--no-detect]", env)
	name := fs.String("name", "", "project name (default: the folder's name)")
	var peers stringList
	fs.Var(&peers, "peer", "let the new agent and this one message each other (repeatable)")
	harness := fs.String("harness", "", "the coding agent to run: "+harnessList("(default)"))
	model := fs.String("model", "", "the model id, e.g. "+modelHints()+" (default: the harness's)")
	noDetect := fs.Bool("no-detect", false, "don't detect the project's toolchain (Go, Node, Python, Rust, …) for its template")
	isolation := fs.String("isolation", "", "how it's isolated: vm, gvisor, devcontainer or none (default: the best this machine has)")
	python := fs.String("python", "", "a Python project's environment: uv, pyenv or conda (default: conda for an environment.yml, else uv)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("add takes one folder, e.g. agentyard add ~/code/backend")
	}
	if msg := detect.PyFlavorProblem(*python); msg != "" {
		return usagef("--%s", msg)
	}
	if *isolation != "" && !slices.Contains(config.Isolations, *isolation) {
		return usagef("--isolation is one of %s", strings.Join(config.Isolations, ", "))
	}
	plan, err := env.planAdd(addRequest{Path: pos[0], Name: *name, Harness: *harness, Model: *model, Peers: peers, NoDetect: *noDetect, Python: *python, Isolation: *isolation})
	if err != nil {
		return err
	}
	peered, err := env.applyAdd(plan)
	if err != nil {
		return err
	}
	addedSummary(env, plan.Name, plan.Dir, plan.Tool, len(plan.Entry.Init)+len(plan.Entry.Layers)+len(plan.Entry.Egress) > 0, peered)
	return nil
}

// addRequest is what `agentyard add` (or the UI's add form) asks for.
type addRequest struct {
	Path, Name, Harness, Model string
	Peers                      []string
	NoDetect                   bool
	Isolation, Auth            string // written after the entry (ProjectUpdate)
	Python                     string // detection's Python environment: "" (it picks), uv, pyenv or conda
	// Toolchains, when not nil, are exactly the ones to give it
	// (detect.Toolchains' keys); nil: what the folder has.
	Toolchains []string
}

// addPlan is an add worked out but not written: the folder, the name, what
// detection found and the mesh.yaml entry that results.
type addPlan struct {
	Dir, Name string
	Tool      *toolPlan // nil: detection didn't run
	Entry     config.Entry
	Peers     []string
}

// notAboveHome refuses, for an isolated agent, the home folder as its
// project: its sandbox would get everything there (ssh keys, agentyard's
// own secrets and control socket, every other project), which undoes the
// isolation. An agent with no isolation runs as you and sees all that
// anyway, so its home folder is its own call. The folders above home are
// never a project.
func notAboveHome(dir, home string, isolated bool) error {
	if home == "" {
		return nil
	}
	d, h := filepath.Clean(dir), filepath.Clean(home)
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	if r, err := filepath.EvalSymlinks(h); err == nil {
		h = r
	}
	switch {
	case d == h && isolated:
		return fmt.Errorf("%s is the home folder: an isolated agent's sandbox would get everything in it (ssh keys, agentyard's own secrets and control socket, every other project), which undoes the isolation. Add the project's own folder, such as ~/code/myproject; or, to have it work on this machine as you, choose No isolation", config.AbbrevPath(dir, home))
	case d != h && (d == filepath.Dir(d) || strings.HasPrefix(h, strings.TrimSuffix(d, string(filepath.Separator))+string(filepath.Separator))):
		return fmt.Errorf("%s is above the home folder: add the project's own folder, such as ~/code/myproject", config.AbbrevPath(dir, home))
	}
	return nil
}

// addIsolated reports whether the agent an add makes runs in a sandbox:
// its isolation, else the mesh default, else whether this machine has one.
func (env Env) addIsolated(req addRequest, m *config.Mesh) bool {
	iso := req.Isolation
	if iso == "" && m != nil {
		iso = m.Defaults.Isolation.V
	}
	if iso == "" {
		return !unisolated(env)
	}
	return iso != config.IsolationNone
}

// folderTaken refuses a folder that's a project already.
type folderTaken struct{ Name, Dir, short string }

func (e *folderTaken) Error() string {
	return fmt.Sprintf("%s is already project %s's folder, and a folder has one agent: open %s, or agentyard remove %s first to add it again", e.short, e.Name, e.Name, e.Name)
}

// planAdd checks an add and runs toolchain detection, writing nothing.
func (env Env) planAdd(req addRequest) (addPlan, error) {
	dir, err := config.ExpandPath(req.Path, env.UserHome)
	if err != nil { // relative: resolve against the working directory
		dir = filepath.Clean(filepath.Join(env.Cwd, req.Path))
	}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, iofs.ErrNotExist):
		return addPlan{}, fmt.Errorf("no folder at %s", req.Path)
	case err != nil:
		return addPlan{}, fmt.Errorf("%s: %w", req.Path, err)
	case !fi.IsDir():
		return addPlan{}, fmt.Errorf("%s is a file, not a folder: add the project's folder", req.Path)
	}
	m, err := env.loadMesh()
	if err != nil {
		return addPlan{}, err
	}
	if err := notAboveHome(dir, env.UserHome, env.addIsolated(req, m)); err != nil {
		return addPlan{}, err
	}
	name := req.Name
	for _, p := range m.Projects {
		if p.Host == "" && config.SameFolder(p.Path, dir) {
			return addPlan{}, &folderTaken{Name: p.Name, Dir: dir, short: config.AbbrevPath(dir, env.UserHome)}
		}
	}
	if name == "" {
		name = config.SanitizeName(filepath.Base(dir))
		if name == "" {
			return addPlan{}, fmt.Errorf("can't make a project name from %q: pass --name", filepath.Base(dir))
		}
	}
	if err := config.NewName(name); err != nil {
		return addPlan{}, err
	}
	if m.Project(name) != nil || m.WithoutFolder(name) != nil {
		return addPlan{}, fmt.Errorf("%s is already an agent on this machine (pick another name with --name)", name)
	}
	if why := m.HostNameTaken(name); why != "" {
		return addPlan{}, errors.New(why)
	}
	_ = config.RegisterHome(env.UserHome, env.dir())
	for _, p := range req.Peers {
		if p == name {
			return addPlan{}, usagef("--peer %s: that's the project being added", p)
		}
		if err := m.CheckAgent(p); err != nil {
			return addPlan{}, fmt.Errorf("--peer: %w", err)
		}
	}

	// Detection needs the agent's resolved spec without the new entry's
	// own keys: resolve it against the mesh with the project added in memory.
	var tp *toolPlan
	rs, rsErr := config.LoadRepoSpec(dir, env.UserHome)
	if !req.NoDetect && rsErr == nil {
		p := &config.Project{Name: name, Path: dir}
		if req.Harness != "" {
			p.Overrides.Harness = config.Opt[string]{V: req.Harness, Set: true}
		}
		if req.Model != "" {
			p.Overrides.Model = config.Opt[string]{V: req.Model, Set: true}
		}
		m.Projects = append(m.Projects, p)
		if s, err := spec.Resolve(m, name); err == nil {
			plan := planToolchain(s, p, rs, dir, detect.Options{Python: req.Python, Want: req.Toolchains, Releases: detect.LoadReleases(env.dir())})
			tp = &plan
		}
		m.Projects = m.Projects[:len(m.Projects)-1]
	}
	var entry config.Entry
	if tp != nil && tp.changed() && tp.ImageOK {
		entry = tp.entry(name, "agentyard add")
	}
	entry.Harness, entry.Model, entry.Isolation, entry.Auth = req.Harness, req.Model, req.Isolation, req.Auth
	return addPlan{Dir: dir, Name: name, Tool: tp, Entry: entry, Peers: req.Peers}, nil
}

// addAsks is what the folder's own repo spec asks for beyond your defaults
// and the entry being written: none of it applies until you allow it.
func (env Env) addAsks(p addPlan, rs *config.RepoSpec) ([]spec.RepoChange, error) {
	m, err := env.loadMesh()
	if err != nil {
		return nil, err
	}
	str := func(v string) config.Opt[string] { return config.Opt[string]{V: v, Set: v != ""} }
	all := func(v []string) config.Opt[[]string] { return config.Opt[[]string]{V: v, Set: len(v) > 0} }
	e := p.Entry
	entry := &config.Layer{Harness: str(e.Harness), Model: str(e.Model), Isolation: str(e.Isolation), Init: all(e.Init), ToolLayers: all(e.Layers), Egress: all(e.Egress)}
	return spec.HoldFolder(m, &rs.Layer, entry, !env.addIsolated(addRequest{Isolation: e.Isolation}, m)).Changes, nil
}

// applyAdd writes a planned add to mesh.yaml and peers it, returning the
// agents it was peered with.
func (env Env) applyAdd(plan addPlan) ([]string, error) {
	if fi, err := os.Stat(plan.Dir); err != nil || !fi.IsDir() { // gone since it was planned
		return nil, fmt.Errorf("the folder %s isn't there any more: nothing was added", config.AbbrevPath(plan.Dir, env.UserHome))
	}
	if err := config.AddPeeredProject(config.MeshFile(env.dir()), env.UserHome, plan.Name, plan.Dir, plan.Entry, plan.Peers); err != nil {
		return nil, err
	}
	return plan.Peers, nil
}

// addedSummary says what add did and what happens next: the repo spec (or
// its absence), the resolved agent, the detected toolchain, what the repo
// asks for on top of your defaults (PLAN.md §8 "Spec rules"), whether the
// template is cached or the first start builds it, and the command to run
// next. The repo spec is checked now, so a broken one shows up at once
// rather than at the first spawn.
func addedSummary(env Env, name, dir string, tp *toolPlan, wrote bool, peered []string) {
	color, _ := progress.ColorEnabled("auto", env.IsTTY, env.Getenv)
	paint := func(style, s string) string {
		if !color {
			return s
		}
		return style + s + "\x1b[0m"
	}
	line := func(key, value string) {
		fmt.Fprintf(env.Stdout, "  %s %s\n", paint("\x1b[2m", fmt.Sprintf("%-9s", key)), value)
	}
	short := func(p string) string { return config.AbbrevPath(p, env.UserHome) }
	fmt.Fprintf(env.Stdout, "%s %s (%s)\n", paint("\x1b[32m", "added"), paint("\x1b[1m", name), short(dir))

	rs, err := config.LoadRepoSpec(dir, env.UserHome)
	switch {
	case err != nil:
		env.warn(strings.Split(err.Error(), "\n"))
		line("spec", short(filepath.Join(dir, config.SpecFileName))+" has errors (above): fix it before the first start")
	case rs == nil:
		line("spec", "none (no "+config.SpecFileName+" in the folder): your mesh defaults apply")
	default:
		env.warn(rs.Warnings)
		line("spec", short(filepath.Join(dir, config.SpecFileName)))
	}
	var s *spec.Spec
	if m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome); err == nil {
		if s, _ = spec.Resolve(m, name); s != nil { // of the repo's, none until you allow it
			s, _ = spec.Hold(m, s, nil, s.Isolation == config.IsolationNone || unisolated(env))
		}
	}
	// No sandbox: this agent's own setting, or the machine has none.
	none := unisolated(env) || s != nil && s.Isolation == spec.IsolationNone
	if s != nil {
		model := "the harness's default model"
		if s.Model != "" {
			model = "model " + s.Model
		}
		perm := s.Permissions.Mode
		if none {
			perm = spec.HostPermissions(s)
		}
		if perm == config.PermAllow {
			perm = "allow " + strings.Join(s.Permissions.Allow, ", ")
		}
		line("agent", fmt.Sprintf("%s, %s, permissions %s, lifecycle %s", s.Harness, model, perm, s.Lifecycle))
	}
	if tp != nil && none && tp.Skipped == "" && !tp.found() {
		line("toolchain", "none detected: the agent has this machine's own tools")
	} else if tp != nil {
		tp.write(line, name)
		file := short(config.MeshFile(env.dir()))
		switch {
		case wrote:
			line("written", fmt.Sprintf("to %s (projects.%s); agentyard detect %s re-checks it, add --no-detect skips it", file, name, name))
		case tp.changed() && !tp.ImageOK:
			line("", fmt.Sprintf("not written: agentyard detect %s --apply writes it anyway", name))
		}
	}
	if s != nil {
		for i, h := range s.Held {
			if i == 20 {
				line("", fmt.Sprintf("and %d more", len(s.Held)-i))
				break
			}
			line("asks", plaintext.Visible(h))
		}
		if len(s.Held) > 0 {
			line("", "the first start shows this in full, and applies it only if you allow it")
		}
	}
	if len(peered) > 0 {
		line("peers", strings.Join(peered, ", ")+" (both ways)")
	}
	if !inGitRepo(dir) {
		line("git", paint("\x1b[33m", "not a git repository: checkpoints, rollback and land need git (run git init in it to enable them)"))
	}
	if s != nil && s.Isolation == spec.IsolationNone {
		line("sandbox", paint("\x1b[33m", "none (isolation: none): the agent runs as you, with this machine's tools, and can read and change everything your account can"))
	} else if s != nil && none {
		line("sandbox", paint("\x1b[33m", "none on this machine: the agent runs as you, with this machine's tools, and can read and change everything your account can (agentyard setup --check says why)"))
	} else if s != nil {
		cost := "a few minutes"
		if wrote && tp != nil && tp.HashAfter != tp.HashBefore {
			cost = "once, a few minutes plus the toolchain downloads"
		}
		missing := missingLayers(env.dir(), s)
		if fi, err := os.Stat(s.TemplatePath(env.dir())); err == nil && fi.Size() > 0 && len(missing) == 0 {
			line("template", s.TemplateHash()+" is cached: the first start takes seconds")
		} else if err == nil && fi.Size() > 0 {
			line("template", s.TemplateHash()+" is cached; the first start fills layers "+strings.Join(missing, ", ")+" (once each: seconds plus the download)")
		} else {
			line("template", s.TemplateHash()+" isn't built yet: the first start builds it ("+cost+"), or run agentyard build "+name+" now")
		}
	}
	fmt.Fprintf(env.Stdout, "%s agentyard open %s\n", paint("\x1b[1m", "next:"), name)
}

// inGitRepo reports whether dir is inside a git work tree (it, or a
// parent, holds .git).
func inGitRepo(dir string) bool {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

// missingLayers are the titles of s's tool layers not filled yet in home.
func missingLayers(home string, s *spec.Spec) []string {
	tools, err := s.ToolLayers()
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range tools {
		if fi, err := os.Stat(filepath.Join(home, layer.Dir, l.Key())); err != nil || !fi.IsDir() {
			out = append(out, l.Title)
		}
	}
	return out
}
