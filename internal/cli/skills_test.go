package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// skills install writes the skill only for the agents found (here Claude
// Code and Codex), list says so, it leaves another skill of the same
// name alone, and remove takes only agentyard's own.
func TestSkills(t *testing.T) {
	f := newFixture(t)
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(f.home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if c := f.run("skills", "install"); c != exitOK {
		t.Fatalf("install = %d: %s", c, f.err)
	}
	claude := filepath.Join(f.home, ".claude/skills/agentyard/SKILL.md")
	agents := filepath.Join(f.home, ".agents/skills/agentyard/SKILL.md")
	for _, p := range []string{claude, agents} {
		if b, err := os.ReadFile(p); err != nil || !strings.HasPrefix(string(b), "---\nname: agentyard\n") {
			t.Errorf("%s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.home, ".gemini")); err == nil {
		t.Error("wrote for Gemini CLI, which isn't installed")
	}
	f.run("skills")
	if out := f.out.String(); !strings.Contains(out, "claude ") || strings.Count(out, " installed\n") != 2 || !strings.Contains(out, "none of its agents found") {
		t.Errorf("list:\n%s", out)
	}

	gem := filepath.Join(f.home, ".gemini/skills/agentyard/SKILL.md")
	if err := os.MkdirAll(filepath.Dir(gem), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gem, []byte("---\nname: agentyard\ndescription: mine\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if f.run("skills", "install", "--to", "gemini"); !strings.Contains(f.out.String(), "skipped gemini") {
		t.Errorf("install over another skill: %s %s", f.out, f.err)
	}
	if c := f.run("skills", "remove"); c != exitOK {
		t.Fatalf("remove = %d: %s", c, f.err)
	}
	for _, p := range []string{claude, agents} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s still there", p)
		}
	}
	if b, _ := os.ReadFile(gem); !strings.Contains(string(b), "mine") {
		t.Error("removed someone else's skill")
	}

	proj := filepath.Join(f.home, "code", "backend")
	if c := f.run("skills", "install", "--project", proj); c != exitOK {
		t.Fatalf("install --project = %d: %s", c, f.err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".claude/skills/agentyard/SKILL.md")); err != nil {
		t.Error(err)
	}
	if c := f.run("skills", "install", "--to", "nope"); c != exitFail && c != exitUsage {
		t.Errorf("--to nope = %d", c)
	}
}

func TestTaskArgs(t *testing.T) {
	w, wait, j, err := taskArgs([]string{"backend", "add", "--wait", "30", "a test", "--json"})
	if err != nil || strings.Join(w, "|") != "backend|add|a test" || wait != 30 || !j {
		t.Errorf("= %q %d %v %v", w, wait, j, err)
	}
	if _, _, _, err := taskArgs([]string{"b", "--wait", "x"}); err == nil {
		t.Error("--wait x accepted")
	}
}
