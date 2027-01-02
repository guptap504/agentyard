package linktest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/testkit"
)

// A computer's clock that's put forward or back while its daemon runs: by the
// network's time, by hand, or as it wakes. Go has no clock for a test to set
// but synctest's, which only goes forward, and with the time it takes. So this
// builds the test's program once more (a minute, the first time) with a Go
// whose clock can be put off, and runs TestWithTheClockOff
// in it. Only with -long, or -strict.
func TestClockJumps(t *testing.T) {
	t.Parallel()
	if *long == 0 && !*strict {
		t.Skip("only with -long or -strict: it builds all of Go again")
	}
	dir := testkit.ShortDir(t)
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Skip("no go here")
	}
	src := filepath.Join(strings.TrimSpace(string(root)), "src", "runtime", "timestub.go")
	b, err := os.ReadFile(src)
	const real = "sec, nsec = walltime()\n"
	if err != nil || runtime.GOOS == "windows" || runtime.GOOS == "linux" && runtime.GOARCH == "amd64" || !strings.Contains(string(b), real) {
		t.Skip("this Go's clock is somewhere else")
	}
	mine := strings.Replace(string(b), real, real+"\tsec += clockOff\n", 1) +
		"\n// clockOff is for internal/link/linktest.\n//\n//go:linkname clockOff\nvar clockOff int64\n"
	over := map[string]map[string]string{"Replace": {src: filepath.Join(dir, "timestub.go")}}
	j, _ := json.Marshal(over)
	for name, what := range map[string]string{"timestub.go": mine, "overlay.json": string(j)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(what), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "clock.test")
	build := exec.Command("go", "test", "-c", "-tags", "clockoff", "-overlay", filepath.Join(dir, "overlay.json"), "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building: %v\n%s", err, out)
	}
	args := []string{"-test.v", "-test.run", "^TestWithTheClockOff$"}
	if *strict {
		args = append(args, "-strict")
	}
	out, err := exec.Command(bin, args...).CombinedOutput()
	t.Logf("%s", out)
	if err != nil || !strings.Contains(string(out), "--- PASS: TestWithTheClockOff") {
		t.Errorf("with the clock off: %v", err)
	}
}

// putClock puts this program's clock off by d from now on (clockoff_test.go).
var putClock func(d time.Duration)

func TestWithTheClockOff(t *testing.T) {
	if putClock == nil {
		t.Skip("TestClockJumps runs it, with a clock that can be put off")
	}
	defer putClock(0)
	for _, d := range []time.Duration{time.Hour, -time.Hour, 20 * 24 * time.Hour, -20 * 24 * time.Hour, 10 * time.Second, -10 * time.Second} {
		t.Run(fmt.Sprint("a line that lives, ", d), func(t *testing.T) {
			n, a, b := pair(t)
			quickly(a, b)
			b.reply = true
			putClock(0)
			b.start()
			a.start()
			linked(t, a, b)
			for i := range 100 {
				a.task("b", fmt.Sprint("t-", i), "hello")
				time.Sleep(3 * time.Millisecond)
				if i == 50 {
					putClock(d)
				}
			}
			n.settle(t)
			// What was sent isn't taken again for having been long ago.
			a.close()
			b.close()
			a.start()
			b.start()
			linked(t, a, b)
			n.settle(t)
		})
		t.Run(fmt.Sprint("a line that goes silent, ", d), func(t *testing.T) {
			n, a, b := pair(t)
			quickly(a, b)
			putClock(0)
			b.start()
			a.start()
			linked(t, a, b)
			putClock(d)
			at, was := time.Now(), n.dialled("a", "b")
			n.each("", "", (*line).mute)
			a.task("b", "t-1", "hello")
			for n.dialled("a", "b") == was && time.Since(at) < 3*time.Second {
				time.Sleep(5 * time.Millisecond)
			}
			if took := time.Since(at); took > quickDead && !flawed(t, "the clock put back") {
				t.Errorf("the line was given up after %s, not %s", took, quickDead)
			}
			putClock(0)
			n.settle(t)
		})
	}
	// The line breaks as b takes a task, and is back after 20 days: b still
	// knows that it took it.
	t.Run("an answer that's lost for long", func(t *testing.T) {
		n, a, b := pair(t)
		quickly(a, b)
		putClock(0)
		b.answer = func(string, string, string) error {
			n.faults(func(string, string, int) fault { return fault{refuse: errors.New("no route")} })
			n.cut()
			return nil
		}
		b.start()
		a.start()
		linked(t, a, b)
		a.task("b", "t-1", "hello")
		until(t, 10*time.Second, "b to have it", func() bool { b.book.mu.Lock(); defer b.book.mu.Unlock(); return len(b.got) == 1 })
		time.Sleep(100 * time.Millisecond)
		a.close()
		b.close()
		b.answer = nil
		n.faults(nil)
		putClock(20 * 24 * time.Hour)
		b.start()
		a.start()
		n.takenTwice = flawed(t, "forgotten after a week")
		n.settle(t)
	})
}
