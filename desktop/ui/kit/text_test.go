package kit

import "testing"

func TestVisible(t *testing.T) {
	for in, want := range map[string]string{
		"plain\n\ttext é 日本": "plain\n\ttext é 日本",
		"rm \u202exyz":       "rm ‹U+202E›xyz",
		"a\u200bb\x1b[2J":    "a‹U+200B›b‹U+001B›[2J",
		"tag\U000e0041":      "tag‹U+E0041›",
		"👩\u200d💻 done":      "👩\u200d💻 done",
		"over\rwritten":      "over‹U+000D›written",
	} {
		if got := Visible(in); got != want {
			t.Errorf("Visible(%q) = %q, want %q", in, got, want)
		}
	}
}
