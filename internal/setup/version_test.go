package setup

import "testing"

func TestVersionWord(t *testing.T) {
	for line, want := range map[string]string{
		"2.1.351 (Claude Code)":       "2.1.351",
		"opencode v2.6.6":             "2.6.6",
		"tool-cli 0.17.0":             "0.17.0",
		"1.6.1":                       "1.6.1",
		"GitHub Copilot CLI 1.0.129.": "1.0.129",
		"something else":              "something",
		"":                            "",
	} {
		if got := versionWord(line); got != want {
			t.Errorf("versionWord(%q) = %q, want %q", line, got, want)
		}
	}
}
