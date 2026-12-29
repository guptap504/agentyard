//go:build darwin || windows || linux

package wire

import (
	"testing"
	"time"
)

func TestFrames(t *testing.T) {
	const name = "dev.agentyard.browser.test"
	in, err := Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(name); err == nil {
		t.Error("two have one name")
	}
	out, err := Dial(name)
	if err != nil {
		t.Fatal(err)
	}
	want := Frame{Page: 7, Kind: FramePopup, Picture: 2, X: -3, Y: 4, W: 5, H: 6}
	for range 3 {
		if err := out.Send(want, 0); err != nil {
			t.Fatal(err)
		}
		if got, picture, err := in.Receive(); err != nil || got != want || picture != 0 {
			t.Fatal(got, picture, err)
		}
	}
	// One that doesn't listen holds nobody up for long.
	begin := time.Now()
	for i := 0; ; i++ {
		if out.Send(want, 0) != nil {
			break
		}
		if i > 1000 {
			t.Fatal("it takes any number")
		}
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Error("it waited", d)
	}
	ended := make(chan error)
	go func() {
		for {
			if _, _, err := in.Receive(); err != nil {
				ended <- err
				return
			}
		}
	}()
	time.Sleep(20 * time.Millisecond)
	in.CloseListen()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("Receive still waits")
	}
	if out.Send(want, 0) == nil {
		t.Error("sent to nobody")
	}
	if _, err := Dial(name + ".not"); err == nil {
		t.Error("found one that isn't there")
	}
}
