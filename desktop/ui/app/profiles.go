package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"slices"

	"github.com/guptap504/agentyard/desktop/core"
)

// The pages that the user opens in the agents' browsers share their cookies,
// sign-ins and history, unless the user gives an agent's browser a profile of
// its own. That's this app's to know: the browser runs here, wherever the
// agent does, and no agent can change it.

// ownBrowser is a profile of its own. ID is random, so that an agent added
// under the name of one that was removed never has its sign-ins.
type ownBrowser struct {
	ID  string `json:"id"`
	Off bool   `json:"off,omitempty"` // it has the shared one for now
}

func (a *App) ownBrowsers() map[string]ownBrowser {
	return core.Pref(a.Core, "own-browser", map[string]ownBrowser{})
}

func (a *App) setOwnBrowsers(m map[string]ownBrowser) {
	core.SetPref(a.Core, "own-browser", m)
	for _, f := range a.Features {
		if f.Profiles != nil {
			f.Profiles()
		}
	}
}

// CanOwnBrowser says that this computer can have the browser, so that there's
// something to choose.
func (a *App) CanOwnBrowser() bool { return !errors.Is(a.Engine().Ready(), ErrNoBrowser) }

// BrowserProfile is the name of the profile that an agent's browser has to
// itself, "" for the shared one.
func (a *App) BrowserProfile(agent string) string {
	if x := a.ownBrowsers()[agent]; !x.Off {
		return x.ID
	}
	return ""
}

// BrowserProfiles are the names of all that are kept, in use or not.
func (a *App) BrowserProfiles() []string {
	var out []string
	for _, x := range a.ownBrowsers() {
		out = append(out, x.ID)
	}
	slices.Sort(out)
	return out
}

// OwnBrowser says that a profile of the agent's own is kept, in use or not.
func (a *App) OwnBrowser(agent string) bool { return a.ownBrowsers()[agent].ID != "" }

// SetOwnBrowser gives an agent's browser a profile of its own, or the shared
// one again; its own is kept then, for when it's to have it back.
func (a *App) SetOwnBrowser(agent string, on bool) {
	m := a.ownBrowsers()
	x, had := m[agent]
	if on == (had && !x.Off) {
		return
	}
	if x.Off = !on; !had {
		b := make([]byte, 16)
		_, _ = rand.Read(b) // it never fails
		x.ID = hex.EncodeToString(b)
	}
	m[agent] = x
	if a.PeekAgent(agent) == nil { // just added: the list hasn't it yet
		if a.awaited == nil {
			a.awaited = map[string]bool{}
		}
		a.awaited[agent] = true
	}
	a.setOwnBrowsers(m)
}

// ForgetBrowser drops the profile of an agent that was removed.
func (a *App) ForgetBrowser(agent string) {
	a.forgetBrowsers(func(x string) bool { return x == agent })
}

// ForgetBrowsers drops the profiles of the agents that aren't known any more.
func (a *App) ForgetBrowsers(known func(agent string) bool) {
	for x := range a.awaited {
		if a.PeekAgent(x) != nil {
			delete(a.awaited, x)
		}
	}
	a.forgetBrowsers(func(x string) bool { return !a.awaited[x] && !known(x) })
}

func (a *App) forgetBrowsers(gone func(string) bool) {
	m := a.ownBrowsers()
	n := len(m)
	maps.DeleteFunc(m, func(x string, _ ownBrowser) bool { return gone(x) })
	if len(m) < n {
		a.setOwnBrowsers(m)
	}
}
