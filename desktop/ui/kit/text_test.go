package kit

import (
	"strings"
	"testing"
	"time"
)

func TestVisible(t *testing.T) {
	n := strings.Repeat
	for in, want := range map[string]string{
		"plain\n\ttext é 日本": "plain\n\ttext é 日本",
		"rm \u202exyz":       "rm ‹U+202E›xyz",
		"a\u200bb\x1b[2J":    "a‹U+200B›b‹U+001B›[2J",
		"tag\U000e0041":      "tag‹U+E0041›",
		"👩\u200d💻 done":      "👩\u200d💻 done",
		"over\rwritten":      "over‹U+000D›written",
		"❤\ufe0f 1\ufe0f\u20e3 ❤\ufe0f\u200d🔥": "❤\ufe0f 1\ufe0f\u20e3 ❤\ufe0f\u200d🔥",
		// Data in what doesn't show, which the agent reads all the same.
		"a\U000e0101\U000e0102": "a‹U+E0101›‹U+E0102›",
		"👍\ufe0f\ufe0e\ufe0f":   "👍\ufe0f‹U+FE0E›‹U+FE0F›",
		"👍\u200d\u200d":         "👍\u200d‹U+200D›",
		"x\u3164y\u115f\u034f":  "x‹U+3164›y‹U+115F›‹U+034F›",
		"x\u2028y\u2800":        "x‹U+2028›y‹U+2800›",
		// What's pushed out of sight.
		"fix it\n\n\n\nok":                   "fix it\n\n\n\nok",
		"fix it" + n("\n", 9999) + "rm":      "fix it\n‹9998 empty lines›\nrm",
		"fix it" + n(" \n\t\n", 50) + "  rm": "fix it\n‹99 empty lines›\n  rm",
		"fix it" + n(" ", 5000) + "rm":       "fix it ‹5000 spaces› rm",
		"fix it" + n("\u00a0", 100) + "rm":   "fix it ‹100 spaces› rm",
		"\n" + n(" ", 80) + "code":           "\n" + n(" ", 80) + "code",
		"end" + n("\n", 100):                 "end\n‹100 empty lines›",
		"end \n":                             "end\n",
		"a" + n("\u0301", 20) + "b":          "a" + n("\u0301", 8) + "‹12 more marks›b",
	} {
		if got := Visible(in); got != want {
			t.Errorf("Visible(%.40q) = %.120q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"a  b\n\n\n\n\n\nc \u200fd\r\n": "a  b\n\n\n\n\n\nc \u200fd\r\n",
		"rm \u202exyz\u2066":            "rm ‹U+202E›xyz‹U+2066›",
		"a" + n("\u0301", 20):           "a" + n("\u0301", 8) + "‹12 more marks›",
	} {
		if got := Calm(in); got != want {
			t.Errorf("Calm(%.40q) = %.120q, want %q", in, got, want)
		}
	}
	began := time.Now()
	Visible(n("a \n\u0301", 4<<20/5))
	Visible(n(" ", 4<<20) + "x")
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("8 MB took %v", d)
	}
}

// What a message says is there to read, whatever it's made of.
func FuzzVisible(f *testing.F) {
	f.Add("a\u202e\n\n\n\n\n\nb   \u0301\xff")
	f.Fuzz(func(t *testing.T, in string) {
		out := Visible(in)
		for _, w := range strings.FieldsFunc(in, func(r rune) bool { return r < 'a' || r > 'z' }) {
			if !strings.Contains(out, w) {
				t.Fatalf("%q shows as %q, without %q", in, out, w)
			}
		}
		if again := Visible(out); len(in) > 0 && len(out) == 0 && strings.TrimSpace(in) != "" {
			t.Fatalf("%q shows as nothing (%q)", in, again)
		}
	})
}

// A command is found by its title as it's written.
func TestMatchPunctuation(t *testing.T) {
	for _, q := range []string{"editor: show", "editor show", "Editor : Show the changes…"} {
		if n := Match(q, "Editor: Show the changes… shop"); n < 1000 {
			t.Errorf("%q: %d", q, n)
		}
	}
	if Match("web shell", "Editor") >= 0 {
		t.Error("anything matches")
	}
}
