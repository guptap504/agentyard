package editor

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/vcs"
)

// Another branch, or another worktree of the repo, in the place of the
// project's folder: to look at, whatever the agent does, as it changes
// nothing. The folder's own files stay open, with what isn't saved, and are
// there on the way back.

// view is an agent's tab.
func (e *Editor) view(agent string) {
	ui.DynamicOn(func() app.Place { return e.a.Place(agent) }, func(app.Place) { e.session(agent).view() })
}

// back shows the folder again.
func (e *Editor) back(agent string) { e.lookAt(app.Place{Agent: agent}) }

func (e *Editor) lookAt(at app.Place) {
	e.a.LookAt(at)
	e.session(at.Agent).later(func() { e.session(at.Agent).focus() })
}

// lookStrip says what's on screen, over all of it.
func (x *session) lookStrip() {
	kit.Strip(kit.Info, func() {
		ui.Icon(icon.GitBranch).Style(kit.I14)
		// A long name is cut, and what matters after it isn't.
		ui.Row().Style(kit.Row, kit.Grow, s.MinWidth(0)).Children(func() {
			ui.Text("Looking at "+code.Name(x.at.Name)).Style(kit.One, s.MinWidth(0), s.Shrink(1)).TooltipTruncated()
			ui.Text(": read only").Style(s.NoShrink(true))
		})
		kit.Button(kit.Outline, kit.XS, icon.Undo2, "Back to the folder", func() { x.e.back(x.agent) })
	}).Role(ui.RoleStatus).Label("Looking at " + code.Name(x.at.Name) + ": read only")
}

const aWorktree = "the worktree "

// placeOf is what the editor shows once p is chosen.
func placeOf(agent string, p vcs.Place) app.Place {
	name := p.Name
	if p.Path != "" {
		name = aWorktree + name
	}
	return app.Place{Agent: agent, Look: p.Look, Name: name}
}

// shownPlaces is how many of a kind are listed: a longer list is searched
// further.
const shownPlaces = 200

// pickLook is the list of what there is to look at in the repo of the agent
// on screen.
func (e *Editor) pickLook() {
	a := e.a
	var got struct {
		agent string
		ps    []vcs.Place
		more  bool
		ready bool
		err   string
	}
	turn := ui.NewSignal(0) // got changed
	changed := func() { turn.Set(turn.Peek() + 1) }
	ui.Watch(a.Branches.Get, func(open, _ bool) {
		if !open {
			return
		}
		agent := app.MainOf(a.View.Peek().Agent)
		if got.agent != agent {
			got.agent, got.ps, got.more, got.ready = agent, nil, false, false
		}
		got.err = ""
		changed()
		type places struct {
			ps   []vcs.Place
			more bool
		}
		app.Go(a, func() (places, error) {
			ps, more, err := a.Core.Places(agent)
			return places{ps, more}, err
		}, func(p places, err error) {
			if got.agent != agent {
				return
			}
			if err != nil {
				got.ps, got.err = nil, code.Text(err.Error())
			} else {
				got.ps, got.more, got.err = p.ps, p.more, ""
			}
			got.ready = true
			changed()
		})
	})
	pick := kit.Pick{Label: "Look at another branch", Placeholder: "Look at a branch or a worktree…", Groups: func(q string) []kit.PickGroup {
		turn.Get()
		words := strings.Fields(strings.ToLower(q))
		has := func(text string) bool {
			for _, w := range words {
				if !strings.Contains(strings.ToLower(text), w) {
					return false
				}
			}
			return true
		}
		now := a.Place(got.agent)
		out := []kit.PickGroup{}
		if now.Look != "" && has("back to the project's folder") {
			out = append(out, kit.PickGroup{Items: []kit.PickItem{{ID: "back", Title: "Back to the project's folder", Icon: icon.Undo2, Run: func() { e.back(now.Agent) }}}})
		}
		groups := []kit.PickGroup{{Title: "Worktrees"}, {Title: "Branches"}, {Title: "Branches of remotes, as last fetched"}}
		for _, p := range got.ps {
			at := placeOf(got.agent, p)
			it := kit.PickItem{ID: p.Look, Title: code.Name(p.Name), Icon: icon.GitBranch, Run: func() { e.lookAt(at) }}
			if at == now {
				it.Mark = "on screen"
			}
			g := &groups[1]
			switch {
			case strings.HasPrefix(p.Look, "refs/remotes/"):
				g = &groups[2]
			case p.Path != "":
				g, it.Icon = &groups[0], icon.Folder
				it.Detail = code.Name(p.Path)
				if p.Branch != "" {
					it.Detail = "on " + code.Name(p.Branch) + " · " + it.Detail
				}
				if p.Why != "" {
					it.Detail = "can't be shown: " + code.Text(p.Why)
					it.Run = func() {
						a.Toast(ui.Toast{ID: "look:" + at.Agent, Type: "warning", Title: "Can't look at the worktree " + code.Short(p.Name), Description: code.Text(p.Why) + "."})
					}
				}
			}
			if len(g.Items) < shownPlaces && has(p.Name+" "+p.Branch+" "+p.Path) {
				g.Items = append(g.Items, it)
			}
		}
		for _, g := range groups {
			if len(g.Items) > 0 {
				out = append(out, g)
			}
		}
		return out
	}, EmptyOf: func() string {
		turn.Get()
		switch {
		case got.err != "":
			return got.err
		case !got.ready:
			return "Reading the branches…"
		case len(got.ps) == 0:
			return "There's no branch to look at here yet."
		}
		return "No branch matches."
	}, Footer: func() {
		ui.Text("↵ look at it, read only: the agent isn't disturbed")
		ui.Spacer()
		ui.Text(func() string {
			if turn.Get(); got.more {
				return "only the first " + kit.Thousands(vcs.MaxPlaces)
			}
			return ""
		})
	}}
	pick.Dialog(a.Branches)
}
