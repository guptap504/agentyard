package codex

import "testing"

// Codex's catalog is JSON; hidden models aren't offered.
func TestParseModels(t *testing.T) {
	ms, err := parseModels([]byte(`{"models":[{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","description":"Most capable.","visibility":"list"},{"slug":"old","visibility":"hide"},{"slug":"bare","visibility":"list"}]}`))
	if err != nil || len(ms) != 2 || ms[0].ID != "gpt-6.3-astra" || ms[0].Label != "GPT-6.3-Astra" || ms[0].Detail != "Most capable." || ms[1].Label != "bare" {
		t.Fatalf("%+v %v", ms, err)
	}
	if _, err := parseModels([]byte("Error: not logged in")); err == nil {
		t.Error("not JSON")
	}
}
