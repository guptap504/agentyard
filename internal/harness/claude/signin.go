package claude

import "github.com/guptap504/agentyard/internal/harness"

// signIn is `claude auth login`: it opens the browser, or takes the code
// its page shows.
func signIn(harness.HostEnv) harness.SignIn {
	return harness.SignIn{Args: []string{"auth", "login"}, Then: "Finish in the browser it opens. If none opens, visit the address it shows and paste the code here."}
}

// inAgent: with no isolation Claude runs on the account's own login and
// settings, so a sign-in in its window is the account's; in a sandbox its
// login file is agentyard's, written at every start.
func inAgent(isolation, _ string) harness.AgentSignIn {
	if isolation == harness.IsolationNone {
		return harness.AgentSignIn{Why: "Without isolation, Claude Code uses this account's own login, so a sign-in in its window is for the whole computer"}
	}
	return harness.AgentSignIn{Why: "agentyard can't keep a Claude Code sign-in made in a sandbox yet"}
}
