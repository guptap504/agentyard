package cli

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
)

// agentyard skills writes the agentyard skill (skills/agentyard/SKILL.md)
// where coding agents look for skills, so the user's own agents outside
// agentyard (Claude Code, Codex, Copilot, OpenCode, pi, Gemini CLI) know
// how to manage it.

//go:embed skills/agentyard/SKILL.md
var agentyardSkill []byte

const skillName = "agentyard"

const skillsUsage = `usage: agentyard skills [list]
       agentyard skills install [--to T,…] [--project DIR]
       agentyard skills remove [--to T,…] [--project DIR]
       agentyard skills show

The agentyard skill teaches a coding agent to manage agentyard with its
commands. install writes it where each agent you have looks for skills:

  claude   ~/.claude/skills          Claude Code
  agents   ~/.agents/skills          Codex, GitHub Copilot, OpenCode, pi
  gemini   ~/.gemini/skills          Gemini CLI

By default, only for the agents installed here; --to names them.
--project DIR writes it in DIR's .claude/skills, .agents/skills and
.gemini/skills instead, for that project only. remove takes it out again
(only agentyard's own skill). show prints it.
`

// skillTarget is one place skills are read from.
type skillTarget struct {
	id, who string
	dir     string   // the skills folder
	signs   []string // folders whose presence means one of its agents is installed
}

func skillTargets(env Env, project string) []skillTarget {
	home := env.UserHome
	if project != "" {
		return []skillTarget{
			{id: "claude", who: "Claude Code", dir: filepath.Join(project, ".claude", "skills")},
			{id: "agents", who: "Codex, GitHub Copilot, OpenCode, pi", dir: filepath.Join(project, ".agents", "skills")},
			{id: "gemini", who: "Gemini CLI", dir: filepath.Join(project, ".gemini", "skills")},
		}
	}
	claude := filepath.Join(home, ".claude")
	if d := env.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		claude = d
	}
	return []skillTarget{
		{id: "claude", who: "Claude Code", dir: filepath.Join(claude, "skills"), signs: []string{claude}},
		{id: "agents", who: "Codex, GitHub Copilot, OpenCode, pi", dir: filepath.Join(home, ".agents", "skills"),
			signs: []string{filepath.Join(home, ".agents"), filepath.Join(home, ".codex"), filepath.Join(home, ".copilot"),
				filepath.Join(home, ".config", "opencode"), filepath.Join(home, ".pi")}},
		{id: "gemini", who: "Gemini CLI", dir: filepath.Join(home, ".gemini", "skills"), signs: []string{filepath.Join(home, ".gemini")}},
	}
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
			return usagef("%s", strings.TrimSpace(skillsUsage))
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
	for _, id := range to {
		if !slices.ContainsFunc(targets, func(t skillTarget) bool { return t.id == id }) {
			return fmt.Errorf("--to %s: give claude, agents or gemini", id)
		}
	}
	chosen := func(t skillTarget) bool {
		if len(to) > 0 {
			return slices.Contains(to, t.id)
		}
		return project != "" && t.id != "gemini" || project == "" && t.present()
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
			fmt.Fprintf(w, "%-7s %-38s %s\n        %s\n", t.id, t.who, st, config.AbbrevPath(t.file(), env.UserHome))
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
			fmt.Fprintf(w, "wrote %s (%s)\n", config.AbbrevPath(t.file(), env.UserHome), t.who)
			n++
		}
		if n == 0 {
			return errors.New("no coding agent found to install it for: name one with --to claude, agents or gemini")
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
	return usagef("%s", strings.TrimSpace(skillsUsage))
}
