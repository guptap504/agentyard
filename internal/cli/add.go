package cli

import (
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

func runAdd(args []string, env Env) error {
	fs := newFlagSet("add", "add <path> [--name NAME] [--peer AGENT]… [--no-detect]", env)
	name := fs.String("name", "", "project name (default: the folder's name)")
	var peers stringList
	fs.Var(&peers, "peer", "let the new agent and this one message each other (repeatable)")
	noDetect := fs.Bool("no-detect", false, "don't detect the project's toolchain (Go, Node, Python, Rust, …) for its template")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("add takes one folder, e.g. smolmesh add ~/code/backend")
	}
	dir, err := config.ExpandPath(pos[0], env.UserHome)
	if err != nil { // relative: resolve against the working directory
		dir = filepath.Clean(filepath.Join(env.Cwd, pos[0]))
	}
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, iofs.ErrNotExist):
		return fmt.Errorf("no folder at %s", pos[0])
	case err != nil:
		return fmt.Errorf("%s: %w", pos[0], err)
	case !fi.IsDir():
		return fmt.Errorf("%s is a file, not a folder: add the project's folder", pos[0])
	}
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	for _, p := range m.Projects {
		if p.Host == "" && p.Path == dir {
			if *name != "" && *name != p.Name {
				return fmt.Errorf("%s is already registered as %s (one folder, one agent: smolmesh remove %s first to rename it)", config.AbbrevPath(dir, env.UserHome), p.Name, p.Name)
			}
			fmt.Fprintf(env.Stdout, "%s is already in the mesh as %s (smolmesh spec %s shows it)\n", config.AbbrevPath(dir, env.UserHome), p.Name, p.Name)
			return nil
		}
	}
	if *name == "" {
		*name = config.SanitizeName(filepath.Base(dir))
		if *name == "" {
			return fmt.Errorf("can't make a project name from %q: pass --name", filepath.Base(dir))
		}
	}
	for _, p := range peers {
		if p == *name {
			return usagef("--peer %s: that's the project being added", p)
		}
		if err := m.CheckAgent(p); err != nil {
			return fmt.Errorf("--peer: %w", err)
		}
	}

	// Detection needs the agent's resolved spec without the new entry's
	// own keys: resolve it against the mesh with the project added in memory.
	var tp *toolPlan
	rs, rsErr := config.LoadRepoSpec(dir, env.UserHome)
	if !*noDetect && rsErr == nil && m.Project(*name) == nil && m.Orchestrator(*name) == nil && config.ValidName(*name) == nil {
		p := &config.Project{Name: *name, Path: dir}
		m.Projects = append(m.Projects, p)
		if s, err := spec.Resolve(m, *name); err == nil {
			plan := planToolchain(s, p, rs, dir)
			tp = &plan
		}
		m.Projects = m.Projects[:len(m.Projects)-1]
	}
	var entry config.Entry
	if tp != nil && tp.changed() && tp.ImageOK {
		entry = tp.entry(*name, "smolmesh add")
	}
	if err := config.AddProjectEntry(config.MeshFile(env.dir()), env.UserHome, *name, dir, entry); err != nil {
		return err
	}
	var peered []string
	for _, p := range peers {
		if _, err := config.Peer(config.MeshFile(env.dir()), env.UserHome, *name, p, false); err != nil {
			return fmt.Errorf("added %s, but peering it with %s failed: %w", *name, p, err)
		}
		peered = append(peered, p)
	}
	addedSummary(env, *name, dir, tp, len(entry.Init)+len(entry.Egress) > 0, peered)
	return nil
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
		s, _ = spec.Resolve(m, name)
	}
	if s != nil {
		model := "the harness's default model"
		if s.Model != "" {
			model = "model " + s.Model
		}
		perm := s.Permissions.Mode
		if perm == config.PermAllow {
			perm = "allow " + strings.Join(s.Permissions.Allow, ", ")
		}
		line("agent", fmt.Sprintf("%s, %s, permissions %s, lifecycle %s", s.Harness, model, perm, s.Lifecycle))
	}
	if tp != nil {
		tp.write(line, name)
		file := short(config.MeshFile(env.dir()))
		switch {
		case wrote:
			line("written", fmt.Sprintf("to %s (projects.%s); smolmesh detect %s re-checks it, add --no-detect skips it", file, name, name))
		case tp.changed() && !tp.ImageOK:
			line("", fmt.Sprintf("not written: smolmesh detect %s --apply writes it anyway", name))
		}
	}
	if rs != nil {
		printRequests(line, rs.Layer)
	}
	if len(peered) > 0 {
		line("peers", strings.Join(peered, ", ")+" (both ways)")
	}
	if !inGitRepo(dir) {
		line("git", paint("\x1b[33m", "not a git repository: checkpoints, rollback and land need git (run git init in it to enable them)"))
	}
	if s != nil {
		cost := "about a minute"
		if wrote && tp != nil && tp.HashAfter != tp.HashBefore {
			cost = "once, about a minute plus the toolchain downloads"
		}
		if fi, err := os.Stat(s.TemplatePath(env.dir())); err == nil && fi.Size() > 0 {
			line("template", s.TemplateHash()+" is cached: the first start takes seconds")
		} else {
			line("template", s.TemplateHash()+" isn't built yet: the first start builds it ("+cost+"), or run smolmesh build "+name+" now")
		}
	}
	fmt.Fprintf(env.Stdout, "%s smolmesh open %s\n", paint("\x1b[1m", "next:"), name)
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

// printRequests shows what the repo asks for on top of your defaults, so
// you see it before the agent's first spawn (PLAN.md §8 "Spec rules").
func printRequests(line func(key, value string), l config.Layer) {
	if l.Egress.Set && len(l.Egress.V) > 0 {
		line("egress", "the repo asks for "+strings.Join(l.Egress.V, ", "))
	}
	if l.MCP.Set && len(l.MCP.V) > 0 {
		names := make([]string, 0, len(l.MCP.V))
		for name := range l.MCP.V {
			names = append(names, name)
		}
		sort.Strings(names)
		for i, name := range names {
			srv := l.MCP.V[name]
			what := srv.URL
			if what == "" {
				what = strings.Join(srv.Command, " ")
			}
			names[i] = name + " (" + what + ")"
		}
		line("mcp", "the repo asks for "+strings.Join(names, "; "))
	}
}

func runRemove(args []string, env Env) error {
	fs := newFlagSet("remove", "remove <project>", env)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef("remove takes one project name")
	}
	refs, err := config.RemoveProject(config.MeshFile(env.dir()), env.UserHome, pos[0])
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		fmt.Fprintf(env.Stdout, "removed %s (also from %s)\n", pos[0], strings.Join(refs, ", "))
	} else {
		fmt.Fprintf(env.Stdout, "removed %s\n", pos[0])
	}
	return nil
}
