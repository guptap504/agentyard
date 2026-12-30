package core

import "github.com/guptap504/agentyard/internal/setup"

// Ads is what the user chose for ads in the browser pane.
type Ads struct {
	Block   bool     `json:"block"`             // off until the user turns it on
	Allowed []string `json:"allowed,omitempty"` // sites where they stay, with those below them
}

const adsPref = "browser.ads"

// Ads is the choice. Block may be on with no ad blocker here, as after it was
// removed in Machines or on a new computer: AdBlocker says.
func (c *Core) Ads() Ads { return Pref(c, adsPref, Ads{}) }

// SetAds keeps the choice.
func (c *Core) SetAds(a Ads) { SetPref(c, adsPref, a) }

// AdBlocker is the folder of the ad blocker that the browser is to start
// with, "" for none. Like BrowserInstalled it's quick.
func (c *Core) AdBlocker() string {
	if !c.Ads().Block {
		return ""
	}
	dir, _ := c.b.AdBlockerInstalled()
	return dir
}

// InstallAdBlocker downloads the ad blocker onto this machine and checks that
// it works here, unless it's there; say gets each step. It blocks.
func (c *Core) InstallAdBlocker(say func(string)) error {
	if _, ok := c.b.AdBlockerInstalled(); ok {
		return nil
	}
	return c.InstallVersion("", setup.AdBlocker, "", say)
}
