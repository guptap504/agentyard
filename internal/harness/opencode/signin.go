package opencode

import (
	"os"

	"github.com/guptap504/agentyard/internal/creds/sqlitedb"
	"github.com/guptap504/agentyard/internal/harness"
)

// signIn is `opencode auth login`, which asks for the provider itself.
func signIn(harness.HostEnv) harness.SignIn {
	return harness.SignIn{Args: []string{"auth", "login"}, Adds: true, Then: "Choose the provider your agent's model is from, then follow it."}
}

func inAgent(string, string) harness.AgentSignIn {
	return harness.AgentSignIn{How: "Type /connect in its window and choose the provider. OpenCode's free models need no login: they work at once."}
}

// ownLogin: the agent's own database holds a login that agentyard's plugin
// didn't put there (it labels its own, plugin.js).
func ownLogin(stateDir string) bool {
	db := DB(stateDir)
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return false
	}
	rows, err := sqlitedb.Query(db, sqlitedb.Options{Immutable: true}, "SELECT 1 FROM credential WHERE integration_id IS NOT NULL AND COALESCE(label, '') != ? LIMIT 1", LoginLabel)
	return err == nil && len(rows) > 0
}
