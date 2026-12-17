package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/spec"
)

func runAdd(args []string, env Env) error {
	fs := newFlagSet("add", "add <path> [--name NAME]", env)
	name := fs.String("name", "", "project name (default: the folder's name)")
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
	if err != nil {
		return fmt.Errorf("%s: %w", pos[0], err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", pos[0])
	}
	if *name == "" {
		*name = config.SanitizeName(filepath.Base(dir))
		if *name == "" {
			return fmt.Errorf("can't make a project name from %q: pass --name", filepath.Base(dir))
		}
	}
	if err := config.AddProject(config.MeshFile(env.dir()), env.UserHome, *name, dir); err != nil {
		return err
	}
	addedSummary(env, *name, dir)
	return nil
}

// addedSummary says what add did and what happens next: the repo spec (or
// its absence), the resolved agent, what the repo asks for on top of your
// defaults (PLAN.md §8 "Spec rules"), whether the template is cached or
// the first start builds it, and the command to run next. The repo spec is
// checked now, so a broken one shows up at once rather than at the first
// spawn.
func addedSummary(env Env, name, dir string) {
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
	if rs != nil {
		printRequests(line, rs.Layer)
	}
	if s != nil {
		if fi, err := os.Stat(s.TemplatePath(env.dir())); err == nil && fi.Size() > 0 {
			line("template", s.TemplateHash()+" is cached: the first start takes seconds")
		} else {
			line("template", s.TemplateHash()+" isn't built yet: the first start builds it (about a minute), or run smolmesh build "+name+" now")
		}
	}
	fmt.Fprintf(env.Stdout, "%s smolmesh open %s\n", paint("\x1b[1m", "next:"), name)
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
