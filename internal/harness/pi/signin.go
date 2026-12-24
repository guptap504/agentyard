package pi

import "github.com/guptap504/agentyard/internal/harness"

// signIn is `pi auth login <provider>`: an account's sign-in, or a key it
// asks for. The providers are those whose login agents can reuse.
func signIn(harness.HostEnv) harness.SignIn {
	s := harness.SignIn{Args: []string{"auth", "login"}, RemoteArgs: []string{"auth", "login", "--no-browser"}, Adds: true,
		Then: "Finish in the browser it opens, or paste the key it asks for."}
	for _, p := range providers {
		s.Pick = append(s.Pick, harness.SignInPick{ID: p.ID, Label: p.Label})
	}
	return s
}

func inAgent(string, string) harness.AgentSignIn {
	return harness.AgentSignIn{How: "Type /login in its window and choose the provider."}
}

func ownLogin(stateDir string) bool { return authState(stateDir) == authOwn }
