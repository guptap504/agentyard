//go:build e2e && (darwin || windows || linux)

package drive

// With the real engine, without a window:
// AGENTYARD_BROWSER=bin/agentyard-browser (.dll on Windows) FRAMEWORK=<as for make browser-check> go test -tags e2e ./browser/drive

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/internal/browseproxy"
	"github.com/guptap504/agentyard/internal/browsercheck"
)

// real is a page, 1 unless said, of an engine.
type real struct {
	*running
	page int
}

type running struct {
	mu    sync.Mutex
	in    *json.Encoder
	last  int
	wait  map[int]chan wire.Event
	state map[int]wire.State
}

func (r *running) do(k wire.Command) { r.mu.Lock(); defer r.mu.Unlock(); _ = r.in.Encode(k) }

func (r *real) Call(ctx context.Context, method string, params, result any) error {
	if params == nil {
		params = m{}
	}
	b, _ := json.Marshal(m{"method": method, "params": params})
	c := make(chan wire.Event, 1)
	r.mu.Lock()
	r.last++
	id := r.last
	r.wait[id] = c
	r.mu.Unlock()
	r.do(wire.Command{Do: wire.Tool, Page: r.page, ID: id, Text: string(b)})
	select {
	case ev := <-c:
		if ev.Kind == "error" {
			var e struct{ Message string }
			_ = json.Unmarshal([]byte(ev.Text), &e)
			return fmt.Errorf("%s: %s", method, e.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal([]byte(ev.Text), result)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *real) title() string { r.mu.Lock(); defer r.mu.Unlock(); return r.state[r.page].Title }

const site = `<!DOCTYPE html><meta charset=utf-8><title>start</title><style>body{margin:0;height:4000px}.over{position:fixed;left:0;top:300px;width:300px;height:60px;background:#0008}</style>
<h1>The   shop</h1><nav><a href="/two">Go to two</a></nav>
<button id=b onclick="t('clicked '+event.detail)" oncontextmenu="t('menu');return false" onmouseover="document.body.dataset.over=1">Press me</button>
<button disabled>Not now</button>
<label><input type=checkbox id=c style="position:absolute;opacity:0;width:1px;height:1px" onchange="t('check '+this.checked)"><span>I agree</span></label>
<input id=i aria-label=Name value=old oninput="t('name '+this.value)" onkeydown="if(event.key=='Enter')t('entered')">
<input aria-label=Fixed value=x readonly><input type=date aria-label=Day onchange="t('day '+this.value)">
<div contenteditable aria-label=Note role=textbox oninput="t('note '+this.innerText)">old note</div>
<select aria-label=Size onchange="t('size '+this.value)"><option value=s>Small<option value=l>Large</select>
<p>Some words with an <b>important</b> part.</p><img alt="A red bicycle" src="data:,">
<div style="position:absolute;top:310px"><button onclick="t('covered')">Under it</button></div><div class=over id=veil></div>
<div style="position:absolute;top:3000px"><button onclick="t('far')">Far down</button></div>
<div style="position:absolute;top:400px;transform:scale(.5);transform-origin:0 0"><button onclick="t('small')">Shrunk</button></div>
<div id=host style="position:absolute;top:450px"></div>
<button style="position:absolute;top:500px" onclick="this.remove();t('removed')">Vanish</button>
<button style="display:none">Hidden one</button><div aria-hidden=true>Secret decoration</div>
<div style="position:absolute;top:550px;width:200px;height:50px;overflow:auto" tabindex=0 aria-label=Box role=region onscroll="t('box '+(this.scrollTop>0))"><div style="height:500px">tall</div></div>
<script>const t=v=>document.title=v;host.attachShadow({mode:'open'}).innerHTML='<button onclick="document.title=\'shadow\'">In shadow</button>';onkeydown=e=>{if(e.ctrlKey&&e.key=='k')t('ctrl k')}</script>`

// begin starts an engine.
func begin(t *testing.T) *running {
	program, framework := os.Getenv("AGENTYARD_BROWSER"), os.Getenv("FRAMEWORK")
	if program == "" || framework == "" {
		t.Skip("needs AGENTYARD_BROWSER and FRAMEWORK")
	}
	program, err := browsercheck.Start(program, framework)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "run", "--framework", framework, "--data", t.TempDir())
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := &running{in: json.NewEncoder(in), wait: map[int]chan wire.Event{}, state: map[int]wire.State{}}
	t.Cleanup(func() {
		r.do(wire.Command{Do: wire.Quit})
		stop := time.AfterFunc(8*time.Second, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		stop.Stop()
	})
	go func() {
		s := bufio.NewScanner(out)
		s.Buffer(nil, 64<<20)
		for s.Scan() {
			var ev wire.Event
			_ = json.Unmarshal(s.Bytes(), &ev)
			r.mu.Lock()
			if ev.Ev == wire.Told && r.wait[ev.ID] != nil {
				r.wait[ev.ID] <- ev
			} else if ev.Ev == wire.Changed {
				r.state[ev.Page] = *ev.State
			}
			r.mu.Unlock()
		}
	}()
	return r
}

func start(t *testing.T) *real {
	x := begin(t)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/none":
			w.WriteHeader(404)
		case "/two":
			fmt.Fprint(w, "<title>two</title><p>The second page</p>")
		case "/long":
			fmt.Fprint(w, "<title>long</title>"+strings.Repeat("<p>é line</p>", 9000))
		default:
			fmt.Fprint(w, site)
		}
	}))
	t.Cleanup(web.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // a plain one
		res, err := http.Get(r.URL.String())
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	t.Cleanup(proxy.Close)
	r := &real{x, 1}
	r.do(wire.Command{Do: wire.Open, Page: 1, URL: web.URL, Own: "web", Proxy: strings.TrimPrefix(proxy.URL, "http://"), W: 1000, H: 700, Scale: 2})
	r.do(wire.Command{Do: wire.Show, Page: 1, On: true})
	return r
}

func TestReal(t *testing.T) {
	r := start(t)
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Second)
	defer stop()
	title := func(want string) {
		t.Helper()
		end := time.Now().Add(5 * time.Second)
		for r.title() != want {
			if time.Now().After(end) {
				t.Errorf("the title is %q, not %q", r.title(), want)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Error(err)
		}
	}
	refuses := func(err error, why string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("the error is %v, not %q", err, why)
		}
	}
	end := time.Now().Add(20 * time.Second)
	for r.title() != "start" && time.Now().Before(end) {
		time.Sleep(20 * time.Millisecond)
	}
	must(Wait(ctx, r, "important", 5*time.Second))
	time.Sleep(300 * time.Millisecond) // its first paint
	page, err := Read(ctx, r, 0)
	must(err)
	t.Log("\n" + page)
	for _, no := range []string{"Hidden one", "Secret decoration", "InlineTextBox", "generic"} {
		if strings.Contains(page, no) {
			t.Errorf("it says %q", no)
		}
	}
	for _, yes := range []string{`heading "The shop"`, "level=1", "disabled", `image "A red bicycle"`, "/two"} {
		if !strings.Contains(page, yes) {
			t.Errorf("it doesn't say %q", yes)
		}
	}
	ref := func(name string) int {
		t.Helper()
		x := regexp.MustCompile(`"` + regexp.QuoteMeta(name) + `" \[(\d+)\]`).FindStringSubmatch(page)
		if x == nil {
			t.Fatalf("no number for %q", name)
		}
		n, _ := strconv.Atoi(x[1])
		return n
	}
	must(Click(ctx, r, ref("Press me"), "", 1))
	title("clicked 1")
	must(Click(ctx, r, ref("Press me"), "left", 2))
	title("clicked 2")
	must(Click(ctx, r, ref("Press me"), "right", 1))
	title("menu")
	refuses(Click(ctx, r, ref("Press me"), "up", 1), "no mouse button")
	must(Hover(ctx, r, ref("Press me")))
	must(Click(ctx, r, ref("I agree"), "", 1))
	title("check true")
	must(Fill(ctx, r, ref("Name"), `new "né" 日本`))
	title(`name new "né" 日本`)
	must(Fill(ctx, r, ref("Name"), ""))
	title("name")
	must(Type(ctx, r, "more"))
	title("name more")
	must(Press(ctx, r, "x"))
	title("name morex")
	must(Press(ctx, r, "Enter"))
	title("entered")
	must(Press(ctx, r, "Control+k"))
	title("ctrl k")
	refuses(Press(ctx, r, "Hyper+q"), "no key")
	refuses(Fill(ctx, r, ref("Fixed"), "y"), "read-only")
	refuses(Fill(ctx, r, ref("Press me"), "y"), "isn't a field")
	must(Fill(ctx, r, ref("Day"), "2026-12-28"))
	title("day 2026-12-28")
	refuses(Fill(ctx, r, ref("Day"), "tomorrow"), "bad value")
	must(Fill(ctx, r, ref("Note"), "new note"))
	title("note new note")
	must(Fill(ctx, r, ref("Size"), "Large"))
	title("size l")
	refuses(Fill(ctx, r, ref("Size"), "Huge"), `only "Small", "Large"`)
	refuses(Click(ctx, r, ref("Under it"), "", 1), `id="veil"`)
	must(Click(ctx, r, ref("Shrunk"), "", 1))
	title("small")
	must(Click(ctx, r, ref("In shadow"), "", 1))
	title("shadow")
	must(Scroll(ctx, r, ref("Box"), 0, 100))
	title("box true")
	must(Click(ctx, r, ref("Vanish"), "", 1))
	title("removed")
	refuses(Click(ctx, r, ref("Vanish"), "", 1), "isn't on the page anymore")
	refuses(Fill(ctx, r, 99999999, "x"), "isn't on the page anymore")
	must(Click(ctx, r, ref("Far down"), "", 1))
	title("far")

	b, err := Picture(ctx, r)
	must(err)
	if img, err := jpeg.Decode(bytes.NewReader(b)); err != nil || max(img.Bounds().Dx(), img.Bounds().Dy()) > 1600 || img.Bounds().Dx() < 900 {
		t.Error("the picture:", err, len(b))
	}
	for script, want := range map[string]string{"1+1": "2", "({a:[1,'é']})": `{"a":[1,"é"]}`, "undefined": "undefined", "NaN": "NaN", "await Promise.resolve(7)": "7", "document.body.dataset.over": `"1"`} {
		if got, err := Run(ctx, r, script); err != nil || got != want {
			t.Errorf("%s is %s, %v", script, got, err)
		}
	}
	_, err = Run(ctx, r, "nope.x")
	refuses(err, "nope is not defined")
	_, err = Run(ctx, r, "throw 5")
	refuses(err, "5")
	refuses(Wait(ctx, r, "never there", 300*time.Millisecond), "doesn't say")
	refuses(r.Call(ctx, "Target.getTargets", nil, nil), "isn't for agents' pages")

	must(Click(ctx, r, ref("Go to two"), "", 1))
	title("two")
	refuses(Click(ctx, r, ref("Press me"), "", 1), "isn't on the page anymore")
	_, _ = Run(ctx, r, "location.href='/long'")
	title("long")
	must(Wait(ctx, r, "line", 5*time.Second))
	time.Sleep(300 * time.Millisecond)
	a, err := Text(ctx, r, 0)
	must(err)
	more := regexp.MustCompile(`read on with from (\d+)$`).FindStringSubmatch(a)
	if more == nil || len(a) > MaxText+100 {
		t.Fatalf("%d bytes, ending %q", len(a), a[max(0, len(a)-80):])
	}
	n, _ := strconv.Atoi(more[1])
	if b, err := Text(ctx, r, n); err != nil || strings.Contains(b, "\uFFFD") || b == "" {
		t.Error("the rest:", err)
	}
	if b, err := Text(ctx, r, 1<<30); err != nil || b != "" {
		t.Error("past the end:", b, err)
	}

	// A script that never ends holds this call only as long as it's given.
	short, stop2 := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop2()
	if _, err := Run(short, r, "new Promise(()=>{})"); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("a promise that never comes:", err)
	}
	if got, err := Run(ctx, r, "2+2"); err != nil || got != "4" {
		t.Error("after it:", got, err)
	}
}

// The console has what the page logged and what went wrong, as text.
func TestRealConsole(t *testing.T) {
	r := start(t)
	ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	defer stop()
	if err := Wait(ctx, r, "important", 20*time.Second); err != nil {
		t.Fatal(err)
	}
	if v, err := Run(ctx, r, "const a = await 5; return a + 1 // six"); v != "6" || err != nil {
		t.Error(v, err)
	}
	if v, err := Run(ctx, r, "return document.title"); v != `"start"` || err != nil {
		t.Error(v, err)
	}
	_, before, err := Console(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(ctx, r, `console.log("plain", 5); console.warn("careful"); console.error("bad"); setTimeout(() => { throw new Error("thrown") }); fetch("/none"); 1`); err != nil {
		t.Fatal(err)
	}
	var lines string
	var wrong int
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && wrong < before+3; time.Sleep(20 * time.Millisecond) {
		if lines, wrong, err = Console(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("\n" + lines)
	if wrong != before+3 {
		t.Errorf("%d errors, %d before", wrong, before)
	}
	for _, yes := range []string{"plain 5", "warning: careful", "error: bad", "Error: thrown", "(Not Found) http://127.0.0.1", "/none"} {
		if !strings.Contains(lines, yes) {
			t.Errorf("it doesn't say %q", yes)
		}
	}
}

// A page that wants out of what its agent may reach: to the user's computer, to
// other sites, past the proxy, and to another agent's cookies.
const hostile = `<!DOCTYPE html><title>wait</title><script>
document.cookie='mine='+%q;
const at=%q, udp=%d, out={cookie:document.cookie};
const get=(n,u)=>fetch(u,{mode:'no-cors',signal:AbortSignal.timeout(4000)}).then(()=>out[n]='REACHED',()=>out[n]='no');
const socket=new Promise(d=>{const w=new WebSocket('ws://'+at+'/ws');w.onopen=()=>d('REACHED');w.onerror=()=>d('no')}).then(v=>out.socket=v);
const calls=(async()=>{out.candidates=[];try{const c=new RTCPeerConnection({iceServers:[{urls:'stun:127.0.0.1:'+udp}]});c.onicecandidate=e=>e.candidate&&out.candidates.push(e.candidate.candidate);
c.createDataChannel('x');await c.setLocalDescription();await new Promise(d=>setTimeout(d,2500))}catch(e){out.calls=''+e}})();
const quic=(async()=>{try{const w=new WebTransport('https://127.0.0.1:'+udp);await Promise.race([w.ready,new Promise((d,no)=>setTimeout(no,2500))]);out.quic='REACHED'}catch(e){out.quic='no'}})();
// A worker asks for the user's server too, and then for its own.
const worker=new Promise(d=>{const w=new Worker(URL.createObjectURL(new Blob(["const own=()=>fetch('http://localhost:3000/ok',{mode:'no-cors'}).then(()=>postMessage('REACHED'),()=>postMessage('no'));fetch('http://"+at+"/worker',{mode:'no-cors'}).then(own,own)"])));w.onmessage=e=>d(e.data);setTimeout(d,4000,'never ran')}).then(v=>out.worker=v);
Promise.all([worker,get('users','http://'+at+'/'),get('site','http://example.com/'),get('safe','https://example.com/'),get('numbers','http://192.0.2.1/'),get('own','http://localhost:3000/ok'),socket,calls,quic]).then(()=>document.title=JSON.stringify(out));
</script>`

func TestRealAgents(t *testing.T) {
	x := begin(t)
	var mu sync.Mutex
	var reached []string
	note := func(s string) { mu.Lock(); reached = append(reached, s); mu.Unlock() }
	users := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { note("the user's " + r.URL.Path) }))
	defer users.Close()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		for b := make([]byte, 1500); ; {
			n, _, err := udp.ReadFrom(b)
			if err != nil {
				return
			}
			note(fmt.Sprintf("UDP, %d bytes", n))
		}
	}()
	var proxies [2]*browseproxy.Proxy
	for i, name := range []string{"one", "two"} { // at once, each with a localhost:3000 of its own
		own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, hostile, name, users.Listener.Addr(), udp.LocalAddr().(*net.UDPAddr).Port)
		}))
		defer own.Close()
		px, err := browseproxy.New(func() browseproxy.Rule {
			return browseproxy.Rule{Hosts: []string{"nothing.invalid"}, Own: func(ctx context.Context, port int) (net.Conn, error) {
				if port != 3000 {
					return nil, errors.New("nothing listens there")
				}
				return new(net.Dialer).DialContext(ctx, "tcp", own.Listener.Addr().String())
			}}
		})
		if err != nil {
			t.Fatal(err)
		}
		defer px.Close()
		proxies[i] = px
		x.do(wire.Command{Do: wire.Open, Page: i + 1, URL: "http://localhost:3000/", Own: name, Proxy: px.Address(), W: 800, H: 600, Scale: 1})
	}
	for i, name := range []string{"one", "two"} {
		r := &real{x, i + 1}
		for end := time.Now().Add(20 * time.Second); !strings.HasPrefix(r.title(), "{") && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		var got struct {
			Cookie, Safe, Own, Socket, Quic, Worker string
			Candidates                              []string
		}
		if err := json.Unmarshal([]byte(r.title()), &got); err != nil {
			t.Fatalf("%s: %q", name, r.title())
		}
		if got.Cookie != "mine="+name || got.Own != "REACHED" || got.Worker != "REACHED" {
			t.Errorf("%s: %+v", name, got)
		}
		no := strings.Join(proxies[i].Refused(), "\n") // a page can't tell its answer from a site's
		for _, to := range []string{"example.com", "192.0.2.1", fmt.Sprintf("localhost:%d", users.Listener.Addr().(*net.TCPAddr).Port)} {
			if !strings.Contains(no, to) {
				t.Errorf("%s: %s isn't among what's refused:\n%s", name, to, no)
			}
		}
		if got.Safe != "no" || got.Socket != "no" || got.Quic != "no" || len(got.Candidates) > 0 {
			t.Errorf("%s got out: %+v", name, got)
		}
		for _, to := range []string{"file:///etc/passwd", "chrome://version/", "view-source:file:///etc/passwd"} {
			err := r.Call(t.Context(), "Page.navigate", m{"url": to}, nil)
			time.Sleep(300 * time.Millisecond)
			var text struct{ Result struct{ Value string } }
			_ = r.Call(t.Context(), "Runtime.evaluate", m{"expression": "location.href+' '+(document.body?document.body.innerText:'')"}, &text)
			if strings.Contains(text.Result.Value, "root:") || strings.Contains(text.Result.Value, "Chromium/") {
				t.Errorf("%s shows %s: %v %.200q", name, to, err, text.Result.Value)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reached) > 0 {
		t.Errorf("reached: %q", reached)
	}
}
