package opencode

import "testing"

// OpenCode's list is one provider/model a line; other lines are skipped,
// and a provider agentyard knows is named by its label.
func TestParseModels(t *testing.T) {
	ms, err := parseModels([]byte("opencode/big-pickle\nopencode-go/deepseek-v4-pro\nsome notice here\nanthropic/claude-sonnet-5-5\n"))
	if err != nil || len(ms) != 3 {
		t.Fatalf("%+v %v", ms, err)
	}
	if ms[1].ID != "opencode-go/deepseek-v4-pro" || ms[1].Label != "deepseek-v4-pro" || ms[1].Detail != "OpenCode Zen (and Go)" {
		t.Errorf("opencode-go: %+v", ms[1])
	}
	if _, err := parseModels([]byte("\n")); err == nil {
		t.Error("an empty list is an error that says how to sign in")
	}
}
