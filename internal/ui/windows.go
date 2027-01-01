package ui

import "github.com/guptap504/agentyard/internal/config"

// OwnWindows are agent's of the windows of its session, which it shares with
// its subagents: a subagent has its own window (own) alone, and an agent all
// but its subagents', which are called by their addresses. subs are the
// addresses of those it has. Its own comes first: a restart gives it a new
// window, which Rex puts last.
func OwnWindows(ws []Window, own, agent string, subs []string) []Window {
	others := map[string]bool{}
	for _, x := range subs {
		if a, err := config.ParseAddress(x); err == nil {
			others[a.There()] = true
		}
	}
	out := make([]Window, 0, len(ws))
	for _, w := range ws {
		switch {
		case w.ID == own:
			out = append([]Window{w}, out...)
		case config.SubOf(agent) == "" && !others[w.Label] && !others[config.FirstOf(w.Label)]:
			out = append(out, w)
		}
	}
	return out
}
