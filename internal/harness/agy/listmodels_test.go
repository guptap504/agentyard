package agy

import "testing"

// agy's list is an ID and a name a line, tab-separated.
func TestParseModels(t *testing.T) {
	ms, err := parseModels([]byte("gemini-4-neon-high\tGemini Neon (High)\nclaude-opus-5-5-low\tClaude Opus 5.5 (Low)\nbare-id\n\nFetching available models...\n"))
	if err != nil || len(ms) != 3 || ms[0].ID != "gemini-4-neon-high" || ms[0].Label != "Gemini Neon (High)" || ms[2].Label != "bare-id" {
		t.Fatalf("%+v %v", ms, err)
	}
	if _, err := parseModels(nil); err == nil {
		t.Error("an empty list says how to sign in")
	}
}
