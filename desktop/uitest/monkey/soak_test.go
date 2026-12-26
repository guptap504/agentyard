package monkey

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// The monkey's apps close after a few hundred steps, so its heap figures
// can't show what one app keeps of each thing done to it. TestSoak is one app
// that lives through AGENTYARD_SOAK of the monkey's steps, as a user's does
// for days: it prints the heap as it goes, and writes heap profiles to
// AGENTYARD_SOAK_OUT (after the first tenth, at the end, and every
// AGENTYARD_SOAK_PROFILES steps) to tell what grew. What the fake daemon,
// terminals and system note of every call grows too, and is the test's own.
//
// With AGENTYARD_SOAK_WINDOW=one the window is never closed and made again,
// as on Windows and Linux, where closing it quits: then what MyGo keeps for
// one window (its texts' layouts, its pictures of letters) is never let go
// either. AGENTYARD_SOAK_SAY=1 also prints what it did and what's on screen.
// An app that quits (Stop agentyard…) is opened again.
func TestSoak(t *testing.T) {
	long, _ := time.ParseDuration(os.Getenv("AGENTYARD_SOAK"))
	if long == 0 {
		t.Skip("AGENTYARD_SOAK=20m runs it")
	}
	was := app.SignInEvery
	app.SignInEvery = 5 * time.Millisecond
	defer func() { app.SignInEvery = was }()
	seed := *baseFlag
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	s := startOf(seed)
	s.Bugs = false // an app that breaks parts on purpose keeps what it logs
	t.Logf("%v", s)
	r := rand.New(rand.NewPCG(seed, 5))
	w := open(s, sub(t.TempDir()))
	defer func() { _ = guard(w.end) }()
	profile := func(name string) {
		if dir := os.Getenv("AGENTYARD_SOAK_OUT"); dir != "" {
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = pprof.WriteHeapProfile(f)
				f.Close()
			}
		}
	}
	heap := func() (mb float64, objects uint64) {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return float64(m.HeapAlloc) / (1 << 20), m.HeapObjects
	}
	// Every window there was (a step closes it and makes it again, as on
	// macOS), to count those that something still holds once they're closed.
	var windows []weak.Pointer[ui.Context]
	var done [][]Step // what was done in each
	var last *ui.Context
	held := func() (n int) {
		for _, p := range windows {
			if c := p.Value(); c != nil && c != w.App.Window() {
				n++
			}
		}
		return n
	}
	failures, did, made := map[string]int{}, map[string]int{}, [2]int{} // made: the terminals and pages that closed
	var lately []Step                                                   // the last steps, to say with what's found
	begin, first, steps, every, opened := time.Now(), false, 0, 2000, 0
	for end := begin.Add(long); time.Now().Before(end); steps++ {
		err := guard(func() error {
			if steps%50 == 49 {
				return w.calm()
			}
			x := next(r, w, look(w.Tester))
			if x.Do == "window" && os.Getenv("AGENTYARD_SOAK_WINDOW") == "one" {
				return nil
			}
			did[x.Do]++
			if n := len(done); n > 0 && len(done[n-1]) < 60 {
				done[n-1] = append(done[n-1], x)
			}
			if lately = append(lately, x); len(lately) > 60 {
				lately = lately[len(lately)-40:]
			}
			w.do(x)
			w.pump()
			return w.steady()
		})
		if err != nil {
			if k := kindOf(err); failures[k] == 0 {
				// It goes on, and fails: a log of a test that passed isn't read.
				var b strings.Builder
				for _, x := range lately[max(0, len(lately)-40):] {
					fmt.Fprintf(&b, "\n    %s", x)
				}
				t.Errorf("after %d steps: %v\n  the last of them:%s", steps, err, b.String())
			} else if len(failures) > 20 {
				t.Fatalf("too much fails: %v", failures)
			}
			failures[kindOf(err)]++
			_ = guard(w.settle)
		}
		// "Stop agentyard…" ends with the app quitting, and what's left of
		// one that didn't takes no call any more: it's opened again, as its
		// user would, and what the one that quit kept is let go of.
		if w.Quits > 0 {
			_ = guard(w.end)
			w, last = nil, nil
			fmt.Printf("%s  the app quit %d steps after it opened, and is opened again\n", time.Now().Format("15:04:05"), steps-opened)
			w, opened = open(s, sub(t.TempDir())), steps
			_ = guard(w.settle)
		}
		if c := w.App.Window(); c != last {
			last = c
			windows, done = append(windows, weak.Make(c)), append(done, nil)
		}
		if steps%every == every-1 {
			_ = guard(w.calm)
			// The rig keeps every terminal and page there was, with what the
			// app gave each: the closed ones are the test's own, and big.
			made[0], made[1] = made[0]+len(w.Terms), made[1]+len(w.Webs)
			w.Terms = slices.DeleteFunc(w.Terms, func(x *uitest.Term) bool { return x.Closed })
			w.Webs = slices.DeleteFunc(w.Webs, func(x *uitest.Web) bool { return x.Closed })
			made[0], made[1] = made[0]-len(w.Terms), made[1]-len(w.Webs)
			mb, objects := heap()
			terms := 0
			for _, x := range w.Terms {
				if !x.Closed {
					terms++
				}
			}
			fmt.Printf("%s  %d steps, %.1f MB of heap, %d objects, %d goroutines, %d of %d closed windows held, %d of %d terminals open, %d pages, %d calls noted\n",
				time.Now().Format("15:04:05"), steps+1, mb, objects, runtime.NumGoroutine(), held(), len(windows)-1, terms, made[0]+len(w.Terms), made[1]+len(w.Webs), len(w.Daemon.Calls()))
			// What it did since, and what's on screen: a soak that's stuck
			// where nothing can be done finds nothing.
			if os.Getenv("AGENTYARD_SOAK_SAY") != "" {
				texts := strings.Join(w.Texts(), " | ")
				if len(texts) > 400 {
					texts = texts[:400]
				}
				fmt.Printf("          did %v\n          shows %q\n", did, texts)
			}
			clear(did)
			if n, _ := strconv.Atoi(os.Getenv("AGENTYARD_SOAK_PROFILES")); n > 0 && (steps+1)%n == 0 {
				profile(fmt.Sprintf("soak-%d.heap", steps+1))
			}
			if !first && time.Since(begin) > long/10 {
				first = true
				profile("soak-first.heap")
			}
		}
	}
	profile("soak-last.heap")
	t.Logf("%d steps, failures: %v", steps, failures)
	// A call that waits for its answer keeps what asked, a closed window's
	// too, and the monkey holds answers back: with each given, and what the
	// app does then done, no closed window may be left. (One known cause is
	// left: TestClosedWindowIsHeldByAFileBehindAnother.)
	w.g.open()
	_ = guard(w.settle)
	left := held()
	for end := time.Now().Add(5 * time.Second); left > 0 && time.Now().Before(end); left = held() {
		heap()
		time.Sleep(50 * time.Millisecond)
	}
	if left > 0 {
		var b strings.Builder
		for i, p := range windows {
			if c := p.Value(); c != nil && c != w.App.Window() {
				fmt.Fprintf(&b, "\n  in one of them: %v", done[i])
			}
		}
		t.Errorf("%d of %d closed windows are still held, with every call answered%s", left, len(windows)-1, b.String())
	}
}
