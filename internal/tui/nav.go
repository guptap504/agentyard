package tui

import (
	"fmt"
	"strings"
)

// Window is one window of an agent's Rex session: the agent's own
// (Claude), a shell, an editor…
type Window struct {
	ID     string
	Label  string
	Active bool // the session's active window
}

// Look is what the dashboard shows of an agent's session: its windows and
// the last lines of one of them.
type Look struct {
	Windows []Window
	Window  string   // the ID of the window read
	Lines   []string // its last lines, as text
}

// Spot is a place to attach to: an agent and one of its windows (by ID or
// label; "" is the agent's own window).
type Spot struct {
	Agent, Window string
}

// AttachRequest is what `smolmesh attach` is asked to show.
type AttachRequest struct {
	Spot
	Shell bool // open a new shell window in the agent's VM and show it
}

// Actions a key after the attach prefix asks for. smolmesh attach does
// them without coming back to the dashboard.
const (
	ActNextWindow = "next-window"
	ActPrevWindow = "prev-window"
	ActWindowN    = "window-" // + 1…9
	ActShell      = "new-shell"
	ActNextAgent  = "next-agent"
	ActPrevAgent  = "prev-agent"
	ActAttention  = "attention"
	ActLast       = "last"
	ActPick       = "pick"
	ActDetach     = "detach"
)

// AttachKey is a key that works after the prefix while attached.
type AttachKey struct {
	Keys   []string // as rexattach names them: "n", "right", "tab"…
	Action string
	Doc    string
}

// AttachKeys is the attach key map, after the prefix (ctrl-] by
// default). Windows go across (n/p, h/l, ←/→) as tabs do; agents go down
// the list (j/k, ↓/↑) as on the dashboard. Bare keys are never taken:
// Claude Code, shells and editors keep every key but the prefix and the
// detach key.
var AttachKeys = []AttachKey{
	{[]string{"n", "l", "right"}, ActNextWindow, "next window of this agent"},
	{[]string{"p", "h", "left"}, ActPrevWindow, "previous window"},
	{[]string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}, ActWindowN, "window 1–9"},
	{[]string{"c"}, ActShell, "new shell in this agent's VM"},
	{[]string{"j", "down"}, ActNextAgent, "next running agent"},
	{[]string{"k", "up"}, ActPrevAgent, "previous running agent"},
	{[]string{"a"}, ActAttention, "next agent that needs you (blocked, or a task held for you)"},
	{[]string{"tab"}, ActLast, "back to where you just were"},
	{[]string{"g", "space", "?"}, ActPick, "go to: every agent and window, with a preview"},
	{[]string{"d"}, ActDetach, "detach (as ctrl-\\ does)"},
}

// AttachBindings is AttachKeys as rexattach's key → action map.
func AttachBindings() map[string]string {
	m := map[string]string{}
	for _, k := range AttachKeys {
		for _, name := range k.Keys {
			a := k.Action
			if a == ActWindowN {
				a += name
			}
			m[name] = a
		}
	}
	return m
}

// keyLabel is how a key list reads in help: "n l →".
func keyLabel(keys []string) string {
	if len(keys) == 9 && keys[0] == "1" {
		return "1–9"
	}
	var out []string
	for _, k := range keys {
		switch k {
		case "right":
			k = "→"
		case "left":
			k = "←"
		case "up":
			k = "↑"
		case "down":
			k = "↓"
		}
		out = append(out, k)
	}
	return strings.Join(out, " ")
}

// AttachHelp is the attach key map as lines for people, for a given prefix
// and detach key.
func AttachHelp(prefix, detach string) []string {
	out := []string{fmt.Sprintf("While attached, %s then:", prefix)}
	for _, k := range AttachKeys {
		out = append(out, fmt.Sprintf("  %-9s %s", keyLabel(k.Keys), k.Doc))
	}
	out = append(out, fmt.Sprintf("  %-9s types %s itself", prefix, prefix),
		fmt.Sprintf("%s alone detaches: back to the dashboard (or the shell you ran attach from).", detach))
	return out
}

// PrefixTitle is the terminal title while attach waits for the key after
// the prefix.
func PrefixTitle(prefix string) string {
	return "smolmesh: " + prefix + " … n/p window · j/k agent · c shell · g go to · tab last · esc cancels"
}
