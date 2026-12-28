package native

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// The lid's switch is held, asked for again, let go while the battery is low,
// and let go at the end. Nothing here changes this computer's.
func TestHoldLid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var said []bool
		var now atomic.Value
		now.Store(battery{80, true})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() {
			done <- holdLid(ctx, func(on bool) error { said = append(said, on); return nil }, func() (battery, bool) { return now.Load().(battery), true })
		}()
		step := func(b battery, want bool) {
			t.Helper()
			now.Store(b)
			time.Sleep(lidAgain)
			synctest.Wait()
			if got := said[len(said)-1]; got != want {
				t.Errorf("at %+v: %v", b, got)
			}
		}
		step(battery{80, true}, true)
		step(battery{21, true}, true)
		step(battery{20, true}, false)
		step(battery{23, true}, false) // not on and off around the limit
		step(battery{23, false}, true) // plugged in
		step(battery{5, false}, true)
		step(battery{5, true}, false)
		step(battery{60, true}, true)
		cancel()
		if err := <-done; err != nil || said[len(said)-1] {
			t.Errorf("ended with %v, %v", said[len(said)-1], err)
		}
	})
}

func TestHoldLidRefused(t *testing.T) {
	var said []bool
	no := errors.New("no")
	err := holdLid(t.Context(), func(on bool) error { said = append(said, on); return no }, func() (battery, bool) { return battery{}, false })
	if err != no || !slices.Equal(said, []bool{true, false}) {
		t.Errorf("%v, %v", err, said)
	}
}

// The process ends with its release, starts again if it dies, and the next
// one waits for the last to end.
func TestKeepLid(t *testing.T) {
	if os.Getenv("LID_HELPER") != "" {
		f, _ := os.OpenFile(os.Getenv("LID_HELPER"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
		f.WriteString("+")
		if os.Getenv("LID_DIES") == "" {
			os.Stdin.Read(make([]byte, 1))
			time.Sleep(200 * time.Millisecond)
		}
		f.WriteString("-")
		os.Exit(0)
	}
	log := filepath.Join(t.TempDir(), "log")
	command := func(env ...string) func() *exec.Cmd {
		return func() *exec.Cmd {
			c := exec.Command(os.Args[0], "-test.run=^TestKeepLid$")
			c.Env = append(append(os.Environ(), "LID_HELPER="+log), env...)
			return c
		}
	}
	until := func(prefix string) {
		t.Helper()
		var got []byte
		for range 300 {
			if got, _ = os.ReadFile(log); strings.HasPrefix(string(got), prefix) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("%q, want %q", got, prefix)
	}
	release := keepLid(command(), time.Minute)
	until("+")
	release()
	release = keepLid(command(), time.Minute) // at once: not before the first let go
	until("+-+")
	release()
	until("+-+-")
	release = keepLid(command("LID_DIES=1"), time.Millisecond)
	until("+-+-+-+-")
	release()
	lidTurn.Lock() // the last has ended
	lidTurn.Unlock()
}
