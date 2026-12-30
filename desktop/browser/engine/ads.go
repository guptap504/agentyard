package main

import (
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
	adsPage = -2
	adsURL  = "chrome-extension://" + adblock.ID + "/manifest.json"
	adsDone = "agentyard: done "
	adsLost = "agentyard: failed "
)

// ads is the engine's part of it.
type ads struct {
	dir     string   // its folder, "" for none
	allowed []string // the sites that it leaves alone
	open    bool     // the page is there, or coming
	id      int      // the app's number for the last change
	told    int      // how often it was told: only the last answer counts
	tries   int
	up      bool           // it answered once, or won't
	held    []wire.Command // until then: pages opened before it's there would have their ads
}

// adsHold keeps what the app says until the ad blocker is there.
func (e *engine) adsHold(k wire.Command) bool {
	if !e.ads.open || e.ads.up || k.Do == wire.Quit || k.Do == wire.Allow {
		return false
	}
	e.ads.held = append(e.ads.held, k)
	return true
}

// allow has the ad blocker leave alone the sites hosts, and no others, and
// tells the app once it does.
func (e *engine) allow(id int, hosts []string) {
	if e.ads.dir == "" || e.quitting {
		return
	}
	e.ads.id = id
	e.ads.allowed = append([]string{}, hosts...)
	if e.ads.open {
		e.tellAds() // else it does as the page comes
		return
	}
	e.ads.open, e.ads.tries = true, 0
	e.open(&page{id: adsPage, url: adsURL, w: 10, h: 10, scale: 1}, "")
	time.AfterFunc(10*time.Second, func() { e.post(func() { e.adsUp() }) }) // whatever comes of it, pages do open
}

// tellAds runs once the page is there, and for each change while it is.
func (e *engine) tellAds() {
	p := e.byID[adsPage]
	if p == nil || p.state.URL != adsURL || p.state.Loading {
		return
	}
	e.ads.told++
	n := strconv.Itoa(e.ads.told)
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
	switch n := strconv.Itoa(e.ads.told); title {
	case adsDone + n:
		e.adsOver(p, "")
	case adsLost + n:
		e.adsOver(p, "The ad blocker doesn't answer.")
	}
}

func (e *engine) adsOver(p *page, why string) {
	if e.byID[adsPage] != p {
		return // it was already
	}
	delete(e.byID, adsPage)
	e.ads.open = false
	e.tell(wire.Event{Ev: wire.Allowed, ID: e.ads.id, Text: why})
	e.post(func() {
		if e.pages[p.number] == p {
			c.Call(p.host, c.CefBrowserHost_CloseBrowser, 1)
		}
	})
	e.adsUp()
}

// adsUp does what waited for it.
func (e *engine) adsUp() {
	if e.ads.up {
		return
	}
	e.ads.up = true
	held := e.ads.held
	e.ads.held = nil
	for _, k := range held {
		e.do(k)
	}
}

// adsFailed is when its page didn't load, as the extension isn't there yet.
func (e *engine) adsFailed(p *page) {
	if e.ads.tries++; e.ads.tries > 40 {
		e.adsOver(p, "The ad blocker didn't start.")
		return
	}
	time.AfterFunc(100*time.Millisecond, func() {
		e.post(func() {
			if e.byID[adsPage] == p && !e.quitting {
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
