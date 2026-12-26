package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/state"
)

// A copy of an API key lasts as long as an agent has a use for it: one of
// an agent that's gone, or of a harness the agent no longer has, goes at the
// daemon's start; at a change of login, once what runs with it has stopped.
// The user's own files stay.
func TestKeyCopiesGoWithTheirUse(t *testing.T) {
	tmp, err := os.MkdirTemp("", "ayk") // short: a socket's path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	home := filepath.Join(tmp, "h")
	suf := harness.Default().Auth().KeyFile
	other := ""
	for _, a := range harness.All() {
		if f := a.Auth().KeyFile; f != "" && f != suf {
			other = f
		}
	}
	in := func(name string) string { return filepath.Join(home, "secrets", name) }
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	source, users := filepath.Join(tmp, "my-key"), in("spare"+suf)
	for _, at := range []string{source, users, in("x" + suf), in("x" + other), in("gone" + suf)} {
		if err := os.WriteFile(at, []byte("fake-key"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"x", "gone"} {
		os.MkdirAll(filepath.Join(home, "state", n), 0o700)
	}
	gitInit(t, filepath.Join(tmp, "repo"))
	mesh := func(auth string) {
		t.Helper()
		text := fmt.Sprintf("projects:\n  x: { path: %s }\ndefaults:\n  auth: { %s: { %s } }\n", filepath.Join(tmp, "repo"), harness.DefaultName(), auth)
		if err := os.WriteFile(filepath.Join(home, "mesh.yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	there := func(at string) bool { _, err := os.Stat(at); return err == nil }
	mesh("api_key: 'file:" + source + "'")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	d := startTestDaemon(t, ctx, tmp, home, LinkOptions{}).d
	waitUntil(t, "the unused copies gone", 10*time.Second, func() bool { return !there(in("gone"+suf)) && !there(in("x"+other)) })
	if !there(in("x" + suf)) {
		t.Fatal("the copy that x has a use for is gone")
	}

	if err := d.Broker.Up("x"); err != nil {
		t.Fatal(err)
	}
	is := func(st state.State) func() bool {
		return func() bool { l, _ := d.Live(ctx); return l["x"].State == st }
	}
	waitUntil(t, "x up", 10*time.Second, is(state.Idle))
	mesh("mode: login")
	d.ReloadConfig()
	time.Sleep(2500 * time.Millisecond) // two looks
	if !there(in("x" + suf)) {
		t.Fatal("the copy went while x still ran with it")
	}
	if err := d.Broker.Stop("x"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "x's copy gone", 10*time.Second, func() bool { return !there(in("x" + suf)) })
	for _, at := range []string{source, users} {
		if !there(at) {
			t.Errorf("the user's own %s is gone", at)
		}
	}
}
