package forms

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// maxTold is how many of the changes that need no yes are listed.
const maxTold = 30

// ChangeWords is a change as spec.RepoChange.Short and an agent's Changes
// have it, without mesh.yaml's word for which hosts it may reach.
func ChangeWords(c string) string {
	rest, ok := strings.CutPrefix(c, "egress")
	if !ok {
		return c
	}
	if h, ok := strings.CutPrefix(rest, " +"); ok {
		return "network access to " + h
	}
	if h, ok := strings.CutPrefix(rest, " -"); ok {
		return "no network access to " + h
	}
	return "network" + rest
}

// RepoChanges shows what a project's .agentyard.yaml changes: what waits for
// the user's yes first, whole, old beside new, then what applies anyway. Its
// texts are the agent's, so what they hide is written out.
func RepoChanges(r core.RepoReview) {
	asks := r.Asks()
	ui.Column().Role(ui.RoleList).Label("What it asks for").Style(kit.Wide, s.Gap(12)).Children(func() {
		for _, c := range asks {
			repoChange(c)
		}
	})
	rest := len(r.Changes) - len(asks)
	if rest == 0 {
		return
	}
	kit.Section(nil, "Also changed", "These reach nothing new, so they apply with any start.", func() {
		ui.Column().Role(ui.RoleList).Label("Also changed").Style(kit.Wide, s.Gap(8)).Children(func() {
			n := 0
			for _, c := range r.Changes {
				if c.Widens {
					continue
				}
				if n++; n <= maxTold {
					repoChange(c)
				}
			}
		})
		if rest > maxTold {
			ui.Text("And " + strconv.Itoa(rest-maxTold) + " more.").Style(kit.Small)
		}
	})
}

func repoChange(c core.RepoChange) {
	bar, word := s.BorderColor(s.Palette.Border), "Changed"
	switch {
	case c.Old == "":
		word = "New"
	case c.New == "":
		word = "Taken out"
	}
	if c.Widens {
		bar = s.BorderColor(kit.Amber)
	}
	name := c.Name
	if c.Item != "" {
		name += " " + kit.Visible(c.Item)
	}
	ui.Column().Role(ui.RoleListItem).Label(word+": "+name).Style(kit.Wide, s.Gap(6), s.PaddingLeft(10), s.BorderWidth(0, 0, 0, 3), s.Radius(0), bar).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(8)).Children(func() {
			ui.Text(name).Style(s.FontSize(14), s.FontWeight(s.Medium), s.MinWidth(0))
			tone := kit.Neutral
			if c.Widens {
				tone = kit.Warn
			}
			kit.Badge(tone, word)
			if c.Why != "" {
				ui.Text(c.Why).Style(kit.Small, s.MinWidth(0))
			}
		})
		old := func(label string) { repoText(label, c.Old, true) }
		switch {
		case c.Old == "":
			repoText("", c.New, false)
		case c.New == "":
			old("Was")
		case len(c.Old)+len(c.New) > 400:
			old("Now")
			repoText("Then", c.New, false)
		default:
			ui.Row().Style(kit.Wide, s.Align(s.Stretch), s.Gap(8)).Children(func() {
				ui.Column().Style(kit.Grow, s.Basis(0)).Children(func() { old("Now") })
				ui.Column().Style(kit.Grow, s.Basis(0)).Children(func() { repoText("Then", c.New, false) })
			})
		}
	})
}

func repoText(label, text string, old bool) {
	look := s.Of(s.Background(kit.AccentHalf))
	if old {
		look = s.Of(look, kit.Muted)
	}
	ui.Column().Style(kit.Wide, s.Gap(2)).Children(func() {
		if label != "" {
			ui.Text(label).Style(kit.Small)
		}
		ui.Column().Style(kit.Wide, s.Padding(6, 10), s.Radius(6), look).Children(func() {
			kit.Long(kit.Visible(text), kit.Wide, kit.Mono, s.FontSize(12), s.FontFeatures("liga=0,calt=0"))
		})
	})
}
