package app

import "maps"

// Place is whose files an agent's editor shows: its project's folder, or what
// the user looks at in its place, which is read only.
type Place struct {
	Agent string
	Look  string // another branch or worktree (vcs.Look); "" the folder
	Name  string // how that's called: "login-form", "the worktree login-fix"
}

// Title names it: the agent, for its folder.
func (p Place) Title() string {
	if p.Look != "" {
		return p.Name
	}
	return p.Agent
}

// Place is what the agent's editor shows. It follows it.
func (a *App) Place(agent string) Place { return placeOf(a.places.Get(), agent) }

// PeekPlace is Place without following it.
func (a *App) PeekPlace(agent string) Place { return placeOf(a.places.Peek(), agent) }

func placeOf(m map[string]Place, agent string) Place {
	if p, ok := m[agent]; ok {
		return p
	}
	return Place{Agent: agent}
}

// LookAt has the agent's editor show p; its folder's files, and what isn't
// saved in them, stay as they are meanwhile.
func (a *App) LookAt(p Place) {
	if a.PeekPlace(p.Agent) == p {
		return
	}
	m := maps.Clone(a.places.Peek())
	if p.Look == "" {
		delete(m, p.Agent)
	} else {
		m[p.Agent] = p
	}
	a.places.Set(m)
}
