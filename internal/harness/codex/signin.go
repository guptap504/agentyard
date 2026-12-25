package codex

import (
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/harness"
)

// signIn is `codex login`: ChatGPT's page in the browser, answering to a
// port of this machine; a device code where that browser is elsewhere.
func signIn(h harness.HostEnv) harness.SignIn {
	s := harness.SignIn{Args: []string{"login"}, RemoteArgs: []string{"login", "--device-auth"}, Then: "Finish in the browser it opens."}
	var cfg hostConfig
	f := filepath.Join(homeOf(h), ConfigFile)
	if b, err := h.ReadFile(f); err == nil {
		_, _ = toml.Decode(string(b), &cfg)
	}
	switch {
	case cfg.Store == "ephemeral":
		s.Instead = "Codex is set to keep its login in memory only (cli_auth_credentials_store in " + f + "), so no agent can reuse one. Set it to \"file\", then sign in"
	case cfg.Store == "keyring" && h.GOOS() == "windows":
		s.Instead = "Codex is set to keep its login in its own encrypted store (cli_auth_credentials_store in " + f + "), which agentyard can't read. Set it to \"file\", then sign in"
	case cfg.Forced == "api":
		s.Instead = "Codex is set to take only an API key (forced_login_method in " + f + "). Give it one with codex login --with-api-key, which reads it from a pipe"
	}
	return s
}

func inAgent(isolation, _ string) harness.AgentSignIn {
	if isolation == harness.IsolationNone {
		return harness.AgentSignIn{How: "Sign in on the screen Codex shows in its window."}
	}
	return harness.AgentSignIn{How: "Choose the device code on the screen Codex shows in its window: the browser can't reach into its sandbox."}
}

// refused: Codex asks for its account before anything else, and ends when
// that's refused: "Error: account/read failed: … unauthorized (401)". The
// window's lines may be cut anywhere.
func refused(text string) bool {
	t := strings.ToLower(strings.Join(strings.Fields(text), ""))
	return strings.Contains(t, "account/readfailed") && (strings.Contains(t, "unauthorized") || strings.Contains(t, "(401)"))
}

func ownLogin(stateDir string) bool { return loginState(stateDir) == loginSandbox }
