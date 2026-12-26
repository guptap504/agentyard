package broker

import (
	"testing"
	"time"
)

func TestFake(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	c := NewFakeClock(t0)
	var got []string
	at := func(name string) func() {
		return func() { got = append(got, name+"@"+c.Now().Sub(t0).String()) }
	}
	c.AfterFunc(2*time.Second, at("b"))
	c.AfterFunc(time.Second, at("a"))
	stopped := c.AfterFunc(1500*time.Millisecond, at("never"))
	c.AfterFunc(time.Second, func() {
		got = append(got, "a2@"+c.Now().Sub(t0).String())
		c.AfterFunc(500*time.Millisecond, at("chained")) // due within this Advance
	})
	if !stopped.Stop() || stopped.Stop() {
		t.Error("Stop reports whether it stopped the call")
	}
	c.Advance(0)
	if len(got) != 0 {
		t.Fatalf("nothing due at 0: %v", got)
	}
	c.Advance(3 * time.Second)
	want := []string{"a@1s", "a2@1s", "chained@1.5s", "b@2s"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if c.Now() != t0.Add(3*time.Second) {
		t.Errorf("Now = %v", c.Now())
	}
	c.AfterFunc(0, at("zero"))
	c.Advance(0)
	if got[len(got)-1] != "zero@3s" {
		t.Errorf("AfterFunc(0) runs at the next Advance: %v", got)
	}
}
