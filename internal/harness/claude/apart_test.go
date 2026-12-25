package claude

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// On an account that isn't the user's own, its owner's instructions stay out
// though the project is below their home folder, and Claude puts no app in
// the account; on the user's own both are as Claude has them.
func TestApartLeavesTheOwnersInstructions(t *testing.T) {
	home := t.TempDir()
	for _, apart := range []bool{true, false} {
		c, err := Adapter{}.Configure(harness.Input{
			Name: "web", Home: filepath.Join(home, ".agentyard-abc123"), StateDir: t.TempDir(), UserHome: home, Project: filepath.Join(home, "web"),
			Isolation: harness.IsolationNone, Apart: apart, OS: "linux", Version: Version, Session: "resume",
			Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, HookExe: "agentyard",
			Auth: harness.AuthInput{Mode: harness.AuthReuse, Default: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(c.Files, func(f harness.File) bool { return strings.HasSuffix(f.Rel, "settings.json") })
		if i < 0 {
			if apart {
				t.Fatal("no settings")
			}
			continue
		}
		var s struct {
			Excludes []string `json:"claudeMdExcludes"`
			Links    string   `json:"disableDeepLinkRegistration"`
		}
		if err := json.Unmarshal([]byte(c.Files[i].Content), &s); err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(s.Excludes, filepath.ToSlash(home)+"/.claude/CLAUDE.md"); got != apart || (s.Links == "disable") != apart {
			t.Errorf("apart %v: %+v", apart, s)
		}
	}
}
