package wire

// Prompt is an agent's screen, and with Shown, a prompt on it that waits for
// the user's answer.
type Prompt struct {
	Lines []string `json:"lines"`
	Shown string   `json:"shown,omitempty"`
}

// PromptAnswer is the user's answer to the prompt Shown: a Key, such as enter
// or up, or a Text.
type PromptAnswer struct {
	Agent string `json:"agent"`
	Shown string `json:"shown"`
	Key   string `json:"key,omitempty"`
	Text  string `json:"text,omitempty"`
}
