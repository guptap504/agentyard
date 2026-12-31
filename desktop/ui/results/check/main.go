//go:build e2e

// Command check shows pages as an agent could publish them in this system's
// real web view, on a fake daemon, and checks what a test without a window
// can't: that an ordinary page works, that a hostile one is shut in, and that
// a PDF shows. Its window takes no focus. `make results-check` runs it.
package main

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/features"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shell"
	"github.com/guptap504/agentyard/desktop/web"
	"github.com/guptap504/agentyard/internal/results"
)

const index = `<!doctype html><title>Report</title><link rel=stylesheet href="look/style.css"><h1 id=h>Report</h1>
<img id=pic src="img/a%20picture.svg"><p id=out>no script</p><a id=next href="second.html">next</a> <a id=away href="https://example.com/away?q=1">away</a>
<script>window.inline = 1</script><script type=module src="js/app.mjs"></script>`

var site = map[string]string{
	"index.html":        index,
	"look/style.css":    `h1 { color: rgb(1, 2, 3) }`,
	"img/a picture.svg": `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="30"><rect width="40" height="30" fill="red"/></svg>`,
	"js/app.mjs":        `const rows = await (await fetch("data.json")).json(); document.querySelector("#out").textContent = "rows: " + rows.length + new Function("return '!'")();`,
	"js/data.json":      `[]`,
	"data.json":         `[1, 2, 3]`,
	"second.html":       `<!doctype html><h1>Second</h1>`,
	"secret.bin":        "x",
}

type check struct {
	page   *mygo.WebView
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
	var got any
	ok := until(func() bool { got = c.eval(script); return fmt.Sprint(got) == fmt.Sprint(want) })
	c.report(name, ok, got)
}

func until(ok func() bool) bool {
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

func mesh() *coretest.Mesh {
	m := coretest.Sample()
	m.ResultFiles = map[string][]byte{"r-2/1/0": pdf()}
	v := results.Version{N: 1, At: time.Now(), Kind: results.Page}
	for name, text := range site {
		if name == "index.html" {
			v.Main = len(v.Files)
		}
		m.ResultFiles[fmt.Sprintf("r-1/1/%d", len(v.Files))] = []byte(text)
		v.Files = append(v.Files, results.File{Name: name, Size: int64(len(text))})
	}
	m.Results = []results.Result{{ID: "r-1", Agent: "web", Title: "A page", Versions: []results.Version{v}},
		{ID: "r-2", Agent: "web", Title: "A PDF", Seen: 1, Versions: []results.Version{{N: 1, At: time.Now(), Kind: results.PDF, Files: []results.File{{Name: "a.pdf", Size: int64(len(pdf()))}}}}}}
	return m
}

// pdf is one page, black all over but for its edge; or the file
// $AGENTYARD_PDF, to look at with $AGENTYARD_SHOTS.
func pdf() []byte {
	if b, err := os.ReadFile(os.Getenv("AGENTYARD_PDF")); err == nil {
		return b
	}
	var b bytes.Buffer
	var at []int
	b.WriteString("%PDF-1.4\n")
	draw := "0 0 0 rg 20 20 560 752 re f"
	for i, o := range []string{"<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[3 0 R]/Count 1>>", "<</Type/Page/Parent 2 0 R/MediaBox[0 0 600 792]/Contents 4 0 R>>",
		fmt.Sprintf("<</Length %d>>stream\n%s\nendstream", len(draw), draw)} {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	b.WriteString("xref\n0 5\n0000000000 65535 f \n")
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer<</Size 5/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", x)
	return b.Bytes()
}

func main() {
	mygo.App.SetName("agentyard results check")
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	var win *mygo.Window
	fake, sys := coretest.Of(mesh()), &nativetest.Fake{Answer: func(q native.Question) int { return q.Cancel }}
	c := core.New(core.Options{Backend: fake, Sessions: fake, System: sys, CLIPath: "agentyard", CLIBuild: "app", Version: "1.0.0", Quit: func() {}})
	pages, err := web.Maker(func() *mygo.Window { return win })
	if err != nil {
		panic(err)
	}
	got := make(chan app.Web, 4)
	var a *app.App
	a = app.New(app.Options{Core: c, Keys: keys.Here, Wake: func() { win.Update(a.Drain) }, ToFront: func() {}, Quit: func() {},
		Terminal: func(app.TerminalOptions) app.Terminal { return none{} },
		Web: func(o app.WebOptions) (app.Web, error) {
			w, err := pages(o)
			if err == nil {
				got <- w
			}
			return w, err
		}})
	a.Features = features.All(a)
	sh := shell.New(a)
	k := &check{}
	mygo.App.WhenReady(func() {
		kit.RegisterFonts()
		win = mygo.NewWindow(mygo.WindowOptions{Title: "agentyard results check", Width: 1320, Height: 840, Hidden: true, DisableFocus: true, Content: ui.View(sh.View)})
		win.ShowInactive()
		a.Start()
		c.Run()
		go func() {
			until(a.Loaded.Peek)
			a.Post(func() { a.Show(app.View{Kind: app.Results}) })
			k.run(a, win, fake, sys, got)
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

func (c *check) next(pages <-chan app.Web, name string) bool {
	select {
	case w := <-pages:
		c.page = web.Of(w)
		return true
	case <-time.After(8 * time.Second):
		c.report(name+" opens", false, "no page")
		return false
	}
}

func (c *check) run(a *app.App, win *mygo.Window, fake *coretest.Fake, sys *nativetest.Fake, pages <-chan app.Web) {
	if !c.next(pages, "the page") {
		return
	}
	c.want("its module, data and eval work", `document.querySelector("#out")?.textContent`, "rows: 3!")
	c.want("its stylesheet", `getComputedStyle(document.querySelector("#h")).color`, "rgb(1, 2, 3)")
	c.want("its picture, with a space in its name", `document.querySelector("#pic").naturalWidth`, 40)
	c.want("its inline script", `window.inline`, 1)

	refuse := func(name, script string) { c.want(name, script, "refused") }
	refuse("no network", `fetch("https://example.com/").then(() => "loaded", () => "refused")`)
	refuse("no local files", `fetch("file:///etc/hosts").then(() => "loaded", () => "refused")`)
	refuse("no pictures from elsewhere", `new Promise((ok) => { const i = new Image(); i.onload = () => ok("loaded"); i.onerror = () => ok("refused"); i.src = "https://example.com/x.png"; })`)
	refuse("no scripts from elsewhere", `new Promise((ok) => { const s = document.createElement("script"); s.onload = () => ok("loaded"); s.onerror = () => ok("refused"); s.src = "https://example.com/x.js"; document.head.append(s); })`)
	refuse("no websockets", `new Promise((ok) => { try { const w = new WebSocket("wss://example.com"); w.onopen = () => ok("open"); w.onerror = () => ok("refused"); } catch { ok("refused"); } })`)
	refuse("no camera", `navigator.mediaDevices?.getUserMedia ? navigator.mediaDevices.getUserMedia({ video: true }).then(() => "got", () => "refused") : "refused"`)
	refuse("no windows", `window.open("https://example.com") ? "opened" : "refused"`)
	refuse("no Go methods", `window.mygo?.call ? Promise.resolve(window.mygo.call("x.y")).then(() => "called", () => "refused") : "refused"`)
	refuse("no asking the app", `fetch("/anything", { method: "POST", body: "{}" }).then((r) => r.ok ? "answered" : "refused", () => "refused")`)
	refuse("a kind of file the view doesn't know", `fetch("secret.bin").then((r) => r.ok ? "loaded" : "refused", () => "refused")`)
	refuse("no file it doesn't have", `fetch("../../r-2/1/0").then((r) => r.ok ? "loaded" : "refused", () => "refused")`)
	at := c.eval(`location.href`)
	// Not at once: what the app itself has a page run counts as the user's.
	c.eval(`(setTimeout(() => { location.href = "https://example.com/leak?x=1"; }, 1500), 1)`)
	time.Sleep(2 * time.Second)
	c.report("a script can't take the page elsewhere", c.eval(`location.href`) == at, c.eval(`location.href`))
	c.eval(`(document.querySelector("#away").click(), 1)`)
	time.Sleep(700 * time.Millisecond)
	c.report("nor a link", c.eval(`location.href`) == at, c.eval(`location.href`))
	asked := sys.Asked()
	c.report("a link is asked about first, whole", len(asked) > 0 && asked[len(asked)-1].Detail == "https://example.com/away?q=1", asked)
	c.report("nothing opened in the browser", len(sys.Opened()) == 0, sys.Opened())
	c.eval(`(document.querySelector("#next").click(), 1)`)
	c.want("a link to another of its own pages", `document.querySelector("h1").textContent`, "Second")
	c.report("it was seen", until(func() bool { return c.eval(`1`) != nil && len(fake.Calls()) == 1 }), fake.Calls())
	c.picture(win, "page")

	a.Post(func() { a.Show(app.View{Kind: app.Home}) })
	c.report("the page ends as the view goes", until(c.page.IsDestroyed), "")
	fake.Update(func(m *coretest.Mesh) { m.Results = m.Results[1:] })
	a.Post(func() { a.Show(app.View{Kind: app.Results}) })
	if !c.next(pages, "the PDF") {
		return
	}
	select { // the first may be the page before, from the list as it was
	case w := <-pages:
		c.page = web.Of(w)
	case <-time.After(2 * time.Second):
	}
	dark := 0.0
	ok := until(func() bool { dark = c.dark(); return dark > 0.2 })
	c.picture(win, "pdf")
	if !ok && c.eval(`document.visibilityState`) != "visible" {
		fmt.Println("not checked: whether the PDF draws, as nothing of the window is on screen")
		return
	}
	c.report("what the PDF's view has", true, c.eval(`[location.href, document.contentType, document.visibilityState, document.documentElement?.outerHTML.slice(0, 400)]`))
	c.report("the PDF shows: how much of the view is its black page", ok, dark)
}

// dark is how much of the page's picture is black.
func (c *check) dark() float64 {
	b, err := c.page.CapturePage()
	if err != nil {
		return -1
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return -2
	}
	n, all, r := 0, 0, img.Bounds()
	for y := r.Min.Y; y < r.Max.Y; y += 7 {
		for x := r.Min.X; x < r.Max.X; x += 7 {
			if r, g, b, _ := img.At(x, y).RGBA(); r+g+b < 0x3000 {
				n++
			}
			all++
		}
	}
	return float64(n) / float64(max(all, 1))
}

func (c *check) picture(win *mygo.Window, name string) {
	dir := os.Getenv("AGENTYARD_SHOTS")
	if dir == "" {
		return
	}
	for what, take := range map[string]func() ([]byte, error){"view": c.page.CapturePage, "window": win.CapturePage} {
		b, err := take()
		if err == nil {
			err = os.WriteFile(dir+"/real-result-"+name+"-"+what+".png", b, 0o644)
		}
		if err != nil {
			fmt.Println("no picture:", err)
		}
	}
}

// none is a terminal that isn't there.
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
