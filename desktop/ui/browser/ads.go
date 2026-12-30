package browser

import (
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Ads are blocked by an extension that the engine starts with, once the user
// turned that on: turning it on or off starts the engine again, and with it
// the open pages. Sites where ads stay need no new start. Agents' own pages,
// which are private ones to Chromium, aren't filtered.

// blocks says whether ads are blocked now.
func (b *browser) blocks() bool { return b.a.Core.AdBlocker() != "" }

// adItems are the menu's.
func (t *tabs) adItems() []kit.MenuItem {
	b := t.b
	if b.getting {
		return []kit.MenuItem{{Text: "Getting the ad blocker…", Disabled: true}}
	}
	on := b.blocks()
	out := []kit.MenuItem{{Text: "Block ads", Checked: on, Run: func() { b.blockAds(!on) }}}
	if x := t.shown.Peek(); on && x != nil && x.proxy == "" {
		if h := host(x.at.Peek().URL); h != "" {
			out = append(out, kit.MenuItem{Text: "Allow ads on " + cut(h, 60), Checked: allowed(b.a.Core.Ads().Allowed, h), Run: func() { b.allowAds(x, h) }})
		}
	}
	return out
}

const adsToast = "ads"

// blockAds turns it on or off, and gets the ad blocker first if it isn't here.
func (b *browser) blockAds(on bool) {
	if b.getting {
		return
	}
	set := func() {
		b.restart(map[bool]string{true: "Block ads?", false: "Stop blocking ads?"}[on], map[bool]string{true: "Block", false: "Stop blocking"}[on], func() {
			ads := b.a.Core.Ads()
			ads.Block = on
			b.a.Core.SetAds(ads)
		})
	}
	if !on {
		set()
		return
	}
	b.getting = true
	say := func(step string) {
		if b.getting {
			b.a.Toast(ui.Toast{ID: adsToast, Title: "Getting the ad blocker", Description: step, Timeout: -1})
		}
	}
	app.Go(b.a, func() (struct{}, error) {
		return struct{}{}, b.a.Core.InstallAdBlocker(func(step string) { b.a.Post(func() { say(step) }) })
	}, func(_ struct{}, err error) {
		b.getting = false
		b.a.CloseToast(adsToast)
		if err != nil {
			b.a.Fail("Getting the ad blocker", err)
			return
		}
		set()
	})
	say("uBlock Origin Lite, from its own page on GitHub.")
}

// restart does change, which the engine is to start with, and loads the open
// pages again. It asks first when that loses something.
func (b *browser) restart(title, action string, change func()) {
	do := func() {
		change()
		for _, x := range slices.Clone(b.pages) {
			if x.t != nil {
				b.free(x.t)
			}
		}
		b.a.Engine().Restart()
		b.update()
	}
	var typed []*tab
	loads := 0
	for _, x := range b.pages {
		if loads += x.loads; x.t != nil && x.t.proxy == "" && x.t.at.Peek().Edited {
			typed = append(typed, x.t)
		}
	}
	lost := []string{"The open pages load again."}
	if len(typed) > 0 {
		lost = append(lost, unsent(typed)+", which is lost.")
	}
	if loads > 0 {
		lost = append(lost, kit.Plural(loads, "download")+" under way "+map[bool]string{true: "ends", false: "end"}[loads == 1]+".")
	}
	if len(lost) == 1 {
		do()
		return
	}
	b.a.Confirm(app.Confirm{Title: title, Body: strings.Join(lost, " "), Action: action, Danger: true, Run: do})
}

// allowAds has ads on a site, or not any more, and loads the page again.
func (b *browser) allowAds(t *tab, site string) {
	do := func() {
		ads := b.a.Core.Ads()
		if allowed(ads.Allowed, site) {
			ads.Allowed = slices.DeleteFunc(slices.Clone(ads.Allowed), func(s string) bool { return under(site, s) })
		} else {
			ads.Allowed = append(slices.Clone(ads.Allowed), site)
		}
		b.a.Core.SetAds(ads)
		b.a.Engine().AllowAds(ads.Allowed, func(err error) {
			if err != nil {
				b.a.Fail("Changing where ads are blocked", err)
				return
			}
			if x := t.live.Peek(); x != nil && !x.over && host(t.at.Peek().URL) == site {
				x.Reload(false)
			}
		})
	}
	if !t.at.Peek().Edited {
		do()
		return
	}
	b.a.Confirm(app.Confirm{Title: "Load the page again?", Body: unsent([]*tab{t}) + ", which is lost.", Action: "Load again", Danger: true, Run: do})
}

// host is the site of an address as people name it, "" for what has none.
func host(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

func allowed(sites []string, site string) bool {
	return slices.ContainsFunc(sites, func(s string) bool { return under(site, s) })
}

// under says whether site is of, or one below it.
func under(site, of string) bool { return site == of || strings.HasSuffix(site, "."+of) }
