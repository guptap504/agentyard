package claude

import (
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// signIn is `claude auth login`: it opens the browser, or takes the code
// its page shows.
func signIn(harness.HostEnv) harness.SignIn {
	return harness.SignIn{Args: []string{"auth", "login"}, Then: "Finish in the browser it opens. If none opens, visit the address it shows and paste the code here."}
}

// inApart: with a config folder of the agent's own it signs in for that
// agent alone.
func inApart(string) harness.AgentSignIn {
	return harness.AgentSignIn{How: "Type /login in its window and follow it."}
}

// outside: on macOS Claude keeps a sign-in in the login Keychain, under a
// name with a hash of its config folder.
func outside(stateDir, goos string) [][]string {
	if goos != "darwin" {
		return nil
	}
	var out [][]string
	for _, s := range []string{KeychainService, "Claude Code"} {
		out = append(out, []string{"/usr/bin/security", "delete-generic-password", "-s", s + configSuffix(filepath.Join(stateDir, "claude"))})
	}
	return out
}

// inAgent: with no isolation Claude runs on the account's own login and
// settings, so a sign-in in its window is the account's; in a sandbox its
// login file is agentyard's, written at every start.
func inAgent(isolation, _ string) harness.AgentSignIn {
	if isolation == harness.IsolationNone {
		return harness.AgentSignIn{Why: "Without isolation, Claude Code uses this account's own login, so a sign-in in its window is for the whole computer"}
	}
	return harness.AgentSignIn{Why: "A Claude Code sign-in made in a sandbox can't be kept yet"}
}
