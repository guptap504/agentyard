//go:build e2e && (darwin || windows || linux)

// Command check runs the browser pane's pages in the real engine, in a window
// that takes no focus, against sites of its own, and checks what tests with a
// stand-in for the engine can't. `make browser-check` runs it:
//
//	check <agentyard-browser> <the framework, or its folder on Windows> <folder for pictures>
package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/browser"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// seenPage is a page and what was told of it.
type seenPage struct {
	app.Page
	mu    sync.Mutex
	state app.PageState
	said  []string // events, in order
	marks map[string]string
	been  []string // the addresses it came to, as the history has them (ui/browser's note)
}

func (p *seenPage) say(what, value string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.said = append(p.said, what+" "+value)
	if p.marks == nil {
		p.marks = map[string]string{}
	}
	p.marks[what] = value
}

func (p *seenPage) at() app.PageState { p.mu.Lock(); defer p.mu.Unlock(); return p.state }
func (p *seenPage) mark(w string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.marks[w]
}

var (
	engine  app.Engine
	win     *mygo.Window
	shown   *ui.Signal[*seenPage]
	aside   *ui.Signal[bool] // what's beside the page is wide
	listed  *ui.Signal[bool] // a list of the app's is over the page
	chosen  atomic.Int32     // times that its row was
	opened  = make(chan *seenPage, 10)
	failed  int
	answers = map[string]func(answer func(bool, string, string)){
		"alert":   func(a func(bool, string, string)) { a(true, "", "") },
		"confirm": func(a func(bool, string, string)) { a(false, "", "") },
		"prompt":  func(a func(bool, string, string)) { a(true, "typed", "") },
		"login":   func(a func(bool, string, string)) { a(true, "me", "test-secret") },
		"leave":   func(a func(bool, string, string)) { a(true, "", "") },
	}
	upload string
	data   string // the engine's
	// An ad blocker's folder, for the part "ads": CHECK_ADS.
	blocker = os.Getenv("CHECK_ADS")
	profile string // of the pages made from now on
)

func (p *seenPage) options(url string) app.PageOptions {
	return app.PageOptions{
		URL: url, Profile: profile,
		OnState: func(s app.PageState) {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.state = s; os.Getenv("CHECK_TRACE") != "" {
				fmt.Printf("      %+v\n", s)
			}
			if strings.HasPrefix(s.URL, "http") && !s.Loading && s.Error == "" && s.Title != "" && (len(p.been) == 0 || p.been[len(p.been)-1] != s.URL) {
				p.been = append(p.been, s.URL)
			}
		},
		OnIcon:  func(b []byte) { p.say("icon", string(b[1:4])) },
		OnHover: func(u string) { p.say("hover", u) },
		OnZoom:  func(steps int) { p.say("zoom", fmt.Sprint(steps)) },
		OnFind: func(f app.TermFind) {
			if !f.Searching {
				p.say("find", fmt.Sprintf("%d of %d", f.Active, f.Count))
			}
		},
		OnOpen: func(url string, behind bool, adopt func(app.PageOptions) app.Page) {
			p.say("open", fmt.Sprint(filepath.Base(url), " behind:", behind))
			x := &seenPage{}
			x.Page = adopt(x.options(url))
			opened <- x
		},
		OnGone: func(why string) {
			p.say("gone", why)
			b, _ := os.ReadFile(filepath.Join(data, "log.txt"))
			fmt.Printf("      gone: %s\n%s", why, b[max(0, len(b)-3000):]) // what fails after it fails for this
		},
		OnClose: func() { p.say("close", "") },
		OnDownload: func(d app.Download) {
			if d.Done || d.Err != "" {
				p.say("download", fmt.Sprint(d.Name, " ", d.Got, " ", d.Err))
				_ = os.Remove(d.Path)
			}
		},
		Ask: func(q app.PageQuestion, answer func(bool, string, string)) {
			p.say("ask", fmt.Sprintf("%s %q first=%q", q.Kind, q.Text, q.First))
			if q.Kind == "allow" { // never the clipboard, which is the user's
				go answer(strings.Contains(q.Text, "fonts"), "", "")
				return
			}
			go answers[q.Kind](answer)
		},
		Files: func(title string, multiple, folder bool, answer func([]string)) { answer([]string{upload}) },
		Menu: func(c app.PageClick) []kit.MenuItem {
			p.say("menu", fmt.Sprint(filepath.Base(c.Link), " editable:", c.Editable))
			return nil
		},
	}
}

// open makes a page and shows it.
func open(url string) *seenPage {
	p := &seenPage{}
	mygo.RunOnMain(func() {
		var err error
		if p.Page, err = engine.NewPage(p.options(url)); err != nil {
			fmt.Println("NewPage:", err)
			os.Exit(1)
		}
	})
	show(p)
	return p
}

// list is one as the address field has, under a field beside the page.
func list() {
	cb := ui.ComboboxBase(ui.NewSignal(""))
	cb.Input.Label("Address").Style(s.Width(96), s.Height(28))
	cb.Popup(func(panel ui.Element) {
		panel.Style(kit.Suggestions, s.Width(400))
		cb.Item("row").Label("Row").Style(s.Width(s.Fill), s.Height(80), s.Background(listColor)).OnClick(func() { chosen.Add(1) })
	})
	cb.SetOpen(true)
}

var listColor = s.RGB(200, 30, 90)

func show(p *seenPage) {
	win.Update(func() { shown.Set(p) })
	if p != nil {
		mygo.RunOnMain(p.Focus)
	}
}

func do(f func()) { mygo.RunOnMain(f) }

// within is how long the next check may take: the first page waits for the
// engine's own first start.
var within = 40 * time.Second

func check(name string, ok func() bool, more func() string) {
	end := time.Now().Add(within)
	within = 6 * time.Second
	for time.Now().Before(end) {
		if ok() {
			fmt.Println("ok   ", name)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	failed++
	fmt.Println("FAIL ", name, "—", more())
}

func (p *seenPage) title(name, want string) {
	check(name, func() bool { return p.at().Title == want }, func() string { return fmt.Sprintf("%+v, wanted the title %q", p.at(), want) })
}

func (p *seenPage) told(name, what, want string) {
	check(name, func() bool { return p.mark(what) == want }, func() string { return fmt.Sprintf("%s was %q, wanted %q", what, p.mark(what), want) })
}

func main() {
	if len(os.Args) != 4 {
		fmt.Println("usage: check <agentyard-browser> <framework> <pictures>")
		os.Exit(2)
	}
	program, framework, dir := os.Args[1], os.Args[2], os.Args[3]
	var err error
	data, err = os.MkdirTemp("", "ay-browser-")
	if err != nil {
		panic(err)
	}
	time.AfterFunc(100*time.Second, func() { fmt.Println("FAIL  it took over 100 seconds"); os.Exit(1) })
	mygo.App.SetName("agentyard browser check")
	mygo.App.OnReady(func() {
		queue := make(chan func(), 10000)
		engine = browser.New(browser.Options{
			Program: func() (string, error) { return program, nil }, Data: data, Framework: func() (string, bool) { return framework, true },
			Ads:  func() (string, []string) { return blocker, nil },
			Post: func(f func()) { queue <- f }, Window: func() *mygo.Window { return win },
		})
		go func() {
			for f := range queue {
				win.Update(f)
			}
		}()
		shown, aside, listed = ui.NewSignal[*seenPage](nil), ui.NewSignal(false), ui.NewSignal(false)
		slide := &ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond}, Size: true}
		win = mygo.NewWindow(mygo.WindowOptions{Title: "agentyard browser check", Width: 900, Height: 640, DisableFocus: true, Content: ui.View(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Height(s.Fill), s.NoShrink(true), s.Background(s.RGB(40, 44, 60)), ui.Animate(slide), s.Dynamic(func() s.Attr {
					if aside.Get() {
						return s.Width(356)
					}
					return s.Width(100)
				})).Children(func() { ui.Show(listed, list) })
				ui.Column().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
					ui.DynamicOn(shown.Get, func(p *seenPage) {
						if p != nil {
							p.View()
						}
					})
				})
			})
		})})
		seen(win)
		go func() {
			all(data, dir)
			do(engine.Close)
			_ = os.RemoveAll(data)
			fmt.Println(failed, "failed")
			os.Exit(min(failed, 1))
		}()
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Println(err)
	}
}

const head = `<!DOCTYPE html><meta charset=utf-8><link rel=icon href=/icon.png><style>*{margin:0;font:16px sans-serif}button,a,input,select{position:absolute;left:20px;width:200px;height:30px;display:block}</style><script>const $=i=>document.getElementById(i),t=v=>document.title=v</script>`

// painted has a page say its title once it's on the screen: like Chrome,
// Chromium drops what a page is sent before its first paint.
const painted = `<script>const shown=v=>requestAnimationFrame(()=>requestAnimationFrame(()=>setTimeout(()=>t(v))))</script>`

var pages = map[string]string{
	"/one": head + `<title>one</title><body style="background:#008080"><button style="top:20px" onclick="t('clicked '+event.detail)">Press</button>
<a style="top:70px" href=/two target=_blank>two in a tab</a><a style="top:120px" href=/two>two here</a>
<button style="top:170px" onclick="window.open('/child')">child</button>
<button style="top:220px" onclick="alert('hi');t('c:'+confirm('sure?')+' p:'+prompt('name?','x'))">questions</button>
<a style="top:270px" href=/file.txt download>save</a>
<input type=file id=f style="top:320px" onchange="t('file '+this.files[0].name+' '+this.files[0].size)">
<script>onmessage=e=>t('child said '+e.data)</script>`,
	"/two":      head + `<title>two</title><p style="padding:80px">needle, needle and a needle</p>`,
	"/untitled": `<!DOCTYPE html><p>no title`,
	"/child":    head + `<title>child</title><script>opener.postMessage('hello','*')</script>`,
	"/type":     head + painted + `<title>…</title><script>shown('type')</script><form action=/two onsubmit="setTimeout(()=>0)"><input id=i name=q style="top:20px" oninput="t(this.value)"></form><select id=l style="top:80px" onchange="t('chose '+this.value)"><option>a<option>b<option>c</select>`,
	"/keys":     head + painted + `<title>…</title><script>shown('keys')</script><script>onkeydown=e=>t([e.key,e.code,e.keyCode,e.metaKey||e.ctrlKey,e.shiftKey].join())</script>`,
	"/sound":    head + painted + `<title>…</title><script>shown('sound')</script><button style="top:20px" onclick="$('a').play().then(()=>t('playing'))">play</button><audio id=a loop src=/silence.wav></audio>`,
	"/dark":     head + `<script>t(matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light')</script>`,
	"/leave":    head + painted + `<title>…</title><script>shown('leave')</script><input id=i style="top:20px"><script>onbeforeunload=e=>e.preventDefault()</script>`,
	"/allow": head + painted + `<title>…</title><script>shown('allow')</script><button style="top:20px" onclick="navigator.clipboard.readText().then(()=>t('read'),e=>t(e.name))">copied</button>
<button style="top:70px" onclick="queryLocalFonts().then(f=>t('fonts '+(f.length>0)),e=>t(e.name))">fonts</button>`,
	"/width": head + `<script>t(innerWidth);onresize=()=>t(innerWidth)</script>`,
	"/frame": head + `<title>frame</title><iframe src=/type style="border:0;width:400px;height:200px"></iframe>`,
	// When a click, a move, a scroll and a key say that they were; and a click
	// and a key change the page as an app of one page does.
	"/when": head + painted + `<title>…</title><body style="height:3000px"><p id=p>here</p><script>shown('when');const seen={};for(const n of ['wheel','mousemove','mousedown','keydown'])addEventListener(n,e=>{const ago=performance.now()-e.timeStamp;seen[n]=ago<400?'now':Math.round(ago)+' ms ago';t(Object.keys(seen).sort().map(k=>k+' '+seen[k]).join())},{passive:true});
let n=0;for(const x of ['click','keydown'])addEventListener(x,()=>setTimeout(()=>{history.pushState({},'','/when?'+ ++n);const b=document.createElement('main');b.style='display:block;font-size:40px';b.textContent=('page '+n+' of an app that draws another without loading it. ').repeat(12);$('p').replaceChildren(b)},20))</script>`,
	// Its left edge says how far it's scrolled: a colour for each line.
	"/long": head + `<title>…</title><div id=d style="width:24px"></div><script>let s='';for(let y=0;y<8000;y++)s+='<p style="height:1px;background:rgb('+[y>>8&15,y>>4&15,y&15].map(v=>v*17)+')"></p>';$('d').innerHTML=s;for(let y=0;y<8000;y+=40)document.body.insertAdjacentHTML('beforeend','<span style="position:absolute;left:60px;top:'+y+'px">A line of text to scroll, number '+y/40+', as wide as many are on a page.</span>');t('long')</script>`,
	// With what makes scrolling costly.
	"/heavy": head + `<title>…</title><div id=d style="width:24px"></div><script>let s='';for(let y=0;y<8000;y++)s+='<p style="height:1px;background:rgb('+[y>>8&15,y>>4&15,y&15].map(v=>v*17)+')"></p>';$('d').innerHTML=s;for(let y=0;y<8000;y+=40)document.body.insertAdjacentHTML('beforeend','<span style="position:absolute;left:60px;top:'+y+'px">A line of text to scroll, number '+y/40+', as wide as many are on a page.</span>');for(let i=0;i<300;i++)document.body.insertAdjacentHTML('beforeend','<div style="position:absolute;left:'+(400+i%4*90)+'px;top:'+i*26+'px;width:80px;height:90px;border-radius:12px;box-shadow:0 4px 24px #0006;background:linear-gradient('+i*7+'deg,#fa0,#08f);filter:saturate(1.4)"></div>');document.body.insertAdjacentHTML('beforeend','<header style="position:fixed;left:40px;right:0;top:0;height:60px;backdrop-filter:blur(16px);background:#fff8">A header</header>');addEventListener('scroll',()=>{const e=performance.now()+4;while(performance.now()<e);});t('heavy')</script>`,
	// How far a pinch took it, and whether it heard of fingers. Its middle is
	// for fingers that go up and down only, as rows of cards are.
	"/pinch": head + painted + `<title>…</title><body style="width:3000px;height:3000px"><div style="position:absolute;left:250px;top:150px;width:100px;height:100px;background:#fa0;touch-action:pan-y"></div><script>shown('pinch');const seen=new Set(),v=visualViewport;for(const n of ['touchstart','touchmove','touchend','touchcancel','pointerdown','pointermove','pointerover','pointercancel','click','contextmenu','gotpointercapture'])for(const x of [window,document,document.body])x.addEventListener(n,e=>{if(e.pointerType!=='mouse')seen.add(n)},{capture:true,passive:false});let was='';setInterval(()=>{const w=[v.scale.toFixed(2),Math.round(v.pageLeft),Math.round(v.pageTop),[...seen]].join(' ');if(w!==was&&document.title!=='…')t(was=w)},50)</script>`,
	"/map":   head + painted + `<title>…</title><script>shown('map');let by=0;addEventListener('wheel',e=>{e.preventDefault();by+=e.ctrlKey?e.deltaY:1e6;t('map '+Math.round(by)+' '+visualViewport.scale)},{passive:false})</script>`,
	// Rows: one that scrolls, one that keeps its scroll, one that a script
	// scrolls, and the page itself.
	"/sides": head + painted + `<title>…</title><style>div{position:absolute;left:0;width:500px;height:80px;overflow-x:auto;background:#cde}i{display:block;width:1500px;height:40px}</style><script>shown('sides')</script><div style="top:0" onscroll="t('sides '+Math.round(this.scrollLeft))"><i></i></div><div style="top:100px;overscroll-behavior-x:contain"><i></i></div><div id=d style="top:200px"></div><script>$('d').addEventListener('wheel',e=>e.preventDefault(),{passive:false})</script>`,
	// Which kinds of workers answer: its own, one of a worker, one for sound, and
	// one of a frame from another site.
	"/workers": head + `<title>…</title><script>const seen=new Set(),say=n=>{seen.add(n);t([...seen].sort().join())};
const js=s=>URL.createObjectURL(new Blob([s],{type:'text/javascript'})),work=(s,n)=>new Worker(js(s)).onmessage=()=>say(n);
if(top===self){work('postMessage(1)','own');work('new Worker(URL.createObjectURL(new Blob(["postMessage(1)"]))).onmessage=()=>postMessage(1)','inner');
new OfflineAudioContext(1,128,44100).audioWorklet.addModule(js('')).then(()=>say('sound'));onmessage=()=>say('framed');
const f=document.createElement('iframe');f.src=location.href.replace('127.0.0.1','localhost');document.documentElement.append(f)}
else work('postMessage(1)','own'),setInterval(()=>seen.size&&top.postMessage(1,'*'),50)</script>`,
	"/mouse": head + `<script>t(['(pointer:fine)','(hover:hover)'].map(q=>matchMedia(q).matches))</script>`,
	// How often its animations get a turn.
	"/moves": head + `<title>…</title><script>let n=0;const f=()=>{n++;requestAnimationFrame(f)};f();setInterval(()=>{t(n);n=0},1000)</script>`,
	// Who was here before, by a cookie that stays, one of the session's and the
	// page's storage; and then it's who the address says.
	"/who":    head + painted + `<title>…</title><button style="top:20px" onclick="window.open('/who')">another</button><script>const had=n=>(document.cookie.match(n+'=(\\w+)')||[,'nobody'])[1];shown(['stays','session'].map(had).concat(localStorage.who||'nobody').join());const me=location.search.slice(1);if(me){document.cookie='stays='+me+';max-age=99999';document.cookie='session='+me;localStorage.who=me}</script>`,
	"/closes": head + painted + `<title>…</title><script>shown('closes')</script><button style="top:20px" onclick="window.close()">close</button>`,
}

func site() http.Handler {
	m := http.NewServeMux()
	for path, body := range pages {
		m.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, body)
		})
	}
	m.Handle("/moved", http.RedirectHandler("/untitled", http.StatusFound))
	m.HandleFunc("/file.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="agentyard browser check.txt"`)
		fmt.Fprint(w, "hello")
	})
	m.HandleFunc("/secret", func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "me" || p != "test-secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="the vault"`)
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, "<title>in</title>")
	})
	m.HandleFunc("/adhandler/ad-server.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, "t('an ad')")
	})
	m.HandleFunc("/ads", func(w http.ResponseWriter, r *http.Request) { // the ad is another site's
		fmt.Fprintf(w, `%s<title>…</title><script src="http://localhost:%s/adhandler/ad-server.js?ad_pos=1" onerror="t('no ad')"></script>`, head, r.Host[strings.LastIndex(r.Host, ":")+1:])
	})
	m.HandleFunc("/icon.png", func(w http.ResponseWriter, r *http.Request) {
		m := image.NewRGBA(image.Rect(0, 0, 32, 32))
		draw.Draw(m, m.Bounds(), image.NewUniform(color.RGBA{200, 30, 30, 255}), image.Point{}, draw.Src)
		_ = png.Encode(w, m)
	})
	m.HandleFunc("/silence.wav", func(w http.ResponseWriter, r *http.Request) {
		const n = 8000 * 2
		b := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
		binary.LittleEndian.PutUint32(b[4:], 36+n)
		binary.LittleEndian.PutUint32(b[40:], n)
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(append(b, make([]byte, n)...))
	})
	return m
}

func all(data, dir string) {
	web := httptest.NewServer(site())
	defer web.Close()
	secure := httptest.NewTLSServer(site())
	defer secure.Close()
	upload = filepath.Join(data, "up.txt")
	_ = os.WriteFile(upload, []byte("12345"), 0o600)
	u := func(p string) string { return web.URL + p }

	// The checks are in parts that can run at the same time, each in a
	// process of its own: CHECK_PART.
	for _, part := range []struct {
		name string
		run  func(u func(string) string, secure, dir string)
	}{{"links", links}, {"text", typing}, {"rest", rest}, {"gestures", gestures}, {"system", system}, {"pace", pace}, {"ads", ads}, {"profiles", profiles}} {
		if only := os.Getenv("CHECK_PART"); only == "" || only == part.name {
			part.run(u, secure.URL, dir)
		}
	}
	show(nil)
	time.Sleep(9 * time.Second) // it lingers
	check("the engine ends once no page is open", func() bool { return !running(data) }, func() string { return "it still runs" })
}

// ads is with an ad blocker, and as the user turns it off and on.
func ads(u func(string) string, _, _ string) {
	if blocker == "" {
		return
	}
	begin := time.Now()
	p := open(u("/ads"))
	p.title("the first page has no ad", "no ad")
	fmt.Println("      first page after", time.Since(begin).Round(time.Millisecond))
	allow := func(name string, sites ...string) {
		told := make(chan error, 1)
		do(func() { engine.AllowAds(sites, func(err error) { told <- err }) })
		select {
		case err := <-told:
			check(name, func() bool { return err == nil }, func() string { return err.Error() })
		case <-time.After(10 * time.Second):
			check(name, func() bool { return false }, func() string { return "no answer" })
		}
		do(func() { p.Reload(false) })
	}
	allow("a site may have them", "127.0.0.1")
	p.title("and has", "an ad")
	allow("and not any more")
	p.title("so it has none", "no ad")
	was := blocker
	for _, to := range []struct{ dir, title string }{{"", "an ad"}, {was, "no ad"}} {
		do(func() {
			p.Close()
			blocker = to.dir
			engine.Restart()
		})
		within = 20 * time.Second
		p = open(u("/ads"))
		p.title(map[bool]string{true: "a new start without it", false: "and one with it"}[to.dir == ""], to.title)
	}
	do(p.Close)
}

// profiles is the user's pages with the sign-ins that all agents share, and with
// an agent's own.
func profiles(u func(string) string, _, _ string) {
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	at := func(name string) string { return filepath.Join(data, "profile", "own-"+name) }
	there := func(name string) bool { _, err := os.Stat(at(name)); return err == nil }
	was := func(who string) string { return who + "," + who + "," + who }
	var pages []*seenPage
	end := func() {
		show(nil)
		for _, p := range pages {
			do(p.Close)
		}
		pages, profile = nil, ""
	}
	in := func(name, to string) *seenPage {
		profile = name
		if to != "" {
			to = "?" + to
		}
		p := open(u("/who" + to))
		pages = append(pages, p)
		return p
	}
	first := in("", "shared")
	first.title("nobody was in the shared one", was("nobody"))
	begin := time.Now()
	within = 20 * time.Second
	pa := in(a, "anna")
	pa.title("nor in an agent's own", was("nobody"))
	fmt.Println("      its first page after", time.Since(begin).Round(time.Millisecond))
	in(b, "ben").title("nor in another's", was("nobody"))
	in("", "").title("the shared one knows its own", was("shared"))
	in(b, "").title("and so does the other's", was("ben"))
	pa2 := in(a, "")
	pa2.title("and the first", was("anna"))
	click(pa2, 60, 35, 0)
	x := <-opened
	pages = append(pages, x)
	show(x)
	x.title("a window that its page opens is in it too", was("anna"))
	if blocker != "" {
		p := open(u("/ads"))
		pages = append(pages, p)
		p.title("it has the ad blocker", "no ad")
		told := make(chan error, 1)
		do(func() { engine.AllowAds([]string{"127.0.0.1"}, func(err error) { told <- err }) })
		check("which is told of a site", func() bool { return len(told) == 1 && <-told == nil }, func() string { return "it wasn't" })
		do(func() { p.Reload(false) })
		p.title("and leaves it alone", "an ad")
	}
	// Written, and the engine ends at once.
	in(a, "alice").title("somebody else comes", was("anna"))
	in("", "all").title("in both", was("shared"))
	do(func() { engine.KeepProfiles([]string{a}) })
	check("a profile of nobody's stays while Chromium runs", func() bool { return there(b) }, func() string { return "it's gone" })
	end()
	do(engine.Restart)
	within = 15 * time.Second
	check("and then goes", func() bool { return !there(b) && there(a) }, func() string { return fmt.Sprint(there(a), there(b)) })
	within = 20 * time.Second
	in(a, "").title("the own one is there after a new start", was("alice"))
	in("", "").title("and the shared one", was("all"))
	in(b, "").title("the one that was deleted has nothing", was("nobody"))
	end()
	do(func() { engine.KeepProfiles(nil); engine.Restart() })
	within = 15 * time.Second
	check("the last goes too", func() bool { return !there(a) && !there(b) }, func() string { return "it's there" })
	within = 20 * time.Second
	in("", "").title("and the shared one stays", was("all"))
	end()
}

func links(u func(string) string, _, dir string) {
	begin := time.Now()
	p := open(u("/one"))
	defer func() { do(p.Close) }()
	p.title("a page opens", "one")
	fmt.Println("      first page after", time.Since(begin).Round(time.Millisecond))
	p.told("its icon", "icon", "PNG")
	check("there's nothing to go back to", func() bool { return !p.at().Back && !p.at().Loading }, func() string { return fmt.Sprint(p.at()) })
	check("it's painted", func() bool {
		m := picture(win, filepath.Join(dir, "one.png"))
		b := m.Bounds()
		r, g, bl, _ := m.At(b.Dx()*3/4, b.Dy()*3/4).RGBA()
		return r>>8 < 60 && g>>8 > 90 && bl>>8 > 90
	}, func() string { return "see one.png" })
	click(p, 60, 35, 0)
	p.title("a click", "clicked 1")
	hover(p, 60, 85)
	p.told("the link under the pointer", "hover", u("/two"))
	rightClick(p, 60, 85)
	p.told("a right click on a link", "menu", "two editable:false")

	click(p, 60, 85, 0)
	x := <-opened
	p.told("a link for a new tab", "open", "two behind:false")
	x.title("the new tab loads", "two")
	do(x.Close)
	click(p, 60, 135, command)
	x = <-opened
	p.told("a click with ⌘ or Ctrl", "open", "two behind:true")
	x.title("the page behind loads", "two")
	do(x.Close)
	click(p, 60, 185, 0)
	x = <-opened
	p.title("a script's window talks to its opener", "child said hello")
	do(x.Close)
	time.Sleep(100 * time.Millisecond) // the page is on the screen again: until then Chromium drops clicks
	click(p, 60, 235, 0)
	p.title("alert, confirm and prompt", "c:false p:typed")
	click(p, 60, 285, 0)
	p.told("a download", "download", "agentyard browser check.txt 5 ")
	click(p, 60, 335, 0)
	p.title("a file to upload", "file up.txt 5")

	click(p, 60, 135, 0)
	p.title("a link here", "two")
	check("there's a page to go back to", func() bool { return p.at().Back && !p.at().Loading }, func() string { return fmt.Sprint(p.at()) })
	do(func() { p.Find("needle", false) })
	p.told("find", "find", "1 of 3")
	do(func() { p.Find("needle", false) })
	p.told("find the next", "find", "2 of 3")
	do(func() { p.Find("", false) })
	do(p.Back)
	p.title("back", "one")
	do(p.Forward)
	p.title("forward", "two")

	do(func() { p.Load(u("/when")) })
	p.title("load", "when")
	hover(p, 60, 100)
	wheel(p, -1)
	time.Sleep(300 * time.Millisecond)
	click(p, 60, 100, 0)
	for i := range 3 { // Chromium ends a page changed by one that's no later than its last change (YouTube's)
		time.Sleep(700 * time.Millisecond)
		press(p, enter, 0)
		time.Sleep(700 * time.Millisecond)
		click(p, 60, 100, 0)
		check("a key and a click change the page", func() bool { return strings.HasSuffix(p.at().URL, fmt.Sprint("?", 2*i+3)) }, func() string { return p.at().URL + " " + p.mark("gone") })
	}
	time.Sleep(time.Second)
	check("the page lives", func() bool { return p.mark("gone") == "" }, func() string { return p.mark("gone") })
	p.title("events are of now", "keydown now,mousedown now,mousemove now,wheel now")
}

func typing(u func(string) string, _, dir string) {
	p := open(u("/type"))
	defer func() { do(p.Close) }()
	p.title("a form", "type")
	check("no text has the keyboard", func() bool { return !p.at().InText }, func() string { return fmt.Sprint(p.at()) })
	check("nothing typed yet", func() bool { return !p.at().Edited }, func() string { return fmt.Sprint(p.at()) })
	click(p, 60, 35, 0)
	types(p, "one two")
	types(p, "é")
	p.title("typing", "one twoé")
	check("the text has the keyboard", func() bool { return p.at().InText }, func() string { return fmt.Sprint(p.at()) })
	check("something is typed", func() bool { return p.at().Edited }, func() string { return fmt.Sprint(p.at()) })
	press(p, backspace, 0)
	p.title("backspace", "one two")
	wordLeft(p)
	types(p, "x")
	p.title("a word to the left", "one xtwo")
	lineStart(p)
	types(p, "y")
	p.title("to the line's start", "yone xtwo")
	setMarked(p, "に")
	setMarked(p, "日本")
	insert(p, "日本")
	p.title("an input method", "y日本one xtwo")
	_ = picture(win, filepath.Join(dir, "typed.png"))
	click(p, 60, 95, 0)
	time.Sleep(400 * time.Millisecond)
	_ = picture(win, filepath.Join(dir, "list.png"))
	press(p, down, 0)
	press(p, enter, 0)
	p.title("a drop-down", "chose b")
	check("no text has it in a drop-down", func() bool { return !p.at().InText }, func() string { return fmt.Sprint(p.at()) })
	click(p, 60, 35, 0)
	press(p, enter, 0)
	p.title("Enter sends the form", "two")
	check("nothing is typed any more", func() bool { return !p.at().Edited }, func() string { return fmt.Sprint(p.at()) })

	do(func() { p.Load(u("/keys")) })
	p.title("load", "keys")
	press(p, letterK, command)
	p.title("⌘K or Ctrl+K reaches the page", "k,KeyK,75,true,false")
	press(p, escape, 0)
	p.title("Escape too", "Escape,Escape,27,false,false")

	do(func() { p.Load(u("/frame")) })
	p.title("load", "frame")
	time.Sleep(300 * time.Millisecond)
	click(p, 60, 35, 0)
	types(p, "z")
	check("a text in a frame has the keyboard", func() bool { return p.at().InText }, func() string { return fmt.Sprint(p.at()) })
	check("something is typed in a frame", func() bool { return p.at().Edited }, func() string { return fmt.Sprint(p.at()) })

	do(func() { p.Load(u("/leave")) })
	p.title("load", "leave")
	click(p, 60, 35, 0)
	types(p, "q")
	time.Sleep(200 * time.Millisecond)
	do(func() { p.Load(u("/two")) })
	p.title("leaving is asked", "two")
	over(p, u, dir)
	came(u)
}

// came is what the history hears of: where a page ended, once, and nothing of
// one that never came.
func came(u func(string) string) {
	p := open(u("/moved"))
	defer func() { do(p.Close) }()
	there := func(name string, want ...string) {
		for i, x := range want {
			want[i] = u(x)
		}
		check(name, func() bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			return slices.Equal(p.been, want)
		}, func() string { p.mu.Lock(); defer p.mu.Unlock(); return fmt.Sprint(p.been, " wanted ", want) })
	}
	there("the end of a redirect, though it has no title", "/untitled")
	do(func() { p.Load(u("/file.txt")) })
	p.told("a download", "download", "agentyard browser check.txt 5 ")
	do(func() { p.Load("http://127.0.0.1:1/") })
	check("a refused connection", func() bool { return p.at().Error != "" }, func() string { return fmt.Sprint(p.at()) })
	do(func() { p.Load(u("/two")) })
	p.title("load", "two")
	there("nothing of a download, or a page that failed", "/untitled", "/two")
	do(p.Close)
	p = open(u("/file.txt"))
	p.told("a download in a tab of its own", "download", "agentyard browser check.txt 5 ")
	time.Sleep(300 * time.Millisecond)
	there("isn't a page")
}

// over has a list of the app's over a page, where the page has a button.
func over(p *seenPage, u func(string) string, dir string) {
	do(func() { p.Load(u("/one")) })
	p.title("load", "one")
	win.Update(func() { listed.Set(true) })
	check("a list is drawn above the page", func() bool {
		m := picture(win, filepath.Join(dir, "above.png"))
		k := float64(m.Bounds().Dx()) / 900
		r, g, b, _ := m.At(int(300*k), int((float64(m.Bounds().Dy())/k-640+80)*k)).RGBA() // under the title bar, if it's in the picture
		return r>>8 > 150 && g>>8 < 110 && b>>8 < 150
	}, func() string { return "see above.png" })
	if !canTap {
		win.Update(func() { listed.Set(false) })
		return
	}
	tap(p, 60, 45)
	check("a click on it is the list's", func() bool { return chosen.Load() == 1 }, func() string { return fmt.Sprint(chosen.Load(), " clicks") })
	time.Sleep(300 * time.Millisecond)
	check("and not the page's", func() bool { return p.at().Title == "one" }, func() string { return p.at().Title })
	win.Update(func() { listed.Set(false) })
	time.Sleep(300 * time.Millisecond)
	tap(p, 60, 45)
	p.title("once it's gone, it's the page's", "clicked 1")
}

func rest(u func(string) string, secure, dir string) {
	p := open(u("/sound"))
	p.title("a page with sound", "sound")
	click(p, 60, 35, 0)
	check("sound", func() bool { return p.at().Audible }, func() string { return fmt.Sprint(p.at()) })
	do(func() { p.Load(u("/width")) })
	check("no sound any more", func() bool { return !p.at().Audible }, func() string { return fmt.Sprint(p.at()) })
	p.title("the page's width", "800")
	do(func() { p.Zoom(2) })
	p.title("zoom", "400")
	do(func() { p.Zoom(1) })
	p.title("and back", "800")

	do(func() { p.Load(u("/moves")) })
	check("animations get every refresh", func() bool {
		n := 0
		_, _ = fmt.Sscan(p.at().Title, &n)
		hz := refreshRate()
		return n > hz*8/10 && n < hz*12/10
	}, func() string { return p.at().Title + " a second" })
	do(func() { p.Load(u("/workers")) })
	p.title("workers", "framed,inner,own,sound")
	do(func() { p.Load(u("/mouse")) })
	p.title("a mouse", "true,true")
	do(func() { p.Load(u("/dark")) })
	p.title("light", "light")
	if d, ok := engine.(interface{ SetDark(bool) }); ok {
		do(func() { d.SetDark(true) })
		time.Sleep(200 * time.Millisecond)
		do(func() { p.Reload(false) })
		p.title("dark", "dark")
	}
	do(func() { p.Load(u("/secret")) })
	p.title("a name and a password", "in")
	p.told("who wants it", "ask", `login "the vault" first=""`)
	do(func() { p.Load(u("/allow")) })
	p.title("a page that wants more", "allow")
	click(p, 60, 35, 0)
	p.title("the clipboard is refused", "NotAllowedError")
	p.told("reading it is asked", "ask", `allow "read what you copied" first=""`)
	click(p, 60, 85, 0)
	p.title("the fonts are allowed", "fonts true")
	do(func() { p.Load(secure + "/two") })
	p.title("this computer's own certificate", "two")
	do(func() { p.Load("http://127.0.0.1:1/") })
	check("a refused connection", func() bool {
		return strings.Contains(p.at().Error, "refused") || strings.Contains(p.at().Error, "didn't load")
	}, func() string { return fmt.Sprint(p.at()) })
	do(func() { p.Load(u("/two")) })
	check("and then a good page", func() bool { return p.at().Error == "" && p.at().Title == "two" }, func() string { return fmt.Sprint(p.at()) })

	q := open(u("/one"))
	q.title("a second page", "one")
	show(p)
	check("the first is painted again", func() bool {
		m := picture(win, filepath.Join(dir, "again.png"))
		r, g, bl, _ := m.At(m.Bounds().Dx()*3/4, m.Bounds().Dy()*3/4).RGBA()
		return r>>8 > 240 && g>>8 > 240 && bl>>8 > 240
	}, func() string { return "see again.png" })
	do(func() { q.Load("chrome://crash") })
	q.told("a page that crashes", "gone", "The page crashed.")
	do(q.Close)

	do(func() { p.Close() })
	show(nil)
	p = open(u("/one"))
	p.title("a page after the others", "one")
	do(p.Close)
}
