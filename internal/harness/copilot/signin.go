package copilot

import "github.com/guptap504/agentyard/internal/harness"

// signIn is `copilot login`: its own stored login, which it (and FindLogin)
// takes before the GitHub CLI's. A variable that names a token would come
// before both, so with one there's nothing to sign in to.
func signIn(harness.HostEnv) harness.SignIn {
	return harness.SignIn{Args: []string{"login"}, RemoteArgs: []string{"login", "--device-code"}, Then: "Finish in the browser. If it shows a code, enter it on the page it names."}
}

func inAgent(isolation, goos string) harness.AgentSignIn {
	how := "Type /login in its window, then enter the code it shows at github.com/login/device."
	if isolation == harness.IsolationNone && goos != "linux" {
		how += " Without isolation, Copilot keeps the token itself in the " + harness.StoreName(goos) + "."
	}
	return harness.AgentSignIn{How: how}
}
