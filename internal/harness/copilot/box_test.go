package copilot

import (
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// Copilot's boxes as Rex and tmux captured them (1.0.129 on wtt), colours
// and all.
func TestReadBox(t *testing.T) {
	top := "\x1b[0m\x1b[38;2;129;139;152m╻\x1b[0m\x1b[38;2;20;27;34m" + strings.Repeat("▄", 79) + "\x1b[0m\r"
	bot := "\x1b[0m\x1b[38;2;129;139;152m╹\x1b[0m\x1b[38;2;20;27;34m" + strings.Repeat("▀", 79) + "\x1b[0m\r"
	foot := " \x1b[0m\x1b[1m\x1b[38;2;145;152;161m←\x1b[0m open sidebar · Interactive · Allow All · / commands\r"
	// An earlier prompt in the scrollback: half blocks with no corner.
	past := strings.Repeat("▄", 80) + "\n ❯ ping-one        15:43\n" + strings.Repeat("▀", 80)
	half := func(line string) string {
		return strings.Join([]string{past, "pong one", " /tmp/.../ws  Run on: This computer", top, line, bot, foot}, "\n")
	}
	rule := strings.Repeat("─", 80)
	tmux := func(line string) string {
		return strings.Join([]string{"pong one", rule, line, rule, " shift+tab mode"}, "\n")
	}
	const empty = "\x1b[0m\x1b[38;2;129;139;152m┃\x1b[0m\x1b[48;2;20;27;34m  \x1b[77X\x1b[77C\x1b[0m\r"
	const typed = "\x1b[0m\x1b[38;2;129;139;152m┃\x1b[0m\x1b[48;2;20;27;34m abc\x1b[75X\x1b[75C\x1b[0m\r"
	for _, c := range []struct {
		name, capture string
		row, col      int
		want          harness.Box
	}{
		{"half empty", half(empty), 7, 3, harness.Box{State: harness.BoxEmpty}},
		{"half empty, cursor elsewhere", half(empty), 7, 9, harness.Box{State: harness.BoxNone}},
		{"half typed", half(typed), 7, 6, harness.Box{State: harness.BoxText, Text: "abc"}},
		{"half placeholder", half("┃ \x1b[2mAsk anything\x1b[0m"), 7, 3, harness.Box{State: harness.BoxEmpty, Hint: "Ask anything"}},
		{"half two lines", strings.Replace(half(typed), bot, "┃ def\n"+bot, 1), 0, 0, harness.Box{State: harness.BoxText, Text: "abc / def"}},
		{"half with a sidebar's edge", half("┃ abc                 ┃"), 7, 6, harness.Box{State: harness.BoxText, Text: "abc"}},
		{"tmux empty", tmux("❯ "), 3, 3, harness.Box{State: harness.BoxEmpty}},
		{"tmux typed", tmux("❯ hello"), 3, 8, harness.Box{State: harness.BoxText, Text: "hello"}},
		{"only the scrollback's", past + "\n" + foot, 0, 0, harness.Box{State: harness.BoxNone}},
		{"a dialog", strings.Join([]string{rule, " Allow this tool?", " 1. Yes", rule}, "\n"), 0, 0, harness.Box{State: harness.BoxNone}},
	} {
		got := ReadBox(c.capture, 0, c.row, c.col)
		if got.State != c.want.State || got.Text != c.want.Text || got.Hint != c.want.Hint {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
