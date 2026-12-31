package ui

import (
	"slices"
	"testing"
)

func TestOwnWindows(t *testing.T) {
	ws := []Window{{ID: "1", Label: "web/review"}, {ID: "2", Label: "npm run dev"}, {ID: "3", Label: "agent"}, {ID: "4", Label: "web/notes"}}
	for _, c := range []struct {
		own, agent string
		subs, want []string
	}{
		{"3", "web", []string{"web/review"}, []string{"3", "2", "4"}}, // web/notes is a shell somebody called that
		{"3", "web@devbox", []string{"web/review@devbox", "web/notes@devbox"}, []string{"3", "2"}},
		{"1", "web/review", nil, []string{"1"}},
		{"", "web/review@devbox", nil, nil},
		{"3", "web", nil, []string{"3", "1", "2", "4"}},
	} {
		var got []string
		for _, w := range OwnWindows(ws, c.own, c.agent, c.subs) {
			got = append(got, w.ID)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s with %v: %v, not %v", c.agent, c.subs, got, c.want)
		}
	}
}
