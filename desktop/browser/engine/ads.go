package main

import (
	"cmp"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/internal/adblock"
)

// The ad blocker is an extension, uBlock Origin Lite, that Chromium loads as it
// starts. Its settings are its own: it's told of them from a page of the
// extension's, which nobody sees, as its own pages do. The manifest is one that
// has no scripts and that every version has.
const (
	adsURL  = "chrome-extension://" + adblock.ID + "/manifest.json"
	adsDone = "agentyard: done "
	adsLost = "agentyard: failed "
)

// ads is the engine's part of it. It has other settings in every place.
type ads struct {
	dir     string   // its folder, "" for none
	allowed []string // the sites that it leaves alone
	id      int      // the app's number for the last change
	why     string   // what went wrong with that
}

// adsIn is the ad blocker in a place.
type adsIn struct {
	place *place
	page  int  // the number of its page there
	open  bool // the page is there, or coming
	asked bool // the app waits for what comes of its last change
	told  int  // how often it was told: only the last answer counts
	tries int
}

// allow has the ad blocker leave alone the sites hosts, and no others, and
// tells the app once it does.
func (e *engine) allow(id int, hosts []string) {
	if e.ads.dir == "" || e.quitting {
		return
	}
	e.ads.id, e.ads.why = id, ""
	e.ads.allowed = append([]string{}, hosts...)
	e.place("")
	for _, x := range e.places {
		if x.there { // it's told as the others come
			x.ads.asked = true
			e.adsIn(x)
		}
	}
}

// adsIn tells the ad blocker in a place what to do.
func (e *engine) adsIn(x *place) {
	if x.ads.open {
		e.tellAds(&x.ads) // else it does as the page comes
		return
	}
	x.ads.open, x.ads.tries = true, 0
	e.open(&page{id: x.ads.page, url: adsURL, w: 10, h: 10, scale: 1, profile: x.name, ads: &x.ads}, "")
	time.AfterFunc(10*time.Second, func() { e.post(func() { e.ready(x) }) }) // whatever comes of it, pages do open
}

// tellAds runs once the page is there, and for each change while it is.
func (e *engine) tellAds(x *adsIn) {
	p := e.byID[x.page]
	if p == nil || p.state.URL != adsURL || p.state.Loading {
		return
	}
	x.told++
	n := strconv.Itoa(x.told)
	b, _ := json.Marshal(map[string]any{"what": "setFilteringModeDetails",
		"modes": map[string][]string{"none": e.ads.allowed, "basic": {}, "optimal": {"all-urls"}, "complete": {}}})
	// It answers once its worker is up, which may take a moment.
	script := `(async () => { for (let i = 0; i < 50; i++) { try { if (await chrome.runtime.sendMessage(` + string(b) + `)) { document.title = "` + adsDone + n + `"; return } } catch {}
await new Promise(r => setTimeout(r, 100)) } document.title = "` + adsLost + n + `" })()`
	if f := c.Call(p.browser, c.CefBrowser_GetMainFrame); f != 0 {
		c.WithString(script, func(s c.P) { c.WithString(adsURL, func(u c.P) { c.Call(f, c.CefFrame_ExecuteJavaScript, s, u, 1) }) })
		c.Release(f)
	}
}

// adsTitled is the page's answer.
func (e *engine) adsTitled(p *page, title string) {
	switch n := strconv.Itoa(p.ads.told); title {
	case adsDone + n:
		e.adsOver(p, "")
	case adsLost + n:
		e.adsOver(p, "The ad blocker doesn't answer.")
	}
}

func (e *engine) adsOver(p *page, why string) {
	x := p.ads
	if e.byID[x.page] != p {
		return // it was already
	}
	delete(e.byID, x.page)
	x.open = false
	if x.asked {
		x.asked, e.ads.why = false, cmp.Or(e.ads.why, why)
		waits := false
		for _, o := range e.places {
			waits = waits || o.ads.asked
		}
		if !waits {
			e.tell(wire.Event{Ev: wire.Allowed, ID: e.ads.id, Text: e.ads.why})
		}
	}
	e.post(func() {
		if e.pages[p.number] == p {
			c.Call(p.host, c.CefBrowserHost_CloseBrowser, 1)
		}
	})
	e.ready(x.place)
}

// adsFailed is when its page didn't load, as the extension isn't there yet.
func (e *engine) adsFailed(p *page) {
	x := p.ads
	if x.tries++; x.tries > 40 {
		e.adsOver(p, "The ad blocker didn't start.")
		return
	}
	time.AfterFunc(100*time.Millisecond, func() {
		e.post(func() {
			if e.byID[x.page] == p && !e.quitting {
				p.state.URL = ""
				c.WithString(adsURL, func(u c.P) {
					if f := c.Call(p.browser, c.CefBrowser_GetMainFrame); f != 0 {
						c.Call(f, c.CefFrame_LoadUrl, u)
						c.Release(f)
					}
				})
			}
		})
	})
}

// anAd is an address that the ad blocker's lists have, by any of a few old
// rules of theirs, and where nothing is.
const anAd = "http://127.0.0.1:1/adhandler/ad-server.js/ad.html?ad_pos=1"

// blockedByClient is Chromium's error for what an extension stopped.
const blockedByClient = -20

func isAd(url string) bool { return strings.HasPrefix(url, anAd) }
