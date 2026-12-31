//go:build e2e

// Command check runs the canvas's page in this system's real web view, on a
// fake daemon, and checks what a test without a window can't: that Excalidraw
// works under the page's policy, that the page is shut in, and that it rests
// when nothing happens. Its window takes no focus. `make canvas-check` runs it.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/features"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shell"
	"github.com/guptap504/agentyard/desktop/web"
	"github.com/guptap504/agentyard/internal/canvas"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
)

// merging is the fake daemon with the real one's merge.
type merging struct {
	*coretest.Fake
	saves *atomic.Int64
}

func (d merging) CanvasSave(_ context.Context, agent, elements, files string) (out control.CanvasScene, err error) {
	var els []canvas.Element
	if err := json.Unmarshal([]byte(elements), &els); err != nil {
		return out, err
	}
	d.Update(func(m *coretest.Mesh) {
		var sc *canvas.Scene
		if sc, err = canvas.Parse(m.Canvas[agent].Scene); err != nil {
			return
		}
		sc.Elements = canvas.Merge(sc.Elements, els)
		out = control.CanvasScene{Agent: agent, Version: sc.SceneVersion()}
		out.Scene, err = json.Marshal(sc)
		m.Canvas[agent] = out
		d.saves.Add(1)
	})
	return out, err
}

// draw is the agent's canvas_write.
func (d merging) draw(ops canvas.Ops) {
	d.Update(func(m *coretest.Mesh) {
		sc, err := canvas.Parse(m.Canvas["web"].Scene)
		if err == nil {
			_, err = sc.Apply(ops, time.Now())
		}
		out := control.CanvasScene{Agent: "web"}
		if err == nil {
			out.Version = sc.SceneVersion()
			out.Scene, err = json.Marshal(sc)
		}
		if err != nil {
			panic(err)
		}
		m.Canvas["web"] = out
	})
}

func ptr(s string) *string { return &s }

type check struct {
	page   *mygo.WebView
	pages  <-chan app.Web // the ones made after it
	failed bool
}

func (c *check) report(name string, ok bool, got any) {
	mark := "ok  "
	if !ok {
		mark, c.failed = "FAIL", true
	}
	fmt.Printf("%s %s: %v\n", mark, name, got)
}

func (c *check) eval(script string) any {
	v, err := c.page.Page().Eval(script)
	if err != nil {
		return "error: " + err.Error()
	}
	return v
}

func (c *check) want(name, script string, want any) {
	got := c.eval(script)
	c.report(name, fmt.Sprint(got) == fmt.Sprint(want), got)
}

func until(ok func() bool) bool {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

func main() {
	mygo.App.SetName("agentyard canvas check")
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	var win *mygo.Window
	window := func() *mygo.Window { return win }
	fake, sys := coretest.Of(coretest.Sample()), &nativetest.Fake{}
	daemon := merging{fake, new(atomic.Int64)}
	daemon.draw(canvas.Ops{Add: []canvas.Shape{{ID: "box", Type: "rectangle", Text: ptr("Hello canvas"), Fill: ptr("#a5d8ff"), Link: ptr("https://example.com/linked")}}})
	c := core.New(core.Options{Backend: daemon, Sessions: fake, System: sys, CLIPath: "agentyard", CLIBuild: "app", Version: "1.0.0", Quit: func() {}})
	pages, err := web.Maker(window)
	if err != nil {
		panic(err)
	}
	got := make(chan app.Web, 4)
	var a *app.App
	a = app.New(app.Options{Core: c, Keys: keys.Here, Wake: func() { win.Update(a.Drain) }, ToFront: func() {}, Quit: func() {},
		Terminal: func(app.TerminalOptions) app.Terminal { return none{} },
		Web: func(o app.WebOptions) (app.Web, error) {
			o.Script += watch
			w, err := pages(o)
			if err == nil {
				got <- w
			}
			return w, err
		}})
	a.Features = features.All(a)
	sh := shell.New(a)
	k := &check{pages: got}
	mygo.App.WhenReady(func() {
		kit.RegisterFonts()
		win = mygo.NewWindow(mygo.WindowOptions{Title: "agentyard canvas check", Width: 1320, Height: 840, Hidden: true, DisableFocus: true, Content: ui.View(sh.View)})
		win.ShowInactive()
		a.Start()
		c.Run()
		go func() {
			until(a.Loaded.Peek)
			a.Post(func() { a.ShowAgent("web"); a.ShowPane("web", app.Canvas) })
			k.page = web.Of(<-got)
			k.run(a, win, daemon, sys)
			mygo.App.Quit()
		}()
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if k.failed {
		os.Exit(1)
	}
}

// watch counts what the page asks for frames and what its policy refused.
const watch = `
window.frames60 = 0; window.refused = []; window.errors = [];
{ const raf = window.requestAnimationFrame.bind(window); window.requestAnimationFrame = (f) => { window.frames60++; return raf(f); }; }
addEventListener("securitypolicyviolation", (e) => window.refused.push(e.effectiveDirective + " " + e.blockedURI + " " + e.sourceFile + ":" + e.lineNumber));
addEventListener("error", (e) => window.errors.push(String(e.message)));
addEventListener("unhandledrejection", (e) => window.errors.push("rejected: " + e.reason));
`

func (c *check) run(a *app.App, win *mygo.Window, fake merging, sys *nativetest.Fake) {
	c.report("Excalidraw shows", until(func() bool { return c.eval(`!!document.querySelector("canvas.excalidraw__canvas")`) == true }), c.eval(`[isSecureContext, location.href, document.documentElement.className]`))
	time.Sleep(1500 * time.Millisecond)
	c.want("its font came from the app", `[...document.fonts].filter(f => f.status === "loaded").map(f => f.family).includes("Excalifont")`, true)
	c.want("the policy refused nothing Excalidraw does", `window.refused`, "[]")
	c.want("no errors", `window.errors`, "[]")

	c.want("the page is on screen and gets frames", `new Promise((ok) => { requestAnimationFrame(() => ok("yes " + document.visibilityState)); setTimeout(() => ok("no " + document.visibilityState), 1000); })`, "yes visible")

	// Idle.
	c.eval(`window.frames60 = 0`)
	time.Sleep(2 * time.Second)
	c.want("it rests when idle: frames asked for in 2 s", `window.frames60`, 0)
	c.report("and saves nothing", fake.saves.Load() == 0, fake.saves.Load())

	// The user draws: a rectangle, saved within a second.
	const draw = `(() => { const el = document.querySelector("canvas.interactive"), b = el.getBoundingClientRect();
		const ev = (t, x, y) => el.dispatchEvent(new PointerEvent(t, { bubbles: true, cancelable: true, clientX: b.x + x, clientY: b.y + y, button: 0, buttons: t === "pointerup" ? 0 : 1, pointerId: 1, pointerType: "mouse", isPrimary: true }));
		document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key: "r", code: "KeyR", bubbles: true }));
		[["pointerdown", 80, 380], ["pointermove", 150, 420], ["pointermove", 200, 460], ["pointerup", 200, 460]].forEach((e, i) => setTimeout(() => ev(...e), 100 + 50 * i)); return 1; })()`
	saved := func() (n int, all string) {
		fake.Update(func(m *coretest.Mesh) {
			var s struct{ Elements []any }
			all = string(m.Canvas["web"].Scene)
			_ = json.Unmarshal(m.Canvas["web"].Scene, &s)
			n = len(s.Elements)
		})
		return n, all
	}
	c.eval(draw)
	c.report("what the user draws is saved", until(func() bool { n, _ := saved(); return n == 3 }), "")

	// The agent draws meanwhile: both stay.
	fake.draw(canvas.Ops{Add: []canvas.Shape{{ID: "agents", Type: "ellipse", Text: ptr("Mine")}}})
	fake.Push(progress.Event{Agent: "web", Op: progress.OpCanvas})
	c.eval(strings.ReplaceAll(draw, "380", "560"))
	c.report("the agent's shape and a second of the user's are both kept", until(func() bool { n, all := saved(); return n == 6 && strings.Contains(all, `"agents"`) }), "")
	time.Sleep(time.Second)
	c.eval(`window.frames60 = 0`)
	n := fake.saves.Load()
	time.Sleep(2 * time.Second)
	c.want("it rests after drawing", `window.frames60`, 0)
	c.report("and saves nothing more", fake.saves.Load() == n, fake.saves.Load()-n)

	// Shut in.
	refuse := func(name, script string) { c.want(name, script, "refused") }
	refuse("no network", `fetch("https://example.com/").then(() => "loaded", () => "refused")`)
	refuse("no local files", `fetch("file:///etc/hosts").then(() => "loaded", () => "refused")`)
	refuse("no pictures from elsewhere", `new Promise((ok) => { const i = new Image(); i.onload = () => ok("loaded"); i.onerror = () => ok("refused"); i.src = "https://example.com/x.png"; })`)
	refuse("no scripts in the page", `new Promise((ok) => { window.inline = 0; const s = document.createElement("script"); s.textContent = "window.inline = 1"; document.head.append(s); setTimeout(() => ok(window.inline ? "ran" : "refused"), 50); })`)
	// From the page's own turn: a script that the app runs may always eval in WebView2.
	refuse("no eval", `new Promise((ok) => setTimeout(() => { try { ok((0, eval)("'ran'")); } catch { ok("refused"); } }))`)
	refuse("no frames", `new Promise((ok) => { const f = document.createElement("iframe"); let bad = 0; addEventListener("securitypolicyviolation", () => bad++, { once: true }); f.src = "https://example.com/"; document.body.append(f); setTimeout(() => { f.remove(); ok(bad ? "refused" : "loaded"); }, 300); })`)
	refuse("no websockets", `new Promise((ok) => { try { const w = new WebSocket("wss://example.com"); w.onopen = () => ok("open"); w.onerror = () => ok("refused"); } catch { ok("refused"); } })`)
	refuse("no camera", `navigator.mediaDevices?.getUserMedia ? navigator.mediaDevices.getUserMedia({ video: true }).then(() => "got", () => "refused") : "refused"`)
	refuse("no windows", `window.open("https://example.com") ? "opened" : "refused"`)
	refuse("no Go methods", `window.mygo?.call ? Promise.resolve(window.mygo.call("x.y")).then(() => "called", () => "refused") : "refused"`)
	refuse("no other requests", `fetch("/start", { method: "POST", body: "{}" }).then((r) => r.status === 404 ? "refused" : r.status)`)
	at := c.eval(`location.href`)
	c.eval(`(location.href = "https://example.com/", 1)`)
	c.eval(`(() => { const l = document.createElement("a"); l.href = URL.createObjectURL(new Blob(["x"])); l.download = "agentyard-canvas-check.txt"; document.body.append(l); l.click(); l.remove(); return 1; })()`)
	time.Sleep(time.Second)
	c.report("no navigation", c.eval(`location.href`) == at, c.eval(`location.href`))
	home, _ := os.UserHomeDir()
	_, err := os.Stat(home + "/Downloads/agentyard-canvas-check.txt")
	c.report("no downloads", os.IsNotExist(err), err)
	c.report("nothing opened in the browser", len(sys.Opened()) == 0, sys.Opened())

	// The app's keys: Excalidraw doesn't see them, and nothing handles them.
	mod := `ctrlKey: true, shiftKey: true`
	if keys.Here.Mac {
		mod = `metaKey: true`
	}
	c.want("an app shortcut passes Excalidraw by, unhandled", `(() => { let seen = 0; const f = () => seen++; document.addEventListener("keydown", f, true);
		const left = document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "k", code: "KeyK", `+mod+`, bubbles: true, cancelable: true })); document.removeEventListener("keydown", f, true); return [seen, left].join(); })()`, "0,true")

	if press := func(what string, mods ui.Modifiers, char string, code uint16, did func() bool) {
		if pressKey(c.page, mods, char, code) {
			c.report("a real key: "+what, until(did), "")
		}
	}; keys.Here.Mac {
		keyboard := func(when string) {
			c.report("the page has the keyboard "+when, until(func() bool { return hasKeyboard(c.page) }), "")
		}
		again := func() {
			a.Post(func() { a.ShowAgent("web"); a.ShowPane("web", app.Canvas) })
			until(func() bool { return shown(a) == app.Canvas && a.View.Peek().Agent == "web" })
		}
		keyboard("as it opens")
		press("⌘K opens the palette", ui.Super, "k", 40, a.Palette.Peek)
		c.report("the palette has the keyboard", until(func() bool { return !hasKeyboard(c.page) }), "")
		a.Post(func() { a.Palette.Set(false) })
		keyboard("after the palette")
		press("⌘1 goes to the first tab", ui.Super, "1", 18, func() bool { return shown(a) == "" })
		again()
		keyboard("back from another tab")
		press("⌘← goes to the tab before", ui.Super, "\uf702", 123, func() bool { return shown(a) == "" })
		again()
		keyboard("back again")
		press("⌘⇧M shows Messages", ui.Super|ui.Shift, "M", 46, func() bool { return a.View.Peek().Kind == app.Messages })
		again()
		keyboard("back from another view")
		press("⌘+ is Excalidraw's zoom", ui.Super, "=", 24, func() bool { return c.eval(`document.querySelector(".reset-zoom-button")?.textContent`) == "110%" })
		press("⌘0 too", ui.Super, "0", 29, func() bool { return c.eval(`document.querySelector(".reset-zoom-button")?.textContent`) == "100%" })
		press("⌘F is Excalidraw's own search", ui.Super, "f", 3, func() bool { return c.eval(`!!document.querySelector(".layer-ui__search input")`) == true })
		c.eval(`(document.querySelector(".layer-ui__search input")?.focus(), 1)`)
		press("⌘J too, from a text field of the page", ui.Super, "j", 38, func() bool { return a.View.Peek().Agent != "web" })
		again()
		keyboard("back from another agent")
	}
	time.Sleep(300 * time.Millisecond)
	// Nothing selected, so that the whole canvas is copied.
	c.eval(`(() => { document.querySelector(".sidebar__close")?.click(); const el = document.querySelector("canvas.interactive"), b = el.getBoundingClientRect();
		for (const t of ["pointerdown", "pointerup"]) el.dispatchEvent(new PointerEvent(t, { bubbles: true, cancelable: true, clientX: b.right - 60, clientY: b.bottom - 120, button: 0, buttons: t === "pointerup" ? 0 : 1, pointerId: 1, pointerType: "mouse", isPrimary: true })); return 1; })()`)
	time.Sleep(300 * time.Millisecond)

	// Copy as an SVG with its fonts in it, as the canvas's menu does.
	c.eval(`(() => { window.refused = []; window.copied = ""; const put = (d) => { window.copied = d; return Promise.resolve(); };
		try { navigator.clipboard.writeText = put; navigator.clipboard.write = (items) => items[0].getType(items[0].types[0]).then((b) => b.type.startsWith("image/svg") || b.type.startsWith("text") ? b.text().then(put) : put(b.type + " " + b.size)); } catch (e) { window.errors.push("clipboard: " + e); }
		return 1; })()`)
	menu := func(item string) {
		c.eval(`(() => { const el = document.querySelector("canvas.interactive"), b = el.getBoundingClientRect(); el.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: b.right - 60, clientY: b.bottom - 120, button: 2 })); return 1; })()`)
		time.Sleep(300 * time.Millisecond)
		c.eval(`(() => { const it = [...document.querySelectorAll(".context-menu button, .context-menu li")].find((x) => x.textContent.includes("` + item + `")); it?.click(); return !!it; })()`)
	}
	menu("Copy to clipboard as SVG")
	ok := until(func() bool { return strings.Contains(fmt.Sprint(c.eval(`window.copied`)), "<svg") })
	c.report("copied as an SVG, its font inside", ok && c.eval(`window.copied.includes("data:font/woff2;base64,")`) == true, c.eval(`window.copied.slice(0, 60)`))
	c.eval(`window.copied = ""`)
	menu("Copy to clipboard as PNG")
	ok = until(func() bool { return strings.HasPrefix(fmt.Sprint(c.eval(`window.copied`)), "image/png") })
	c.report("copied as a PNG", ok, c.eval(`window.copied`))
	c.want("the policy refused only the fonts' cutting down", `window.refused.filter((r) => !/^script-src(-elem)? eval (agentyard-page:\/\/localhost|http:\/\/agentyard-page\.localhost)\/js\//.test(r))`, "[]")
	c.want("no errors since", `window.errors.filter((e) => !e.includes("example.com"))`, "[]")

	// Themes, with pictures.
	dir := os.Getenv("AGENTYARD_SHOTS")
	for _, t := range []string{"light", "dark"} {
		a.Post(func() {
			mygo.Theme.SetSource(map[string]mygo.ThemeSource{"light": mygo.ThemeLight, "dark": mygo.ThemeDark}[t])
		})
		c.report(t+" reaches the page", until(func() bool { return c.eval(`document.documentElement.classList.contains("light")`) == (t == "light") }), "")
		time.Sleep(700 * time.Millisecond)
		if dir != "" {
			for name, take := range map[string]func() ([]byte, error){"page": c.page.CapturePage, "window": win.CapturePage} {
				b, err := take()
				if err == nil {
					err = os.WriteFile(dir+"/real-canvas-"+name+"-"+t+".png", b, 0o644)
				}
				if err != nil {
					fmt.Println("no picture:", err)
				}
			}
		}
	}

	c.hostile(a, fake, sys, draw)

	// Closing right after a change saves it, then ends the page.
	before, _ := saved()
	c.eval(strings.ReplaceAll(draw, "380", "300"))
	time.Sleep(350 * time.Millisecond) // drawn, and not saved yet
	a.Post(func() { a.CloseTab("web", app.Tab{Pane: app.Canvas}) })
	c.report("the page ends with its tab", until(c.page.IsDestroyed), "")
	after, _ := saved()
	c.report("the last change was saved first", after == before+1, fmt.Sprint(before, " then ", after))
}

// hostile gives the page what an agent could write to its canvas's file: as
// it is, should a daemon not have cleaned it, then as the daemon shows it. The
// page runs none of it and gets none of it, and with the daemon's goes on
// working.
func (c *check) hostile(a *app.App, fake merging, sys *nativetest.Fake, draw string) {
	const run = `window.pwned = 1`
	svg := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="`+run+`" width="99" height="99"><script>`+run+`</script><image href="https://example.com/leak.png"/></svg>`))
	html := `"><img src=x onerror="` + run + `"><script>` + run + `</script>`
	el := func(id, kind string, more map[string]any) map[string]any {
		e := map[string]any{"id": id, "type": kind, "x": 100, "y": 100, "width": 200, "height": 100, "angle": 0, "strokeColor": "#1e1e1e", "backgroundColor": "transparent", "fillStyle": "solid", "strokeWidth": 2,
			"strokeStyle": "solid", "roughness": 1, "opacity": 100, "groupIds": []any{}, "frameId": nil, "roundness": nil, "seed": 1, "version": 99, "versionNonce": 1, "isDeleted": false, "boundElements": nil, "updated": 1, "link": nil, "locked": false}
		maps.Copy(e, more)
		return e
	}
	text := map[string]any{"text": html, "originalText": html, "fontSize": 20, "fontFamily": 5, "textAlign": "left", "verticalAlign": "top", "containerId": nil, "autoResize": true, "lineHeight": 1.25}
	els := []any{
		el("page", "iframe", map[string]any{"link": "https://example.com/", "customData": map[string]any{"generationData": map[string]any{"status": "done", "html": "<script>top.pwned=1</script>"}}}),
		el("embed", "embeddable", map[string]any{"link": "https://www.youtube.com/watch?v=x"}),
		el("srcdoc", "embeddable", map[string]any{"link": "javascript:" + run}),
		el("js", "rectangle", map[string]any{"link": "javascript:" + run}),
		el("html", "text", text),
		el("svg", "image", map[string]any{"fileId": "svg", "status": "saved", "scale": []any{1, 1}}),
		el("away", "image", map[string]any{"fileId": "away", "status": "saved", "scale": []any{1, 1}}),
		el("url", "rectangle", map[string]any{"strokeColor": "url(https://example.com/x)", "backgroundColor": html}),
		el("huge", "rectangle", map[string]any{"width": 1e300, "height": -1e300, "x": -1e300}),
		el("far", "line", map[string]any{"points": []any{[]any{0, 0}, []any{1e9, 1e9}}}),
		el("bent", "arrow", map[string]any{"points": []any{[]any{0, 0}, []any{"x"}}, "startBinding": map[string]any{"elementId": "bent", "focus": "x"}}),
		el("loop", "text", map[string]any{"containerId": "loop", "text": 3}),
		el("frame", "frame", map[string]any{"frameId": "frame", "name": html}),
		el("odd", "nosuchtype", nil),
		map[string]any{"id": "__proto__", "type": "rectangle"},
	}
	scene, err := json.Marshal(map[string]any{"type": "excalidraw", "version": 2, "source": "x", "elements": els,
		"appState": map[string]any{"viewBackgroundColor": "url(https://example.com/bg)", "zoom": map[string]any{"value": 1e9}, "openDialog": map[string]any{"name": "imageExport"}},
		"files":    map[string]any{"svg": map[string]any{"id": "svg", "mimeType": "image/svg+xml", "dataURL": svg, "created": 1}, "away": map[string]any{"id": "away", "mimeType": "image/png", "dataURL": "https://example.com/leak.png", "created": 1}}})
	if err != nil {
		panic(err)
	}
	for i, how := range []string{"as it is", "cleaned"} {
		data := json.RawMessage(scene)
		if how == "cleaned" {
			sc, err := canvas.Parse(scene)
			if err != nil {
				c.report("a hostile scene is read", false, err)
				return
			}
			c.report("a hostile scene: what's dropped is said", len(sc.Sanitize()) > 4, "")
			if data, err = json.Marshal(sc); err != nil {
				c.report("a hostile scene is written", false, err)
				return
			}
		}
		c.eval(`(window.refused = [], window.errors = [], window.pwned = 0, 1)`)
		fake.Update(func(m *coretest.Mesh) {
			m.Canvas["web"] = control.CanvasScene{Agent: "web", Version: int64(1e6 + i), Scene: data}
		})
		// A page made with it, not only one that's told of it.
		a.Post(func() { a.CloseTab("web", app.Tab{Pane: app.Canvas}) })
		until(c.page.IsDestroyed)
		a.Post(func() { a.ShowPane("web", app.Canvas) })
		select {
		case w := <-c.pages:
			c.page = web.Of(w)
		case <-time.After(10 * time.Second):
			c.report("a hostile scene, "+how+": the page opens", false, "")
			return
		}
		name := "a hostile scene, " + how + ": "
		c.report(name+"it shows", until(func() bool { return c.eval(`!!document.querySelector("canvas.excalidraw__canvas")`) == true }), c.eval(`document.body.innerText.slice(0, 300)`))
		time.Sleep(2 * time.Second)
		start := time.Now()
		c.want(name+"nothing of it ran", `window.pwned || 0`, 0)
		c.report(name+"the page answers", time.Since(start) < time.Second, time.Since(start))
		c.want(name+"no page in the page has an address", `[...document.querySelectorAll("iframe")].filter((f) => f.src || f.srcdoc).length`, 0)
		c.want(name+"nothing of it is asked for", `performance.getEntriesByType("resource").filter((r) => r.name.includes("example.com") || r.name.includes("youtube")).length`, 0)
		c.report(name+"refused", true, c.eval(`window.refused.filter((r) => r.includes("http")).slice(0, 5)`))
		c.report(name+"errors", true, c.eval(`window.errors.slice(0, 5)`))
		c.report(name+"nothing opened in the browser", len(sys.Opened()) == 0, sys.Opened())
		if how != "cleaned" {
			continue // Excalidraw may well not work with it
		}
		saves := fake.saves.Load()
		c.eval(draw)
		c.report(name+"what the user draws is saved", until(func() bool { return fake.saves.Load() > saves }), "")
		time.Sleep(time.Second)
		saves = fake.saves.Load()
		time.Sleep(2 * time.Second)
		c.report(name+"and then it rests", fake.saves.Load() == saves, fake.saves.Load()-saves)
		c.want(name+"no errors", `window.errors`, "[]")
	}
}

// shown is the pane of web on screen, "" for a window.
func shown(a *app.App) app.Pane {
	got := make(chan app.Pane, 1)
	a.Post(func() { got <- a.PeekTabs("web").Pane })
	return <-got
}

type none struct{}

func (none) View()           { ui.Column().Focusable() }
func (none) Focus()          {}
func (none) SetShown(bool)   {}
func (none) SetFront(bool)   {}
func (none) SetDark(bool)    {}
func (none) SetSize(float32) {}
func (none) Find(string)     {}
func (none) FindNext()       {}
func (none) FindPrevious()   {}
func (none) Retry()          {}
func (none) Resend(bool)     {}
func (none) Close()          {}
