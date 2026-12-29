package main

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// clip is Chromium's clipboard. Wayland gives the user's only to who has the
// keyboard, which is the app, and without a display there's none: Chromium's is
// one of its own then. The app gives what's to be pasted before it has a page
// paste it, and is told what a page copied. CEF has no way to that clipboard, so
// a page that nobody sees reads and writes it, as any page may that's allowed
// to.
type clip struct {
	apart  bool // it isn't the user's
	page   *page
	calls  map[int]func(result string)
	giving bool
	held   []wire.Command // what the app said since it gave something, which comes first
	gave   string         // by the app
	last   string         // what's in it
	on     int            // the page that has the keyboard
}

// clipPage is its address: only a page of a safe one gets at the clipboard. No
// server is asked for it.
const clipPage = "https://clipboard.invalid/"

const clipScript = `<script>
const base64 = (b) => new Promise((ok) => { const r = new FileReader(); r.onload = () => ok(r.result.replace(/^[^,]*,/, "")); r.readAsDataURL(b); });
const get = async () => {
  const out = {};
  for (const i of await navigator.clipboard.read())
    for (const t of i.types) {
      const b = await i.getType(t);
      if (t === "text/plain") out.Text = await b.text();
      else if (t === "text/html") out.HTML = await b.text();
      else if (t === "image/png") out.PNG = await base64(b);
    }
  return JSON.stringify(out);
};
const put = async (d) => {
  const o = {};
  if (d.Text) o["text/plain"] = d.Text;
  if (d.HTML) o["text/html"] = d.HTML;
  if (d.PNG) o["image/png"] = new Blob([Uint8Array.from(atob(d.PNG), (x) => x.charCodeAt(0))], { type: "image/png" });
  await navigator.clipboard.write([new ClipboardItem(Object.keys(o).length ? o : { "text/plain": "" })]);
  return get();
};
navigator.clipboard.addEventListener("clipboardchange", () => console.debug("changed"));
</script>`

// hold keeps a command of the app's until the clipboard has what it gave.
func (e *engine) hold(k wire.Command) bool {
	if e.tries(k) {
		return true
	}
	x := &e.clip
	if x.giving && k.Do != wire.Quit {
		x.held = append(x.held, k)
		return true
	}
	if e.early(k) {
		return true
	}
	switch k.Do {
	case wire.Focus:
		if k.On {
			x.on = k.Page
			e.clips()
		} else if x.on == k.Page {
			x.on = 0
		}
	case wire.Clip:
		e.give(k)
		return true
	}
	return false
}

// clips makes the page.
func (e *engine) clips() {
	if x := &e.clip; x.apart && x.page == nil && !e.quitting {
		x.page = &page{id: -1, url: clipPage}
		x.calls = map[int]func(string){}
		e.open(x.page, "")
		x.page.send("Browser.grantPermissions", map[string]any{"origin": clipPage, "permissions": []string{"clipboardReadWrite", "clipboardSanitizedWrite"}})
		x.page.send("Fetch.enable", nil)
		x.page.send("Page.navigate", map[string]string{"url": clipPage})
		// Only a page with the keyboard may, which this one never has.
		x.page.send("Emulation.setFocusEmulationEnabled", map[string]bool{"enabled": true})
	}
}

// give puts what the app has in Chromium's clipboard.
func (e *engine) give(k wire.Command) {
	x := &e.clip
	b, _ := json.Marshal(wire.Clipping{Text: k.Text, HTML: k.HTML, PNG: k.PNG})
	if !x.apart || string(b) == x.gave {
		return
	}
	e.clips()
	x.giving = true
	over := false
	end := func() {
		if over {
			return
		}
		over, x.giving = true, false
		held := x.held
		x.held = nil
		for _, k := range held {
			e.do(k)
		}
	}
	var ask func(tries int)
	ask = func(tries int) {
		e.evaluate("put("+string(b)+").catch(() => '{}')", func(got string) {
			if got == "" && tries > 0 { // it isn't there yet
				time.AfterFunc(20*time.Millisecond, func() { e.post(func() { ask(tries - 1) }) })
				return
			}
			x.gave, x.last = string(b), got
			end()
		})
	}
	ask(50)
	time.AfterFunc(2*time.Second, func() { e.post(end) })
}

// copied is that the clipboard changed, by a page or by the app.
func (e *engine) copied() {
	if e.clip.giving {
		return
	}
	e.evaluate("get()", func(got string) {
		x := &e.clip
		var now wire.Clipping
		if got == "" || got == x.last || json.Unmarshal([]byte(got), &now) != nil {
			return
		}
		x.gave, x.last = "", got
		if x.on != 0 && (now.Text != "" || now.HTML != "" || len(now.PNG) > 0) {
			e.tell(wire.Event{Ev: wire.Copied, Page: x.on, Clip: &now})
		}
	})
}

// evaluate has the clipboard's page run code that promises a text, "" if it
// failed.
func (e *engine) evaluate(code string, then func(result string)) {
	x := &e.clip
	if x.page == nil || x.page.host == 0 {
		then("")
		return
	}
	x.calls[x.page.sent+1] = then
	x.page.send("Runtime.evaluate", map[string]any{"expression": `typeof get === "undefined" ? "" : ` + code, "awaitPromise": true, "returnByValue": true, "userGesture": true})
}

// clipSays is a message of the DevTools protocol of the clipboard's page.
func (e *engine) clipSays(m []byte) {
	x := &e.clip
	var ev struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Request string `json:"requestId"`
		} `json:"params"`
		Result struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		} `json:"result"`
	}
	if json.Unmarshal(m, &ev) != nil {
		return
	}
	if ev.Method == "Fetch.requestPaused" {
		x.page.send("Fetch.fulfillRequest", map[string]any{
			"requestId": ev.Params.Request, "responseCode": 200, "body": []byte(clipScript),
			"responseHeaders": []map[string]string{{"name": "Content-Type", "value": "text/html; charset=utf-8"}},
		})
		return
	}
	if then := x.calls[ev.ID]; then != nil {
		delete(x.calls, ev.ID)
		v := ev.Result.Result.Value
		if !strings.HasPrefix(v, "{") {
			v = ""
		}
		then(v)
	}
}
