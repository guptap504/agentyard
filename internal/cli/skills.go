package cli

import (
	"bytes"
	"cmp"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
)

// agentyard skills writes the agentyard skill (skills/agentyard/SKILL.md)
// where coding agents look for skills, so the user's own agents outside
// agentyard know how to manage it. Each harness says where that is
// (Info.Skills).

//go:embed skills/agentyard/SKILL.md
var agentyardSkill []byte

const skillName = "agentyard"

func skillsUsage() string {
	var w strings.Builder
	for _, t := range skillTargets(Env{Getenv: func(string) string { return "" }}, "") {
		fmt.Fprintf(&w, "  %-8s %-26s%s\n", t.id, "~/"+filepath.ToSlash(t.dir), t.names())
	}
	return fmt.Sprintf(skillsUsageText, w.String())
}

const skillsUsageText = `usage: agentyard skills [list]
       agentyard skills install [--to T,…] [--project DIR]
       agentyard skills remove [--to T,…] [--project DIR]
       agentyard skills show

The agentyard skill teaches a coding agent to manage agentyard with its
commands. install writes it where each agent you have looks for skills:

%s
By default, only for the agents installed here; --to names them.
--project DIR writes it in the same folders of DIR instead, for that
project only. remove takes it out again (only agentyard's own skill).
show prints it.
`

// skillTarget is one place skills are read from.
type skillTarget struct {
	id    string
	who   []string
	dir   string   // the skills folder
	signs []string // folders whose presence means one of its agents is installed
	named bool     // in a project, only when it's named
}

func (t skillTarget) names() string { return strings.Join(t.who, ", ") }

// skillTargets are those of every harness, one for each folder, the ones a
// project gets by itself first.
func skillTargets(env Env, project string) []skillTarget {
	var out []skillTarget
	for _, a := range harness.All() {
		for _, f := range a.Info().Skills {
			if !filepath.IsLocal(filepath.FromSlash(f.Dir)) {
				continue
			}
			dir := filepath.Join(cmp.Or(project, env.UserHome), filepath.FromSlash(f.Dir))
			if f.DirVar != "" && project == "" {
				dir = cmp.Or(env.Getenv(f.DirVar), dir)
			}
			signs := []string{dir}
			for _, s := range f.Signs {
				signs = append(signs, filepath.Join(env.UserHome, filepath.FromSlash(s)))
			}
			dir = filepath.Join(dir, "skills")
			if i := slices.IndexFunc(out, func(t skillTarget) bool { return t.id == f.ID && t.dir == dir }); i >= 0 {
				out[i].who, out[i].signs, out[i].named = append(out[i].who, f.Who), append(out[i].signs, signs...), out[i].named && f.WhenNamed
				continue
			}
			out = append(out, skillTarget{id: f.ID, who: []string{f.Who}, dir: dir, signs: signs, named: f.WhenNamed})
		}
	}
	slices.SortStableFunc(out, func(a, b skillTarget) int {
		switch {
		case a.named == b.named:
			return 0
		case a.named:
			return 1
		}
		return -1
	})
	return out
}

// skillReaders are some who read skills, for a usage text.
func skillReaders() string {
	var out []string
	for _, t := range skillTargets(Env{Getenv: func(string) string { return "" }}, "") {
		out = append(out, t.who[0])
	}
	return strings.Join(out[:min(2, len(out))], ", ") + "…"
}

func (t skillTarget) present() bool {
	for _, s := range t.signs {
		if fi, err := os.Stat(s); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

func (t skillTarget) file() string { return filepath.Join(t.dir, skillName, "SKILL.md") }

// installed is what's at t: "" (nothing), "current", "older" (agentyard's,
// from another build) or "other" (a skill of the same name that isn't
// agentyard's).
func (t skillTarget) installed() string {
	b, err := os.ReadFile(t.file())
	switch {
	case err != nil:
		return ""
	case bytes.Equal(b, agentyardSkill):
		return "current"
	case bytes.HasPrefix(b, []byte("---\nname: agentyard\ndescription: Manage agentyard")):
		return "older"
	}
	return "other"
}

func runSkills(args []string, env Env) error {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	var to []string
	project := ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--to" && i+1 < len(args):
			i++
			to = strings.Split(args[i], ",")
		case strings.HasPrefix(a, "--to="):
			to = strings.Split(strings.TrimPrefix(a, "--to="), ",")
		case a == "--project" && i+1 < len(args):
			i++
			project = args[i]
		case strings.HasPrefix(a, "--project="):
			project = strings.TrimPrefix(a, "--project=")
		default:
			return usagef("%s", strings.TrimSpace(skillsUsage()))
		}
	}
	if project != "" {
		p, err := config.ExpandPath(project, env.UserHome)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(env.Cwd, p)
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			return fmt.Errorf("--project %s: no such folder", project)
		}
		project = p
	}
	targets := skillTargets(env, project)
	var ids []string
	for _, t := range targets {
		ids = append(ids, t.id)
	}
	names := orList(ids)
	for _, id := range to {
		if !slices.ContainsFunc(targets, func(t skillTarget) bool { return t.id == id }) {
			return fmt.Errorf("--to %s: give %s", id, names)
		}
	}
	chosen := func(t skillTarget) bool {
		if len(to) > 0 {
			return slices.Contains(to, t.id)
		}
		return project != "" && !t.named || project == "" && t.present()
	}
	w := env.Stdout
	switch sub {
	case "show":
		_, err := w.Write(agentyardSkill)
		return err
	case "list", "ls":
		for _, t := range targets {
			st := map[string]string{"": "not installed", "current": "installed", "older": "installed, from another agentyard: agentyard skills install updates it",
				"other": "another skill named agentyard is there"}[t.installed()]
			if project == "" && !t.present() && t.installed() == "" {
				st = "not installed (none of its agents found)"
			}
			fmt.Fprintf(w, "%-7s %-38s %s\n        %s\n", t.id, t.names(), st, config.AbbrevPath(t.file(), env.UserHome))
		}
		return nil
	case "install":
		n := 0
		for _, t := range targets {
			if !chosen(t) {
				continue
			}
			if t.installed() == "other" {
				fmt.Fprintf(w, "skipped %s: %s is another skill named agentyard\n", t.id, config.AbbrevPath(t.file(), env.UserHome))
				continue
			}
			if err := os.MkdirAll(filepath.Dir(t.file()), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(t.file(), agentyardSkill, 0o644); err != nil {
				return err
			}
			fmt.Fprintf(w, "wrote %s (%s)\n", config.AbbrevPath(t.file(), env.UserHome), t.names())
			n++
		}
		if n == 0 {
			return fmt.Errorf("no coding agent found to install it for: name one with --to %s", names)
		}
		fmt.Fprintln(w, "A new session of each agent picks it up.")
		return nil
	case "remove", "rm", "uninstall":
		for _, t := range targets {
			if len(to) > 0 && !slices.Contains(to, t.id) {
				continue
			}
			switch t.installed() {
			case "current", "older":
				if err := os.Remove(t.file()); err != nil {
					return err
				}
				_ = os.Remove(filepath.Dir(t.file())) // only if now empty
				fmt.Fprintf(w, "removed %s\n", config.AbbrevPath(t.file(), env.UserHome))
			case "other":
				fmt.Fprintf(w, "left %s: it isn't agentyard's\n", config.AbbrevPath(t.file(), env.UserHome))
			}
		}
		return nil
	}
	return usagef("%s", strings.TrimSpace(skillsUsage()))
}
