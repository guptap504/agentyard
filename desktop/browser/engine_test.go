//go:build darwin || windows || linux

package browser

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/browser/wire"
	"github.com/guptap504/agentyard/desktop/ui/app"
)

// The tests' program is the engine too: it does what the framework's name says.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "run" {
		standIn(filepath.Base(os.Args[3]), os.Args[5])
		return
	}
	loadSystem()
	linger, leave, longest = 50*time.Millisecond, 5*time.Second, 1<<20
	os.Exit(m.Run())
}

func standIn(how, data string) {
	log, _ := os.OpenFile(filepath.Join(data, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	note := func(s string) { fmt.Fprintln(log, s) }
	lock := filepath.Join(data, "lock")
	if f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL, 0o600); err != nil {
		note("TWO AT ONCE")
	} else {
		f.Close()
	}
	defer os.Remove(lock)
	note("start")
	if os.Getenv("SECRET_KEY") != "" {
		note("LEAKED")
	}
	if how == "broken" {
		fmt.Fprintln(os.Stderr, "Chromium: noise\nagentyard-browser: the disk is full\nChromium: more noise")
		os.Remove(lock)
		os.Exit(1)
	}
	out := json.NewEncoder(os.Stdout)
	in := bufio.NewScanner(os.Stdin)
	fmt.Println("not JSON")
	for in.Scan() {
		var k wire.Command
		_ = json.Unmarshal(in.Bytes(), &k)
		if k.Do == wire.Move {
			continue
		}
		note(strings.TrimSpace(fmt.Sprint(k.Do, " ", k.Page, " ", k.URL)))
		switch {
		case k.Do == wire.Allow:
			note("allows " + strings.Join(k.Files, ",") + " with " + strings.Join(os.Args[6:], " "))
			if how == "deaf" {
				_ = out.Encode(wire.Event{Ev: wire.Allowed, ID: k.ID, Text: "no answer"})
			} else {
				_ = out.Encode(wire.Event{Ev: wire.Allowed, ID: k.ID})
			}
		case k.Do == wire.Open || k.Do == wire.Load:
			if k.URL == "crash:" {
				os.Remove(lock)
				os.Exit(3)
			}
			_ = out.Encode(wire.Event{Ev: wire.Changed, Page: k.Page, State: &wire.State{URL: k.URL, Title: "seen"}})
		case k.Do == wire.Tool && strings.Contains(k.Text, "good"):
			_ = out.Encode(wire.Event{Ev: wire.Told, Page: k.Page, ID: k.ID, Text: k.Text})
		case k.Do == wire.Tool && strings.Contains(k.Text, "bad"):
			_ = out.Encode(wire.Event{Ev: wire.Told, Page: k.Page, ID: k.ID, Kind: "error", Text: `{"message":"no such thing"}`})
		case k.Do == wire.Tool && strings.Contains(k.Text, "huge"):
			_ = out.Encode(wire.Event{Ev: wire.Told, Page: k.Page, ID: k.ID, Text: strings.Repeat("x", 3<<20)})
		case k.Do == wire.Quit && how != "hangs":
			time.Sleep(50 * time.Millisecond)
			note("end")
			return
		case k.Do == wire.Quit:
			os.Remove(lock)
			time.Sleep(time.Minute)
		}
	}
}

// world is an app's main thread with an engine.
type world struct {
	t    *testing.T
	e    *engine
	post chan func()
	data string
}

func newWorld(t *testing.T, how string) *world {
	w := &world{t: t, post: make(chan func(), 4096), data: t.TempDir()}
	w.e = New(Options{
		Program:   os.Executable,
		Framework: func() (string, bool) { return filepath.Join("/", how), how != "" },
		Data:      w.data, Post: func(f func()) { w.post <- f },
	}).(*engine)
	return w
}

func (w *world) until(what string, ok func() bool) {
	w.t.Helper()
	end := time.After(10 * time.Second)
	for !ok() {
		select {
		case f := <-w.post:
			f()
		case <-time.After(5 * time.Millisecond):
		case <-end:
			w.t.Fatalf("not %s; the engine's log:\n%s", what, w.log())
		}
	}
}

func (w *world) log() string {
	b, _ := os.ReadFile(filepath.Join(w.data, "log"))
	return string(b)
}

func (w *world) open(url string) (app.Page, *app.PageState, *string) {
	w.t.Helper()
	state, gone := &app.PageState{}, new(string)
	p, err := w.e.NewPage(app.PageOptions{URL: url, OnState: func(s app.PageState) { *state = s }, OnGone: func(why string) { *gone += why }})
	if err != nil {
		w.t.Fatal(err)
	}
	return p, state, gone
}

func TestLife(t *testing.T) {
	t.Setenv("SECRET_KEY", "x")
	w := newWorld(t, "fine")
	p, state, gone := w.open("https://a.dev")
	w.until("loaded", func() bool { return state.Title == "seen" && state.URL == "https://a.dev" })
	p.Close()
	p.Close()
	p.Load("https://after.closing")
	q, state, _ := w.open("https://b.dev") // before it has ended
	w.until("loaded", func() bool { return state.URL == "https://b.dev" })
	if n := strings.Count(w.log(), "start"); n != 1 {
		t.Errorf("%d engines", n)
	}
	q.Close()
	w.until("ended", func() bool { return strings.Contains(w.log(), "end\n") && w.e.old == nil })
	if w.e.run != nil || strings.Contains(w.log(), "after.closing") || *gone != "" {
		t.Error(w.log(), *gone)
	}
	// One opened as the last engine is ending waits for it.
	r, _, _ := w.open("https://c.dev")
	r.Close()
	w.until("told to end", func() bool { return w.e.old != nil })
	_, state, _ = w.open("https://d.dev")
	w.until("loaded", func() bool { return state.URL == "https://d.dev" })
	w.e.Close()
	if s := w.log(); strings.Contains(s, "TWO") || strings.Contains(s, "LEAKED") || strings.Count(s, "end\n") != strings.Count(s, "start\n") {
		t.Error(s)
	}
	if _, err := w.e.NewPage(app.PageOptions{}); err == nil {
		t.Error("a page after the end")
	}
}

func TestCrash(t *testing.T) {
	w := newWorld(t, "fine")
	_, state, gone := w.open("https://a.dev")
	p, _, gone2 := w.open("https://b.dev")
	w.until("loaded", func() bool { return state.Title == "seen" })
	p.Load("crash:")
	w.until("gone", func() bool { return *gone != "" && *gone2 != "" })
	if !strings.HasPrefix(*gone, "The browser stopped") {
		t.Error(*gone)
	}
	p.Load("https://nobody.hears") // no harm
	_, state, gone = w.open("https://c.dev")
	w.until("loaded again", func() bool { return state.Title == "seen" })
	if *gone != "" || strings.Contains(w.log(), "nobody") {
		t.Error(*gone, w.log())
	}
	w.e.Close()
}

func TestBroken(t *testing.T) {
	w := newWorld(t, "broken")
	_, _, gone := w.open("https://a.dev")
	w.until("gone", func() bool { return *gone != "" })
	if *gone != "The browser stopped: the disk is full" {
		t.Error(*gone)
	}
	if w = newWorld(t, ""); w.e.Ready() != app.ErrNoEngine {
		t.Error("ready without an engine")
	}
	if _, err := w.e.NewPage(app.PageOptions{}); err != app.ErrNoEngine {
		t.Error(err)
	}
}

func TestHangs(t *testing.T) {
	defer func(d time.Duration) { leave = d }(leave)
	leave = 300 * time.Millisecond
	w := newWorld(t, "hangs")
	p, state, _ := w.open("https://a.dev")
	w.until("loaded", func() bool { return state.Title == "seen" })
	p.Close()
	w.until("ended", func() bool { return w.e.run == nil && w.e.old == nil && strings.Contains(w.log(), "quit") })
	begin := time.Now()
	w.e.Close()
	if d := time.Since(begin); d > time.Second {
		t.Error("quitting took", d)
	}
}

// Each call of a page's is answered once, also when the page or its engine
// ends first.
func TestCalls(t *testing.T) {
	w := newWorld(t, "fine")
	p, state, gone := w.open("https://a.dev")
	w.until("loaded", func() bool { return state.Title == "seen" })
	var said []string
	call := func(p app.Page, method string) {
		p.Call(method, []byte(`{"a":1}`), func(b []byte, err error) { said = append(said, fmt.Sprint(string(b), err)) })
	}
	hear := func(want ...string) {
		t.Helper()
		w.until("answered", func() bool { return len(said) >= len(want) })
		for i, s := range want {
			if !strings.Contains(said[i], s) {
				t.Errorf("said %q, not %q", said[i], s)
			}
		}
		said = nil
	}
	call(p, "good")
	call(p, "bad")
	hear(`{"method":"good","params":{"a":1}}`, "no such thing")
	q, _, _ := w.open("https://b.dev")
	call(q, "silent")
	q.Close()
	call(q, "late")
	hear("its process ended", "its process ended")
	// A line that's too long ends the engine, which would wait for it to be
	// read; the next page has another.
	call(p, "silent")
	call(p, "huge")
	hear("its process ended", "its process ended")
	if !strings.Contains(*gone, "can't be read") {
		t.Error(*gone)
	}
	_, state, _ = w.open("https://c.dev")
	w.until("loaded again", func() bool { return state.Title == "seen" })
	w.e.Close()
}

// The ad blocker: the engine starts with it before any page, a change of what
// it leaves alone reaches the one that runs, and Restart begins another.
func TestAds(t *testing.T) {
	w := newWorld(t, "fine")
	dir, sites := "", []string{"a.dev"}
	w.e.o.Ads = func() (string, []string) { return dir, sites }
	said := []error{}
	done := func(err error) { said = append(said, err) }
	w.e.Restart() // nothing runs
	w.e.AllowAds(sites, done)
	p, state, gone := w.open("https://a.dev")
	w.until("loaded", func() bool { return state.Title == "seen" })
	if w.e.AllowAds(sites, done); len(said) != 2 || said[0] != nil || said[1] != nil || strings.Contains(w.log(), "allow") {
		t.Errorf("with none: %v\n%s", said, w.log())
	}
	dir = "/ublock/1"
	p.Close()
	w.e.Restart()
	_, state, gone = w.open("https://b.dev")
	w.until("loaded again", func() bool { return state.Title == "seen" })
	s := w.log()
	if i, j := strings.Index(s, "allows a.dev with"), strings.Index(s, "https://b.dev"); i < 0 || j < i || !strings.Contains(s, "--ads /ublock/1") || strings.Contains(s, "TWO") {
		t.Error(s)
	}
	said = nil
	w.e.AllowAds([]string{"first"}, done)
	w.e.AllowAds([]string{"b.dev", "c.dev"}, done)
	w.until("allowed", func() bool { return len(said) == 2 })
	if said[0] != nil || said[1] != nil || !strings.Contains(w.log(), "allows b.dev,c.dev") {
		t.Error(said, w.log())
	}
	w.e.AllowAds(nil, done)
	w.e.Restart() // before it answers, with a page open
	w.until("the page is gone", func() bool { return *gone != "" })
	w.e.Close()

	w = newWorld(t, "deaf")
	w.e.o.Ads = func() (string, []string) { return "/ublock/1", nil }
	_, state, _ = w.open("https://a.dev")
	w.until("loaded", func() bool { return state.Title == "seen" })
	said = nil
	w.e.AllowAds(nil, done)
	w.until("refused", func() bool { return len(said) == 1 })
	if said[0] == nil || said[0].Error() != "no answer" {
		t.Error(said)
	}
	w.e.Close()
}
