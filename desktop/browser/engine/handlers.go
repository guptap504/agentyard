//go:build darwin || windows || linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// question is one a page waits for the answer to.
type question struct {
	page     *page
	callback c.P
	kind     string
}

// ask keeps callback until the app answers.
func (e *engine) ask(p *page, callback c.P, ev wire.Event) {
	e.asked++
	e.questions[e.asked] = question{p, callback, ev.Kind}
	ev.Page, ev.ID = p.id, e.asked
	e.tell(ev)
}

func (e *engine) answer(k wire.Command) {
	q, ok := e.questions[k.ID]
	if !ok {
		return
	}
	delete(e.questions, k.ID)
	switch q.kind {
	case "login":
		if !k.On {
			c.Call(q.callback, c.CefAuthCallback_Cancel)
			break
		}
		c.WithString(k.Text, func(name c.P) {
			c.WithString(k.Secret, func(secret c.P) { c.Call(q.callback, c.CefAuthCallback_Cont, name, secret) })
		})
	case "allow":
		how := 1 // CEF_PERMISSION_RESULT_DENY
		if k.On {
			how = 0
		}
		c.Call(q.callback, c.CefPermissionPromptCallback_Cont, uintptr(how))
	case "pick":
		if len(k.Files) == 0 {
			c.Call(q.callback, c.CefFileDialogCallback_Cancel)
			break
		}
		c.WithList(k.Files, func(l c.P) { c.Call(q.callback, c.CefFileDialogCallback_Cont, l) })
	default:
		c.WithString(k.Text, func(s c.P) { c.Call(q.callback, c.CefJsdialogCallback_Cont, c.Bool(k.On), s) })
	}
	c.Release(q.callback)
}

// of is the page of a browser that a callback got, giving the browser back.
func (e *engine) of(b c.P) *page {
	if b == 0 {
		return nil
	}
	defer c.Release(b)
	if p := e.pages[int32(c.Call(b, c.CefBrowser_GetIdentifier))]; p != nil {
		return p
	}
	if len(e.coming) > 0 {
		return e.coming[len(e.coming)-1] // Chromium makes one at a time, asking its size first
	}
	return nil
}

// handlers makes what Chromium tells and asks, the same for every page.
func (e *engine) handlers() c.P {
	client := c.Handler(c.SizeofCefClient)
	e.tools = e.watching()
	for at, h := range map[uintptr]c.P{
		c.CefClient_GetRenderHandler: e.render(), c.CefClient_GetLoadHandler: e.loads(), c.CefClient_GetDisplayHandler: e.display(),
		c.CefClient_GetLifeSpanHandler: e.life(), c.CefClient_GetRequestHandler: e.requests(), c.CefClient_GetJsdialogHandler: e.dialogs(),
		c.CefClient_GetDialogHandler: e.files(), c.CefClient_GetDownloadHandler: e.saves(), c.CefClient_GetContextMenuHandler: e.menus(),
		c.CefClient_GetFindHandler: e.finds(), c.CefClient_GetPermissionHandler: e.permissions(),
	} {
		c.Gives(client, at, h)
	}
	c.On(client, c.CefClient_OnProcessMessageReceived, func(_, b, frame c.P, from int32, m c.P) uintptr {
		defer c.Release(frame, m)
		p := e.of(b)
		if p == nil || frame == 0 || c.Take(c.Call(m, c.CefProcessMessage_GetName)) != watched {
			return 0
		}
		l := c.Call(m, c.CefProcessMessage_GetArgumentList)
		what := int(int32(c.Call(l, c.CefListValue_GetInt, 0)))
		c.Release(l)
		e.said(p, c.Take(c.Call(frame, c.CefFrame_GetIdentifier)), what)
		return 1
	})
	e.icon = c.Handler(c.SizeofCefDownloadImageCallback)
	c.On(e.icon, c.CefDownloadImageCallback_OnDownloadImageFinished, func(_, url c.P, status int32, image c.P) uintptr {
		defer c.Release(image)
		at := c.GoString(url)
		pages := e.icons[at]
		delete(e.icons, at)
		if b := png(image); len(b) > 0 {
			for _, p := range pages {
				e.tell(wire.Event{Ev: wire.Icon, Page: p.id, PNG: b})
			}
		}
		return 0
	})
	return client
}

// said is what watch.js says of a frame.
func (e *engine) said(p *page, frame string, what int) {
	switch {
	case what&atEdge != 0:
		e.tell(wire.Event{Ev: wire.Edge, Page: p.id})
	case what&(taken|given) != 0:
		now(func() { e.answered(p, what) })
	default:
		p.frames[frame] = what
		e.changed(p)
	}
}

func png(image c.P) []byte {
	if image == 0 || c.CallBool(image, c.CefImage_IsEmpty) {
		return nil
	}
	var as func(self c.P, scale float32, transparent int32, w, h unsafe.Pointer) c.P
	purego.RegisterFunc(&as, c.Get[uintptr](image, c.CefImage_GetAsPng))
	var w, h int32
	v := as(image, 1, 1, unsafe.Pointer(&w), unsafe.Pointer(&h))
	if v == 0 {
		return nil
	}
	defer c.Release(v)
	return c.Bytes(c.Call(v, c.CefBinaryValue_GetRawData), int(c.Call(v, c.CefBinaryValue_GetSize)))
}

func (e *engine) render() c.P {
	h := c.Handler(c.SizeofCefRenderHandler)
	c.On(h, c.CefRenderHandler_GetViewRect, func(_, b, r c.P) uintptr {
		size := [4]int32{0, 0, 1, 1}
		if p := e.of(b); p != nil && p.w > 0 {
			size[2], size[3] = int32(p.w), int32(p.h)
		}
		c.Set(r, 0, size)
		return 0
	})
	c.On(h, c.CefRenderHandler_GetScreenInfo, func(_, b, info c.P) uintptr {
		scale := 2.0
		if p := e.of(b); p != nil && p.scale > 0 {
			scale = p.scale
		}
		w, h := display()
		c.Set(info, c.CefScreenInfo_DeviceScaleFactor, float32(scale))
		c.Set(info, c.CefScreenInfo_Depth, int32(24))
		c.Set(info, c.CefScreenInfo_DepthPerComponent, int32(8))
		c.Set(info, c.CefScreenInfo_Rect, [4]int32{0, 0, int32(w), int32(h)})
		c.Set(info, c.CefScreenInfo_AvailableRect, [4]int32{0, 0, int32(w), int32(h)})
		return 1
	})
	c.On(h, c.CefRenderHandler_OnPopupShow, func(_, b c.P, show int32) uintptr {
		if p := e.of(b); p != nil && show == 0 {
			p.of[wire.FramePopup].free()
			e.show(p, wire.Frame{Kind: wire.FrameNoMore}, 0)
		}
		return 0
	})
	c.On(h, c.CefRenderHandler_OnPopupSize, func(_, b, r c.P) uintptr {
		if p := e.of(b); p != nil {
			p.list = c.Get[[4]int32](r, 0)
		}
		return 0
	})
	c.On(h, c.CefRenderHandler_OnPaint, func(_, b c.P, kind int32, n uintptr, rects, pixels c.P, w, h int32) uintptr {
		// Where the GPU can't be used, which every Mac's can.
		if p := e.of(b); p != nil && p.id < 0 {
			e.paintedOwn(p, 0)
		} else if p != nil && p.shown && kind <= wire.FramePopup && !p.arriving() {
			e.came(p, kind, p.of[kind].draw(pixels, int(w), int(h)))
		}
		return 0
	})
	c.On(h, c.CefRenderHandler_OnAcceleratedPaint, func(_, b c.P, kind int32, n uintptr, rects, info c.P) uintptr {
		if p := e.of(b); p != nil && p.id < 0 {
			e.paintedOwn(p, info)
		} else if p != nil && p.shown && kind <= wire.FramePopup && !p.arriving() {
			e.came(p, kind, p.of[kind].take(info))
		}
		return 0
	})
	// Dragging out of a page: not yet.
	c.On(h, c.CefRenderHandler_StartDragging, func(_, b, data c.P, allowed uint32, x, y int32) uintptr {
		c.Release(b, data)
		return 0
	})
	c.On(h, c.CefRenderHandler_OnImeCompositionRangeChanged, func(_, b, selected c.P, n uintptr, boxes c.P) uintptr {
		p := e.of(b)
		if p == nil {
			return 0
		}
		ev := wire.Event{Ev: wire.Composed, Page: p.id}
		for i := range min(n, 1000) {
			r := c.Get[[4]int32](boxes, i*16)
			ev.Boxes = append(ev.Boxes, wire.Box{X: int(r[0]), Y: int(r[1]), W: int(r[2]), H: int(r[3])})
		}
		e.tell(ev)
		return 0
	})
	return h
}

// came is when Chromium painted a page or its list; pic is what it copied.
func (e *engine) came(p *page, kind int32, pic *picture) {
	if pic == nil {
		return
	}
	f := wire.Frame{Kind: kind, Picture: pic.number, W: int32(float64(pic.w)/p.scale + .5), H: int32(float64(pic.h)/p.scale + .5)}
	pic.tell(&f, p.scale)
	if kind == wire.FramePopup {
		f.X, f.Y = p.list[0], p.list[1]
	}
	e.show(p, f, pic.give())
	if e.painted != nil {
		e.painted()
	}
}

// noApp is for an engine that only checks.
var noApp wire.Port

// show sends a frame, unless the app is behind: the next one is newer.
func (e *engine) show(p *page, f wire.Frame, picture uintptr) {
	if e.app == noApp {
		return
	}
	f.Page = int32(p.id)
	if err := e.app.Send(f, picture); err != nil {
		p.of[min(f.Kind, 1)].free() // it didn't get the picture: send a new one next time
	}
}

func (e *engine) loads() c.P {
	h := c.Handler(c.SizeofCefLoadHandler)
	c.On(h, c.CefLoadHandler_OnLoadingStateChange, func(_, b c.P, loading, back, forward int32) uintptr {
		if p := e.of(b); p != nil {
			if p.arriving() {
				return 0
			}
			p.state.Loading, p.state.Back, p.state.Forward = loading != 0, back != 0 && !p.arrival.goes, forward != 0
			p.arrived(loading == 0)
			e.changed(p)
			if p.ads != nil && loading == 0 {
				e.tellAds(p.ads)
			}
		}
		return 0
	})
	c.On(h, c.CefLoadHandler_OnLoadStart, func(_, b, frame c.P, how uint32) uintptr {
		defer c.Release(frame)
		p := e.of(b)
		if p == nil {
			return 0
		}
		// The frame's new document reports for itself.
		if c.CallBool(frame, c.CefFrame_IsMain) {
			clear(p.frames)
			p.zoomed = 1
			p.console = console{}
			p.arrived(false)
		} else {
			delete(p.frames, c.Take(c.Call(frame, c.CefFrame_GetIdentifier)))
		}
		e.changed(p)
		return 0
	})
	c.On(h, c.CefLoadHandler_OnLoadError, func(_, b, frame c.P, code int32, text, url c.P) uintptr {
		defer c.Release(frame)
		p := e.of(b)
		if e.stopped != nil && code == blockedByClient && isAd(c.GoString(url)) {
			e.stopped()
		}
		const aborted = -3 // the user went elsewhere, or it's a download
		if p == nil || code == aborted || !c.CallBool(frame, c.CefFrame_IsMain) {
			return 0
		}
		p.state.URL = c.GoString(url)
		if p.ads != nil {
			e.adsFailed(p)
			return 0
		}
		p.state.Error, p.state.Secure, p.state.Title = problem(int(code), c.GoString(text), p.state.URL), false, ""
		e.changed(p)
		return 0
	})
	return h
}

func (e *engine) display() c.P {
	h := c.Handler(c.SizeofCefDisplayHandler)
	c.On(h, c.CefDisplayHandler_OnAddressChange, func(_, b, frame, url c.P) uintptr {
		defer c.Release(frame)
		p := e.of(b)
		if u := c.GoString(url); p != nil && c.CallBool(frame, c.CefFrame_IsMain) && !strings.HasPrefix(u, "chrome-error:") && p.state.Error == "" && !p.arriving() {
			p.state.URL, p.state.Secure = u, strings.HasPrefix(u, "https:") && !local(u)
			e.changed(p)
		}
		return 0
	})
	c.On(h, c.CefDisplayHandler_OnTitleChange, func(_, b, title c.P) uintptr {
		if p := e.of(b); p != nil && p.state.Error == "" && !p.arriving() {
			p.state.Title = c.GoString(title)
			e.changed(p)
			if p.ads != nil {
				e.adsTitled(p, p.state.Title)
			}
			if e.titled != nil {
				e.titled(p.state.Title)
			}
		}
		return 0
	})
	c.On(h, c.CefDisplayHandler_OnFaviconUrlchange, func(_, b, urls c.P) uintptr {
		p := e.of(b)
		l := c.List(urls)
		if p == nil || len(l) == 0 || slices.Contains(e.icons[l[0]], p) {
			return 0
		}
		e.icons[l[0]] = append(e.icons[l[0]], p)
		if len(e.icons[l[0]]) == 1 {
			c.WithString(l[0], func(u c.P) { c.Call(p.host, c.CefBrowserHost_DownloadImage, u, 1, 32, 0, e.icon) })
		}
		return 0
	})
	c.On(h, c.CefDisplayHandler_OnStatusMessage, func(_, b, s c.P) uintptr {
		if p, t := e.of(b), c.GoString(s); p != nil && t != p.hover {
			p.hover = t
			e.tell(wire.Event{Ev: wire.Hover, Page: p.id, URL: t})
		}
		return 0
	})
	c.On(h, c.CefDisplayHandler_OnTooltip, func(_, b, s c.P) uintptr {
		if p, t := e.of(b), c.GoString(s); p != nil && t != p.tip {
			p.tip = t
			e.tell(wire.Event{Ev: wire.Tip, Page: p.id, Text: t})
		}
		return 1
	})
	c.On(h, c.CefDisplayHandler_OnCursorChange, func(_, b, cursor c.P, kind int32, info c.P) uintptr {
		if p := e.of(b); p != nil {
			e.tell(wire.Event{Ev: wire.Pointer, Page: p.id, Cursor: int(kind)})
		}
		return 1
	})
	c.On(h, c.CefDisplayHandler_OnConsoleMessage, func(_, b c.P, level int32, text, from c.P, line int32) uintptr {
		p := e.of(b)
		if p == nil {
			return 1
		}
		if t := c.GoString(text); !e.heard(p, t) && p.own != "" {
			p.console.add(int(level), t, c.GoString(from), int(line))
		}
		return 1 // not in the log
	})
	return h
}

// How a page wants another opened (cef_window_open_disposition_t).
const (
	inThisTab    = 1
	inFrontTab   = 3
	inBehindTab  = 4
	inPopup      = 5
	inWindow     = 6
	saveIt       = 7
	incognito    = 8
	ignoreIt     = 9
	inOwnPicture = 11
)

// opens tells the app of a page that another one opens.
func (e *engine) opens(p, x *page, behind bool) {
	e.tell(wire.Event{Ev: wire.Popup, Page: p.id, New: x.id, URL: x.url, Behind: behind})
}

func (e *engine) life() c.P {
	h := c.Handler(c.SizeofCefLifeSpanHandler)
	c.On(h, c.CefLifeSpanHandler_OnBeforePopup, func(_, b, frame c.P, n int32, url, name c.P, how, byUser int32, features, window, client, settings, extra, noScript c.P) uintptr {
		number := int32(c.Call(b, c.CefBrowser_GetIdentifier))
		c.Release(frame)
		p := e.of(b)
		// What a page opens without a click is an advertisement.
		if p == nil || byUser == 0 || e.quitting || how == saveIt || how == ignoreIt || how == inOwnPicture {
			return 1
		}
		e.made++
		x := &page{id: e.made, opener: number, url: c.GoString(url), w: p.w, h: p.h, scale: p.scale, own: p.own, profile: p.profile}
		x.dress(window, settings)
		e.coming = append(e.coming, x)
		// Told once it's there (begin): the page keeps its opener, as signing
		// in with another site's account needs.
		e.opens(p, x, how == inBehindTab)
		return 0
	})
	c.On(h, c.CefLifeSpanHandler_OnBeforePopupAborted, func(_, b c.P, n int32) uintptr {
		number := int32(c.Call(b, c.CefBrowser_GetIdentifier))
		c.Release(b)
		if i := slices.IndexFunc(e.coming, func(p *page) bool { return p.opener == number }); i >= 0 {
			x := e.coming[i]
			e.drop(x)
			e.tell(wire.Event{Ev: wire.Closed, Page: x.id})
		}
		return 0
	})
	c.On(h, c.CefLifeSpanHandler_OnAfterCreated, func(_, b c.P) uintptr {
		e.begin(b)
		c.Release(b)
		return 0
	})
	c.On(h, c.CefLifeSpanHandler_DoClose, func(_, b c.P) uintptr { c.Release(b); return 0 })
	c.On(h, c.CefLifeSpanHandler_OnBeforeClose, func(_, b c.P) uintptr {
		if p := e.of(b); p != nil && p.browser != 0 {
			e.end(p)
		}
		return 0
	})
	return h
}

func (e *engine) requests() c.P {
	h := c.Handler(c.SizeofCefRequestHandler)
	c.On(h, c.CefRequestHandler_OnBeforeBrowse, func(_, b, frame, request c.P, byUser, redirect int32) uintptr {
		defer c.Release(frame, request)
		p := e.of(b)
		if p == nil {
			return 0
		}
		to := c.Take(c.Call(request, c.CefRequest_GetUrl))
		if p.own != "" && !web(to) {
			return 1
		}
		if c.CallBool(frame, c.CefFrame_IsMain) && p.state.Error != "" {
			p.state.Error = ""
			p.state.URL = to
			e.changed(p)
		}
		return 0
	})
	// ⌘-click and the like.
	c.On(h, c.CefRequestHandler_OnOpenUrlfromTab, func(_, b, frame, url c.P, how, byUser int32) uintptr {
		c.Release(frame)
		p := e.of(b)
		if p == nil || how == inThisTab {
			return 0
		}
		if byUser != 0 && (how == inFrontTab || how == inBehindTab || how == inWindow || how == incognito || how == inPopup) {
			e.tell(wire.Event{Ev: wire.Popup, Page: p.id, URL: c.GoString(url), Behind: how == inBehindTab})
		}
		return 1
	})
	// On Chromium's network thread.
	c.On(h, c.CefRequestHandler_GetAuthCredentials, func(_, b, origin c.P, proxy int32, host c.P, port int32, realm, scheme, callback c.P) uintptr {
		from, what := c.GoString(host), c.GoString(realm)
		if proxy != 0 {
			what = "A proxy wants a name and a password."
		}
		e.post(func() {
			if p := e.of(b); p != nil && proxy != 0 && p.own != "" {
				e.signIn(p, callback)
			} else if p != nil {
				e.ask(p, callback, wire.Event{Ev: wire.Asks, Kind: "login", From: fmt.Sprintf("%s:%d", from, port), Text: what})
			} else {
				c.Release(callback)
			}
		})
		return 1
	})
	c.On(h, c.CefRequestHandler_OnCertificateError, func(_, b c.P, code int32, url, info, callback c.P) uintptr {
		c.Release(b, info)
		defer c.Release(callback)
		if local(c.GoString(url)) {
			c.Call(callback, c.CefCallback_Cont)
			return 1
		}
		return 0
	})
	c.On(h, c.CefRequestHandler_OnRenderProcessTerminated, func(_, b c.P, how, code int32, text c.P) uintptr {
		p := e.of(b)
		if p == nil {
			return 0
		}
		why := "The page crashed."
		switch how {
		case 1:
			why = "The page's process was ended."
		case 3:
			why = "The page ran out of memory."
		case 4, 5, 6:
			why = "The page's process didn't start."
		}
		if p.ads != nil {
			e.adsOver(p, "The ad blocker stopped.")
			return 0
		}
		e.tell(wire.Event{Ev: wire.Gone, Page: p.id, Text: why})
		return 0
	})
	return h
}

func (e *engine) dialogs() c.P {
	h := c.Handler(c.SizeofCefJsdialogHandler)
	c.On(h, c.CefJsdialogHandler_OnJsdialog, func(_, b, origin c.P, kind int32, text, first, callback, suppress c.P) uintptr {
		p := e.of(b)
		if p == nil {
			c.Release(callback)
			return 0
		}
		e.ask(p, callback, wire.Event{Ev: wire.Asks, Kind: []string{"alert", "confirm", "prompt"}[min(max(kind, 0), 2)], From: site(c.GoString(origin)), Text: c.GoString(text), First: c.GoString(first)})
		return 1
	})
	c.On(h, c.CefJsdialogHandler_OnBeforeUnloadDialog, func(_, b, text c.P, reload int32, callback c.P) uintptr {
		p := e.of(b)
		if p == nil {
			c.Release(callback)
			return 0
		}
		e.ask(p, callback, wire.Event{Ev: wire.Asks, Kind: "leave", From: site(p.state.URL), Text: "Changes you made may not be saved."})
		return 1
	})
	return h
}

// permissions is what a site may do only when the user lets it. Without an
// answer from here Chromium asks in a window of Chrome's, which isn't there.
func (e *engine) permissions() c.P {
	h := c.Handler(c.SizeofCefPermissionHandler)
	c.On(h, c.CefPermissionHandler_OnShowPermissionPrompt, func(_, b c.P, id uint64, origin c.P, bits uint32, callback c.P) uintptr {
		p := e.of(b)
		what, ok := wants(bits)
		if p == nil || !ok {
			c.Call(callback, c.CefPermissionPromptCallback_Cont, 1)
			c.Release(callback)
			return 1
		}
		e.ask(p, callback, wire.Event{Ev: wire.Asks, Kind: "allow", From: site(c.GoString(origin)), Text: what})
		return 1
	})
	return h
}

func (e *engine) files() c.P {
	h := c.Handler(c.SizeofCefDialogHandler)
	c.On(h, c.CefDialogHandler_OnFileDialog, func(_, b c.P, mode int32, title, path, filters, extensions, descriptions, callback c.P) uintptr {
		p := e.of(b)
		if p == nil || mode > 2 { // FILE_DIALOG_SAVE: downloads have their own way
			c.Release(callback)
			return 0
		}
		e.ask(p, callback, wire.Event{Ev: wire.Pick, Kind: "pick", Text: c.GoString(title), Multiple: mode == 1, Folder: mode == 2})
		return 1
	})
	return h
}

func (e *engine) saves() c.P {
	h := c.Handler(c.SizeofCefDownloadHandler)
	c.On(h, c.CefDownloadHandler_CanDownload, func(_, b, url, method c.P) uintptr { c.Release(b); return 1 })
	c.On(h, c.CefDownloadHandler_OnBeforeDownload, func(_, b, item, name, callback c.P) uintptr {
		defer c.Release(b, item, callback)
		path := free(e.folder, c.GoString(name), func(p string) bool {
			_, err := os.Lstat(p)
			return err == nil || e.paths[p]
		})
		e.paths[path] = true
		c.WithString(path, func(s c.P) { c.Call(callback, c.CefBeforeDownloadCallback_Cont, s, 0) })
		return 1
	})
	c.On(h, c.CefDownloadHandler_OnDownloadUpdated, func(_, b, item, callback c.P) uintptr {
		defer c.Release(item)
		p := e.of(b)
		id := int(uint32(c.Call(item, c.CefDownloadItem_GetId)))
		d := wire.Download{
			ID: id, Path: c.Take(c.Call(item, c.CefDownloadItem_GetFullPath)),
			Got: int64(c.Call(item, c.CefDownloadItem_GetReceivedBytes)), All: max(0, int64(c.Call(item, c.CefDownloadItem_GetTotalBytes))),
			Done: c.CallBool(item, c.CefDownloadItem_IsComplete),
		}
		d.Name = c.Take(c.Call(item, c.CefDownloadItem_GetSuggestedFileName))
		if d.Path != "" {
			d.Name = filepath.Base(d.Path)
		}
		switch {
		case c.CallBool(item, c.CefDownloadItem_IsCanceled):
			d.Err = "Cancelled."
		case c.CallBool(item, c.CefDownloadItem_IsInterrupted):
			d.Err = stopped(int(int32(c.Call(item, c.CefDownloadItem_GetInterruptReason))))
		}
		c.Release(e.downloads[id])
		delete(e.downloads, id)
		if d.Done || d.Err != "" {
			delete(e.paths, d.Path)
			c.Release(callback)
		} else {
			e.downloads[id] = callback
		}
		if p != nil {
			e.tell(wire.Event{Ev: wire.Downloaded, Page: p.id, Download: &d})
		}
		return 0
	})
	return h
}

func (e *engine) menus() c.P {
	h := c.Handler(c.SizeofCefContextMenuHandler)
	c.On(h, c.CefContextMenuHandler_RunContextMenu, func(_, b, frame, params, model, callback c.P) uintptr {
		defer c.Release(frame, params, model, callback)
		p := e.of(b)
		c.Call(callback, c.CefRunContextMenuCallback_Cancel) // the app shows its own
		if p == nil {
			return 1
		}
		can := c.Call(params, c.CefContextMenuParams_GetEditStateFlags)
		x := &wire.Clicked{
			Link: c.Take(c.Call(params, c.CefContextMenuParams_GetLinkUrl)), Selection: c.Take(c.Call(params, c.CefContextMenuParams_GetSelectionText)),
			Editable: c.CallBool(params, c.CefContextMenuParams_IsEditable),
			CanUndo:  can&1 != 0, CanRedo: can&2 != 0, CanCut: can&4 != 0, CanCopy: can&8 != 0, CanPaste: can&16 != 0,
		}
		if c.CallBool(params, c.CefContextMenuParams_HasImageContents) {
			x.Image = c.Take(c.Call(params, c.CefContextMenuParams_GetSourceUrl))
		}
		e.tell(wire.Event{Ev: wire.Menu, Page: p.id, Click: x})
		return 1
	})
	return h
}

func (e *engine) finds() c.P {
	h := c.Handler(c.SizeofCefFindHandler)
	c.On(h, c.CefFindHandler_OnFindResult, func(_, b c.P, id, count int32, at c.P, active, final int32) uintptr {
		if p := e.of(b); p != nil {
			if final != 0 && active == 0 && count > 0 && !p.found && p.find != "" {
				p.found = true
				p.next(false, true)
				return 0
			}
			p.found = p.found || active > 0
			e.tell(wire.Event{Ev: wire.Found, Page: p.id, Count: int(count), Active: int(active), Done: final != 0})
		}
		return 0
	})
	return h
}
