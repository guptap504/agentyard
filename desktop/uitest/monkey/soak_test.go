package monkey

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"testing"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
)

// The monkey's apps close after a few hundred steps, so its heap figures
// can't show what one app keeps of each thing done to it. TestSoak is one app
// that lives through AGENTYARD_SOAK of the monkey's steps, as a user's does
// for days: it prints the heap as it goes, and writes heap profiles to
// AGENTYARD_SOAK_OUT (after the first tenth, and at the end) to tell what
// grew. What the fake daemon, terminals and system note of every call grows
// too, and is the test's own.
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
	var last *ui.Context
	held := func() (n int) {
		for _, p := range windows {
			if c := p.Value(); c != nil && c != w.App.Window() {
				n++
			}
		}
		return n
	}
	failures := map[string]int{}
	begin, first, steps, every := time.Now(), false, 0, 2000
	for end := begin.Add(long); time.Now().Before(end); steps++ {
		err := guard(func() error {
			if steps%50 == 49 {
				return w.calm()
			}
			w.do(next(r, w, look(w.Tester)))
			w.pump()
			return w.steady()
		})
		if err != nil {
			if k := kindOf(err); failures[k] == 0 {
				t.Logf("after %d steps: %v", steps, err)
			} else if len(failures) > 20 {
				t.Fatalf("too much fails: %v", failures)
			}
			failures[kindOf(err)]++
			_ = guard(w.settle)
		}
		if c := w.App.Window(); c != last {
			last = c
			windows = append(windows, weak.Make(c))
		}
		if steps%every == every-1 {
			_ = guard(w.calm)
			mb, objects := heap()
			terms := 0
			for _, x := range w.Terms {
				if !x.Closed {
					terms++
				}
			}
			fmt.Printf("%s  %d steps, %.1f MB of heap, %d objects, %d goroutines, %d of %d closed windows held, %d of %d terminals open, %d pages, %d calls noted\n",
				time.Now().Format("15:04:05"), steps+1, mb, objects, runtime.NumGoroutine(), held(), len(windows)-1, terms, len(w.Terms), len(w.Webs), len(w.Daemon.Calls()))
			if !first && time.Since(begin) > long/10 {
				first = true
				profile("soak-first.heap")
			}
		}
	}
	profile("soak-last.heap")
	t.Logf("%d steps, failures: %v", steps, failures)
}
