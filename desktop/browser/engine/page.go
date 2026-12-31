//go:build darwin || windows || linux

package main

import (
	"math"
	"slices"
	"time"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// page is one of Chromium's browsers, painted off screen.
type page struct {
	id      int
	number  int32
	opener  int32 // whose popup it is
	url     string
	browser c.P
	host    c.P

	w, h  int
	scale float64
	shown bool
	hz    int       // the screen's
	sized time.Time // it got its size then, and paints faster (hurry)

	pinch          pinch
	notch, notches int     // the wheel turned so with Ctrl, and the page is asked; how many
	zoomed         float64 // by pinching

	state   wire.State
	told    wire.State
	hover   string
	tip     string
	frames  map[string]int // what watch.js said, by frame
	list    [4]int32       // where the open drop-down is
	of      [2]pictures    // the page's, and its drop-down's
	find    string
	found   bool           // find is at a match
	own     string         // whose page it is, "" for the user's
	profile string         // the place that the user's is in
	ads     *adsIn         // it's the ad blocker's own
	sent    int            // messages of the DevTools protocol
	calls   map[int]int    // the app's number of each that waits
	watch   c.P            // what hears the answers, while it lives
	turned  [2]float64     // by a touchpad, and not given to CEF yet
	console console        // of the document it shows, of an agent's page
	arrival arrival        // Linux
	down    map[int]string // keys that the page was told of by what they type (foreign)
}

func (e *engine) settings(p *page) (window, browser c.P) {
	window = c.New(c.SizeofCefWindowInfo)
	browser = c.New(c.SizeofCefBrowserSettings)
	p.dress(window, browser)
	return window, browser
}

// dress sets how a page is made: painted off screen, by the GPU if it can.
func (p *page) dress(window, browser c.P) {
	if p.w == 0 {
		p.w, p.h, p.scale = 1000, 700, 2 // until it's shown
	}
	c.Set(window, c.CefWindowInfo_WindowlessRenderingEnabled, int32(1))
	c.Set(window, c.CefWindowInfo_SharedTextureEnabled, int32(c.Bool(byGPU)))
	c.Set(window, c.CefWindowInfo_RuntimeStyle, int32(2))                    // CEF_RUNTIME_STYLE_ALLOY: Chrome's own can't be painted off screen
	c.Set(browser, c.CefBrowserSettings_WindowlessFrameRate, int32(60))      // until it's told the screen's (Tick)
	c.Set(browser, c.CefBrowserSettings_BackgroundColor, uint32(0xffffffff)) // pages take white for granted
}

// pace has a page paint so many times a second from now on. Chromium's timer
// begins anew with it, so at a refresh of the screen's it gets in step; it
// drifts after, and where the two cross a scroll stands still at one refresh
// and jumps at the next. CEF could paint when it's told to instead
// (SendExternalBeginFrame), but every page's animations run at half the rate
// then, and Google Maps hardly moves.
func (p *page) pace(hz int) {
	c.Call(p.host, c.CefBrowserHost_SetWindowlessFrameRate, uintptr(hz))
}

// hurry has a page paint in new sizes sooner: it takes a few steps to, and
// someone who drags the window's edge sees each size. Going back at each would
// take longer than it saves.
func (e *engine) hurry(p *page) {
	if p.sized.IsZero() {
		p.pace(240)
	}
	now := time.Now()
	p.sized = now
	time.AfterFunc(200*time.Millisecond, func() {
		e.post(func() {
			if e.byID[p.id] == p && p.sized == now {
				p.sized = time.Time{}
				p.pace(p.hz)
			}
		})
	})
}

func (e *engine) open(p *page, proxy string) {
	context, err := e.context(p, proxy)
	if err != nil {
		e.tell(wire.Event{Ev: wire.Gone, Page: p.id, Text: err.Error()})
		return
	}
	e.coming = append(e.coming, p)
	window, browser := e.settings(p)
	var b c.P
	first := p.url
	if byTools && p.ads == nil {
		first = blank // it goes there once it's watched (watch_linux.go)
	}
	c.WithString(first, func(url c.P) {
		b = c.Fn("cef_browser_host_create_browser_sync", window, e.client, url, browser, 0, context)
	})
	c.Free(window)
	c.Free(browser)
	if b == 0 {
		e.drop(p)
		e.tell(wire.Event{Ev: wire.Gone, Page: p.id, Text: "Chromium couldn't make the page."})
		return
	}
	c.Release(b) // begin kept one
}

// begin is when a page has its number.
func (e *engine) begin(b c.P) {
	number := int32(c.Call(b, c.CefBrowser_GetIdentifier))
	host := c.Call(b, c.CefBrowser_GetHost)
	opener := int32(c.Call(host, c.CefBrowserHost_GetOpenerIdentifier))
	i := slices.IndexFunc(e.coming, func(p *page) bool { return p.opener == opener })
	var p *page
	if i < 0 {
		e.made++
		p = &page{id: e.made, opener: opener, w: 1000, h: 700, scale: 2}
	} else {
		p = e.coming[i]
		e.coming = slices.Delete(e.coming, i, i+1)
	}
	p.hz = 60
	p.number, p.browser, p.host, p.frames = number, c.AddRef(b), host, map[string]int{}
	e.pages[number], e.byID[p.id] = p, p
	if p.own != "" || byTools {
		p.watch = c.Call(host, c.CefBrowserHost_AddDevToolsMessageObserver, c.AddRef(e.tools))
	}
	if p.own != "" {
		p.send("Log.enable", nil) // for its console (failed)
	}
	e.looks(p)
	e.watches(p)
	if !p.shown {
		c.Call(host, c.CefBrowserHost_WasHidden, 1)
	}
	if e.quitting {
		c.Call(host, c.CefBrowserHost_CloseBrowser, 1)
	}
}

func (e *engine) drop(p *page) {
	e.coming = slices.DeleteFunc(e.coming, func(x *page) bool { return x == p })
}

// end is when it's closed.
func (e *engine) end(p *page) {
	delete(e.pages, p.number)
	if e.byID[p.id] == p {
		delete(e.byID, p.id)
	}
	for id, q := range e.questions {
		if q.page == p {
			c.Release(q.callback)
			delete(e.questions, id)
		}
	}
	for url, ps := range e.icons {
		e.icons[url] = slices.DeleteFunc(ps, func(x *page) bool { return x == p })
	}
	p.of[0].free()
	p.of[1].free()
	if p.id > 0 {
		e.tell(wire.Event{Ev: wire.Closed, Page: p.id})
	}
	c.Release(p.watch, p.host, p.browser)
	if e.quitting && len(e.pages) == 0 {
		c.Fn("cef_quit_message_loop")
	}
}

// changed tells the app of the page's state, if it's another.
func (e *engine) changed(p *page) {
	p.state.Audible, p.state.Edited, p.state.InText = false, false, false
	for _, v := range p.frames {
		p.state.Audible = p.state.Audible || v&sounds != 0
		p.state.Edited = p.state.Edited || v&edited != 0
		p.state.InText = p.state.InText || v&writes != 0
	}
	if p.state == p.told || p.arriving() || p.id < 0 {
		return
	}
	p.told = p.state
	s := p.state
	e.tell(wire.Event{Ev: wire.Changed, Page: p.id, State: &s})
}

func (p *page) frame(f func(frame c.P)) {
	if x := c.Call(p.browser, c.CefBrowser_GetMainFrame); x != 0 {
		f(x)
		c.Release(x)
	}
}

// A page in Chromium's zoom levels: each is a fifth more.
func level(factor float64) float64 { return math.Log(factor) / math.Log(1.2) }

var edits = map[string]uintptr{
	"undo": c.CefFrame_Undo, "redo": c.CefFrame_Redo, "cut": c.CefFrame_Cut, "copy": c.CefFrame_Copy, "paste": c.CefFrame_Paste,
	"paste_plain": c.CefFrame_PasteAndMatchStyle, "select_all": c.CefFrame_SelectAll,
}

// nowhere is a cef_range_t that means none.
const nowhere = uint32(math.MaxUint32)

func (e *engine) do(k wire.Command) {
	if e.holds(k) || e.hold(k) {
		return
	}
	switch k.Do {
	case wire.Open:
		if !e.quitting {
			e.open(&page{id: k.Page, url: k.URL, w: k.W, h: k.H, scale: k.Scale, own: k.Own, profile: k.Profile}, k.Proxy)
		}
		return
	case wire.Dark:
		e.look(k.On)
		return
	case wire.Answer:
		e.answer(k)
		return
	case wire.Cancel:
		if d := e.downloads[k.ID]; d != 0 {
			c.Call(d, c.CefDownloadItemCallback_Cancel)
		}
		return
	case wire.Allow:
		e.allow(k.ID, k.Files)
		return
	case wire.Memory:
		e.toMemory()
		return
	case wire.Quit:
		e.quit()
		return
	}
	p := e.byID[k.Page]
	if p == nil {
		return
	}
	mouse := func(f func(at c.P)) {
		m := c.Zero(c.SizeofCefMouseEvent)
		c.Set(m, c.CefMouseEvent_X, int32(k.X))
		c.Set(m, c.CefMouseEvent_Y, int32(k.Y))
		c.Set(m, c.CefMouseEvent_Modifiers, k.Mods)
		f(m)
		c.Free(m)
	}
	switch k.Do {
	case wire.Close:
		c.Call(p.host, c.CefBrowserHost_CloseBrowser, 1)
	case wire.Size:
		if k.W <= 0 || k.H <= 0 {
			return
		}
		if k.Scale > 0 && k.Scale != p.scale {
			p.scale = k.Scale
			c.Call(p.host, c.CefBrowserHost_NotifyScreenInfoChanged)
		}
		p.w, p.h = k.W, k.H
		c.Call(p.host, c.CefBrowserHost_WasResized)
		if p.shown {
			e.hurry(p)
		}
	case wire.Tick:
		p.hz = min(max(k.Hz, 1), 240)
		if p.sized.IsZero() {
			p.pace(p.hz)
		}
	case wire.Show:
		if k.On == p.shown {
			return
		}
		p.shown = k.On
		c.Call(p.host, c.CefBrowserHost_WasHidden, c.Bool(!k.On))
		if k.On {
			c.Call(p.host, c.CefBrowserHost_Invalidate, 0)
		} else {
			p.of[0].free()
			p.of[1].free()
		}
	case wire.Focus:
		c.Call(p.host, c.CefBrowserHost_SetFocus, c.Bool(k.On))
	case wire.Move, wire.Leave:
		mouse(func(at c.P) { c.Call(p.host, c.CefBrowserHost_SendMouseMoveEvent, at, c.Bool(k.Do == wire.Leave)) })
	case wire.Click:
		mouse(func(at c.P) {
			c.Call(p.host, c.CefBrowserHost_SendMouseClickEvent, at, uintptr(k.Button), c.Bool(!k.On), uintptr(max(k.Clicks, 1)))
		})
	case wire.Lost:
		c.Call(p.host, c.CefBrowserHost_SendCaptureLostEvent)
	case wire.Wheel:
		mouse(func(at c.P) {
			precise := k.Mods&(1<<14) != 0
			if k.Mods&(1<<2) != 0 && !precise {
				e.notched(p, k.DY)
			}
			p.wheel(at, k.DX, k.DY, precise)
		})
	case wire.Pinch:
		e.pinch(p, k)
	case wire.Magnify:
		e.magnify(p, k)
	case wire.Tool:
		e.tool(p, k)
	case wire.Done:
		e.returned(p, int32(k.ID))
	case wire.Key, wire.Type:
		if len(k.Commands) > 0 && k.On {
			e.command(p, k)
			return
		}
		if k.Do == wire.Key && e.foreign(p, k) {
			return
		}
		ev := c.New(c.SizeofCefKeyEvent)
		c.Set(ev, c.CefKeyEvent_Modifiers, k.Mods)
		c.Set(ev, c.CefKeyEvent_NativeKeyCode, int32(k.Native))
		c.Set(ev, c.CefKeyEvent_Character, k.Char)
		c.Set(ev, c.CefKeyEvent_UnmodifiedCharacter, k.Plain)
		send := func(kind int32, vk int) {
			c.Set(ev, c.CefKeyEvent_Type, kind)
			c.Set(ev, c.CefKeyEvent_WindowsKeyCode, int32(vk))
			c.Call(p.host, c.CefBrowserHost_SendKeyEvent, ev)
		}
		const rawDown, up, char = 0, 2, 3 // cef_key_event_type_t
		switch {
		case k.Do == wire.Type:
			send(char, int(k.Char))
		case !k.On:
			send(up, k.VK)
		default:
			send(rawDown, k.VK)
			if k.Typed {
				send(char, int(k.Char))
			}
		}
		c.Free(ev)
	case wire.Compose:
		if k.Text == "" {
			c.Call(p.host, c.CefBrowserHost_ImeCancelComposition)
			return
		}
		r := c.Zero(2 * c.SizeofCefRange)
		c.Set(r, 0, [4]uint32{nowhere, nowhere, uint32(k.Start), uint32(k.Start + k.Len)})
		c.WithString(k.Text, func(s c.P) {
			c.Call(p.host, c.CefBrowserHost_ImeSetComposition, s, 0, 0, r, r+c.SizeofCefRange)
		})
		c.Free(r)
	case wire.Commit:
		r := c.Zero(c.SizeofCefRange)
		c.Set(r, 0, [2]uint32{nowhere, nowhere})
		if k.Back { // in place of the characters before, as an accent is chosen
			c.Set(r, 0, [2]uint32{uint32(k.Start), uint32(k.Start + k.Len)})
		}
		c.WithString(k.Text, func(s c.P) { c.Call(p.host, c.CefBrowserHost_ImeCommitText, s, r, 0) })
		c.Free(r)
	case wire.Edit:
		if f := c.Call(p.browser, c.CefBrowser_GetFocusedFrame); f != 0 {
			if at, ok := edits[k.Text]; ok {
				c.Call(f, at)
			}
			c.Release(f)
		}
	case wire.Load:
		p.frame(func(f c.P) { c.WithString(k.URL, func(u c.P) { c.Call(f, c.CefFrame_LoadUrl, u) }) })
	case wire.Go:
		if k.Back {
			c.Call(p.browser, c.CefBrowser_GoBack)
		} else {
			c.Call(p.browser, c.CefBrowser_GoForward)
		}
	case wire.Reload:
		switch {
		case p.state.Error != "" && p.state.URL != "": // Chromium would load its empty page again
			url := p.state.URL
			p.frame(func(f c.P) { c.WithString(url, func(u c.P) { c.Call(f, c.CefFrame_LoadUrl, u) }) })
		case k.On:
			c.Call(p.browser, c.CefBrowser_ReloadIgnoreCache)
		default:
			c.Call(p.browser, c.CefBrowser_Reload)
		}
	case wire.Stop:
		c.Call(p.browser, c.CefBrowser_StopLoad)
	case wire.Find:
		if k.Text == "" {
			p.find, p.found = "", false
			c.Call(p.host, c.CefBrowserHost_StopFinding, 1)
			return
		}
		if k.Text != p.find {
			p.find, p.found = k.Text, false
		}
		p.next(k.Back, p.found)
	case wire.Zoom:
		if k.Zoom > 0 {
			c.CallFloat(p.host, c.CefBrowserHost_SetZoomLevel, level(k.Zoom))
		}
	case wire.DevTools:
		w, b, at := c.New(c.SizeofCefWindowInfo), c.New(c.SizeofCefBrowserSettings), c.Zero(c.SizeofCefPoint)
		c.SetString(w, c.CefWindowInfo_WindowName, "Developer tools")
		c.Set(w, c.CefWindowInfo_Bounds, [4]int32{120, 120, 1000, 700})
		c.Call(p.host, c.CefBrowserHost_ShowDevTools, w, framed(e, p, w, b), b, at)
		c.Free(w)
		c.Free(b)
		c.Free(at)
	case wire.Drag:
		e.drag(p, k, mouse)
	}
}

// next goes to the next match. Without again it's a new search, which counts
// the matches and goes to none.
func (p *page) next(back, again bool) {
	c.WithString(p.find, func(s c.P) { c.Call(p.host, c.CefBrowserHost_Find, s, c.Bool(!back), 0, c.Bool(again)) })
}

// wheel scrolls by points.
func (p *page) wheel(at c.P, dx, dy int, precise bool) {
	var by [2]int
	for i, d := range [2]int{dx, dy} {
		if by[i] = d; precise {
			by[i] = fine(&p.turned[i], d, i == 0)
		}
	}
	c.Call(p.host, c.CefBrowserHost_SendMouseWheelEvent, at, c.Int(by[0]), c.Int(by[1]))
}

// drag is files dragged from elsewhere over the page.
func (e *engine) drag(p *page, k wire.Command, mouse func(func(c.P))) {
	const operations = 1 // DRAG_OPERATION_COPY
	switch k.Text {
	case "enter":
		d := c.Fn("cef_drag_data_create")
		for _, f := range k.Files {
			c.WithString(f, func(s c.P) { c.Call(d, c.CefDragData_AddFile, s, 0) })
		}
		mouse(func(at c.P) { c.Call(p.host, c.CefBrowserHost_DragTargetDragEnter, d, at, operations) })
	case "over":
		mouse(func(at c.P) { c.Call(p.host, c.CefBrowserHost_DragTargetDragOver, at, operations) })
	case "leave":
		c.Call(p.host, c.CefBrowserHost_DragTargetDragLeave)
	case "drop":
		mouse(func(at c.P) { c.Call(p.host, c.CefBrowserHost_DragTargetDrop, at) })
	}
}
