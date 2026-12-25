//go:build e2e

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	_ "github.com/egoist/mygo/plugins/automation" // never in a release: it lets another process drive the app
	"github.com/guptap504/agentyard/desktop/native"
)

// The end-to-end tests' build (go build -tags e2e) is driven over
// $MYGO_AUTOMATION, and stays out of the user's way: no Dock icon, no focus.
// On a virtual display AGENTYARD_E2E_FOCUS=1 has it behave as the app does,
// with the launcher's shortcut.
func init() {
	if dir := os.Getenv("AGENTYARD_E2E_MEMORY"); dir != "" {
		go memory(dir)
	}
	if os.Getenv("AGENTYARD_E2E_FOCUS") != "" {
		return
	}
	quiet, native.Quiet = true, true
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	if os.Getenv("AGENTYARD_E2E_DESKTOP") == "fake" {
		// Windows, menus, dialogs, links, the clipboard and notifications of
		// MyGo's fake desktop: nothing of the app reaches the user's. For
		// tests that click everything. A dialog is cancelled, unless
		// $AGENTYARD_E2E_ANSWER says otherwise.
		apptest.Install()
		if file := os.Getenv("AGENTYARD_E2E_ANSWER"); file != "" {
			go answers(file)
		}
	}
}

// answers has the next message dialogs press the buttons whose numbers (from
// 0) a test writes to file, which goes once it's read; <file>.log has what
// was asked.
func answers(file string) {
	for told := 0; ; time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(file); err == nil && os.Remove(file) == nil {
			for f := range strings.FieldsSeq(string(b)) {
				if n, err := strconv.Atoi(f); err == nil {
					apptest.AnswerMessage(mygo.MessageResult{Button: n})
				}
			}
		}
		all := apptest.Dialogs()
		if told == len(all) {
			continue
		}
		told = min(told, len(all)) // fewer: memory had them forgotten
		if f, err := os.OpenFile(file+".log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			for _, d := range all[told:] {
				if m := d.Message; m != nil {
					fmt.Fprintf(f, "%q %q %q answered=%v\n", m.Message, m.Detail, m.Buttons, d.Answered)
				}
			}
			f.Close()
		}
		told = len(all)
	}
}

// memory writes to dir/memory.txt, each minute, what the app holds on the Go
// heap (after a collection), and profiles of the heap and of the goroutines
// every ten. A file dir/reset has the fake desktop forget the dialogs it
// keeps for tests, so that the next line shows what they took.
func memory(dir string) {
	began := time.Now()
	for n := 0; ; n++ {
		note := ""
		if os.Remove(filepath.Join(dir, "reset")) == nil {
			note = fmt.Sprintf(" (%d dialogs forgotten)", len(apptest.Dialogs()))
			apptest.Reset()
		}
		runtime.GC()
		runtime.GC() // the first one's finalizers let go of more
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		if f, err := os.OpenFile(filepath.Join(dir, "memory.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, "%6.1f min: live %.1f MB in %d objects, heap held %.1f MB, returned %.1f MB, stacks %.1f MB, %d goroutines, %d dialogs kept%s\n", time.Since(began).Minutes(),
				float64(m.HeapAlloc)/(1<<20), m.HeapObjects, float64(m.HeapSys-m.HeapReleased)/(1<<20), float64(m.HeapReleased)/(1<<20), float64(m.StackSys)/(1<<20), runtime.NumGoroutine(), len(apptest.Dialogs()), note)
			f.Close()
		}
		if n%10 == 0 {
			for name, how := range map[string]int{"heap": 0, "goroutine": 1} { // 1: as text
				if f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-%d.pprof", name, n))); err == nil {
					_ = pprof.Lookup(name).WriteTo(f, how)
					f.Close()
				}
			}
		}
		time.Sleep(time.Minute)
	}
}
