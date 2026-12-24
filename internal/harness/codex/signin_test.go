package codex

import "testing"

func TestRefused(t *testing.T) {
	for text, want := range map[string]bool{
		// Codex 0.99's, as a real window showed it.
		"Error: account/read failed: account/read failed: workspace routing discovery una uthorized (401) (code -32603)": true,
		"Error: account/read failed: connection refused":                                                                 false,
		"tool said unauthorized (401)":                                                                                   false,
		"":                                                                                                               false,
	} {
		if refused(text) != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}
