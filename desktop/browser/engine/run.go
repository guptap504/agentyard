//go:build darwin || windows || linux

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// engine is the whole program. All of its fields are the first thread's but
// for queue and out, which post and tell guard.
type engine struct {
	pages  map[int32]*page // by Chromium's number
	byID   map[int]*page   // by the app's
	coming []*page         // being made: Chromium asks about them before they have a number
	made   int             // the last number the engine gave a page itself

	client    c.P
	tools     c.P // hears agents' pages
	contexts  map[string]*context
	icon      c.P
	icons     map[string][]*page // whose icon is being fetched, by its address
	questions map[int]question
	asked     int
	downloads map[int]c.P // to cancel them
	folder    string
	paths     map[string]bool // where downloads go that haven't begun
	app       wire.Port
	dark      bool // Windows, Linux
	clip      clip // Linux
	quitting  bool

	ads     ads
	places  map[string]*place
	profile string // the folder that they are in

	mu    sync.Mutex
	queue []func()
	task  c.P

	outMu sync.Mutex
	out   *json.Encoder

	painted func() // for check
	titled  func(string)
	stopped func() // an ad was
}

// ownIDs is where the numbers begin of pages that pages open. The app's own
// are below.
const ownIDs = 1 << 20

func (e *engine) tell(ev wire.Event) {
	e.outMu.Lock()
	defer e.outMu.Unlock()
	if err := e.out.Encode(ev); err != nil {
		os.Exit(0) // the app is gone
	}
}

// post runs f on the first thread, in turn.
func (e *engine) post(f func()) {
	e.mu.Lock()
	e.queue = append(e.queue, f)
	e.mu.Unlock()
	c.Fn("cef_post_task", 0, e.task) // TID_UI
}

// serve loads Chromium and shows pages until the app closes them. at are the
// platform's settings of Chromium's, by their place in cef_settings_t.
func serve(o options, at map[uintptr]string) error {
	os.Args = os.Args[:1] // Chromium reads them
	e := &engine{
		pages: map[int32]*page{}, byID: map[int]*page{}, made: ownIDs, icons: map[string][]*page{}, contexts: map[string]*context{}, questions: map[int]question{},
		ads: ads{dir: o.ads}, places: map[string]*place{}, profile: filepath.Join(o.data, "profile"), downloads: map[int]c.P{}, paths: map[string]bool{}, out: json.NewEncoder(os.Stdout),
	}
	if err := startGPU(); err != nil {
		return err
	}
	if o.port != "" {
		var err error
		if e.app, err = wire.Dial(o.port); err != nil {
			return err
		}
	}
	version, err := c.Load(o.framework)
	if err != nil {
		return fmt.Errorf("Chromium can't be opened: %w", err)
	}
	if err := e.prepare(); err != nil {
		return err
	}
	e.folder = downloads()
	if err := e.initialize(o, at); err != nil {
		return err
	}
	e.task = c.Handler(c.SizeofCefTask)
	c.On(e.task, c.CefTask_Execute, func(c.P) uintptr {
		e.mu.Lock()
		f := e.queue[0]
		e.queue = e.queue[1:]
		e.mu.Unlock()
		f()
		return 0
	})
	e.client = e.handlers()
	result := error(nil)
	if o.check {
		e.out = json.NewEncoder(io.Discard) // nobody listens
		e.check(func(err error) { result = err; e.quit() })
	} else {
		e.tell(wire.Event{Ev: wire.Ready, Text: version})
		go e.listen()
	}
	c.Fn("cef_run_message_loop")
	e.leave()
	c.Fn("cef_shutdown")
	if result != nil {
		return result
	}
	os.Exit(0) // Chromium's threads are gone; Go's own needn't be waited for
	return nil
}

func (e *engine) initialize(o options, settings map[uintptr]string) error {
	h := c.Handler(c.SizeofCefApp)
	c.On(h, c.CefApp_OnBeforeCommandLineProcessing, func(_, kind, line c.P) uintptr {
		for _, s := range []string{
			"disable-background-networking", "disable-component-update", "disable-domain-reliability", "no-pings", "disable-breakpad", "no-first-run",
			// A site's question for a name and a password comes to
			// GetAuthCredentials, not to a dialog of Chrome's own, which
			// has no window here.
			"disable-chrome-login-prompt",
			// It stops this program's threads to walk their stacks, for
			// Google's statistics. Go's it can't walk: on Windows that ended
			// the engine (0xc0000005).
			"disable-stack-profiler",
		} {
			c.WithString(s, func(s c.P) { c.Call(line, c.CefCommandLine_AppendSwitch, s) })
		}
		// Chromium's own errands to Google, of no use without its interface:
		// the time, hints for pages, models, Cast devices and whether search
		// has an AI mode. Only the update service is left.
		with := switches(o)
		with["disable-features"] = "NetworkTimeServiceQuerying,OptimizationHints,OptimizationGuideModelDownloading,OptimizationGuideOnDeviceModel,MediaRouter," +
			"AimServerRequestOnStartupEnabled,AimServerEligibilityEnabled,AimEnabled"
		if o.ads != "" {
			with["load-extension"] = o.ads
			with["disable-features"] += ",DisableLoadExtensionCommandLineSwitch"
		}
		for n, v := range with {
			c.WithString(n, func(n c.P) {
				c.WithString(v, func(v c.P) { c.Call(line, c.CefCommandLine_AppendSwitchWithValue, n, v) })
			})
		}
		c.Release(line)
		return 0
	})
	log := filepath.Join(o.data, "log.txt")
	_ = os.Remove(log)
	// Chromium keeps an agent's own profile in memory alone if its path isn't
	// under this one as it's really called (/private/var, not /var).
	if err := os.MkdirAll(e.profile, 0o700); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(e.profile); err == nil {
		e.profile = real
	}
	s := c.New(c.SizeofCefSettings)
	maps.Copy(settings, map[uintptr]string{
		c.CefSettings_RootCachePath: e.profile, c.CefSettings_CachePath: e.profile, c.CefSettings_LogFile: log, c.CefSettings_AcceptLanguageList: languages(),
	})
	for at, v := range settings {
		c.SetString(s, at, v)
	}
	c.Set(s, c.CefSettings_LogSeverity, int32(4)) // errors
	c.Set(s, c.CefSettings_WindowlessRenderingEnabled, int32(1))
	c.Set(s, c.CefSettings_PersistSessionCookies, int32(1))
	c.Set(s, c.CefSettings_DisableSignalHandlers, int32(1))
	if int32(c.Fn("cef_initialize", c.MainArgs(), s, h, sandbox())) == 0 {
		return fmt.Errorf("Chromium didn't start (code %d)", int32(c.Fn("cef_get_exit_code")))
	}
	return nil
}

// listen does what the app says, until it closes the pipe.
func (e *engine) listen() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 64<<20) // pasted text
	for in.Scan() {
		var k wire.Command
		if err := json.Unmarshal(in.Bytes(), &k); err != nil {
			fmt.Fprintln(os.Stderr, "agentyard-browser: a command:", err)
			continue
		}
		e.post(func() {
			if k.Do == wire.Tick {
				e.do(k)
				return
			}
			now(func() { e.do(k) })
		})
	}
	e.post(e.quit)
}

// quit closes the pages, and then the program: Chromium wants none left.
func (e *engine) quit() {
	if e.quitting {
		return
	}
	e.quitting = true
	if len(e.pages) == 0 {
		c.Fn("cef_quit_message_loop")
		return
	}
	for _, p := range e.pages {
		c.Call(p.host, c.CefBrowserHost_CloseBrowser, 1)
	}
	time.AfterFunc(5*time.Second, func() { os.Exit(0) }) // a page that hangs doesn't keep it
}

// check opens a page with a script, and is content when it painted and its
// script ran, and the ad blocker, if there's one, stopped the ad on it.
func (e *engine) check(done func(error)) {
	const title = "agentyard sees this"
	painted, titled, over := false, false, false
	stopped := e.ads.dir == ""
	end := func(err error) {
		if !over {
			over = true
			done(err)
		}
	}
	look := func() {
		if painted && titled && stopped { // Chromium ends itself if a page closes while it tells of it
			e.post(func() { end(nil) })
		}
	}
	e.painted = func() { painted = true; look() }
	e.titled = func(s string) { titled = titled || s == title; look() }
	e.stopped = func() { stopped = true; look() }
	blank := `data:text/html,<body style="background:teal"><h1>ok</h1><script>requestAnimationFrame(() => { document.title = "` + title + `" })</script>`
	if e.ads.dir != "" { // again and again, as it takes a moment to be there
		blank += `<iframe></iframe><script>let n = 0; setInterval(() => { document.querySelector("iframe").src = "` + anAd + `%26n=" + n++ }, 500)</script>`
	}
	e.open(&page{id: 1, url: blank, shown: true}, "")
	time.AfterFunc(40*time.Second, func() {
		e.post(func() {
			missing := []string{}
			if !painted {
				missing = append(missing, "nothing was painted")
			}
			if !titled {
				missing = append(missing, "its script didn't run")
			}
			if !stopped {
				missing = append(missing, "the ad on it wasn't stopped")
			}
			end(fmt.Errorf("a page didn't come up in 40 seconds: %s", strings.Join(missing, ", ")))
		})
	})
}
