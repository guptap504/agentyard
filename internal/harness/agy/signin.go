package agy

import (
	"encoding/json"
	"path/filepath"

	"github.com/guptap504/agentyard/internal/harness"
)

// signIn is agy itself: it has no command for it, and asks at its start
// when it isn't signed in.
func signIn(h harness.HostEnv) harness.SignIn {
	s := harness.SignIn{Args: []string{}, Stays: true, Then: "Sign in with Google on the screen it shows. This closes by itself once you have."}
	settings := filepath.Join(h.Home(), ".gemini", filepath.FromSlash(Settings))
	var st struct {
		Provider string `json:"modelProvider"`
	}
	if b, err := h.ReadFile(settings); err == nil {
		_ = json.Unmarshal(b, &st)
		clear(b)
	}
	if st.Provider == "gemini" {
		s.Instead = "agy is set to use a Gemini API key (modelProvider in " + settings + "), so it has no sign-in. Export GEMINI_API_KEY in your shell's startup files"
	}
	return s
}

func inAgent(string, string) harness.AgentSignIn {
	return harness.AgentSignIn{How: "Sign in with Google on the screen agy shows in its window: open the address it gives, then paste the code back."}
}

func ownLogin(stateDir string) bool { return tokenState(stateDir) == tokenVM }
