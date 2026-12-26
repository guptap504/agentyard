package creds

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
)

func putKey(t *testing.T, at string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte("fake-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return at
}

// Only what agentyard wrote is a copy: not a key that the user keeps in the
// secrets folder, whatever its name is, also once nothing names it any more.
func TestKeyCopies(t *testing.T) {
	home := t.TempDir()
	suf := harness.Default().Auth().KeyFile
	in := func(name string) string { return filepath.Join(home, "secrets", name) }
	ensure := func(agent, ref string) {
		t.Helper()
		s := &spec.Spec{Name: agent, Harness: harness.DefaultName(), Auth: spec.Auth{Mode: spec.AuthAPIKey, APIKey: &config.SecretRef{Scheme: "file", Name: ref}}}
		p := &spec.Plan{AuthMode: spec.AuthAPIKey, Credentials: []spec.Credential{{File: in(agent + suf), Header: "X-Key"}}}
		if err := (&Projector{Home: home}).Ensure(context.Background(), s, p); err != nil {
			t.Fatal(err)
		}
	}
	names := func(own ...string) []string {
		t.Helper()
		cs, err := KeyCopies(home, own)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, c := range cs {
			out = append(out, c.Agent+" "+filepath.Base(c.File))
		}
		return out
	}

	// From before there was a list: those of agents that ran here.
	os.MkdirAll(filepath.Join(home, "state", "old"), 0o700)
	os.MkdirAll(filepath.Join(home, "state", "self"), 0o700)
	putKey(t, in("old"+suf))
	mine := putKey(t, in("mine"+suf)) // no agent has this name
	self := putKey(t, in("self"+suf)) // the agent's key is kept where its copy goes
	putKey(t, in("a2a-token"))
	if got, want := names(self), []string{"old old" + suf}; !slices.Equal(got, want) {
		t.Errorf("without a list: %q, want %q", got, want)
	}

	outside := putKey(t, filepath.Join(home, "elsewhere", "key"))
	ensure("self", self)
	ensure("new", outside)
	ensure("other", mine)
	want := []string{"new new" + suf, "new new" + suf + ".header", "old old" + suf, "other other" + suf, "other other" + suf + ".header", "self self" + suf + ".header"}
	if got := names(); !slices.Equal(got, want) {
		t.Errorf("with one: %q, want %q", got, want)
	}

	gone, err := DropKeyCopies(home, nil, func(KeyCopy) bool { return true })
	if err != nil || len(gone) != len(want) {
		t.Errorf("dropped %v, %v", gone, err)
	}
	if got := names(); len(got) > 0 {
		t.Errorf("after that: %q", got)
	}
	for _, at := range []string{mine, self, outside, in("a2a-token")} {
		if b, err := os.ReadFile(at); err != nil || string(b) == "" {
			t.Errorf("the user's own %s: %v", at, err)
		}
	}
}

// A copy that's made as copies are deleted is one that's listed, or none: off
// the list it would pass for the user's own, and never be deleted.
func TestKeyCopyMadeWhileDropped(t *testing.T) {
	home := t.TempDir()
	at := filepath.Join(home, "secrets", "web"+harness.Default().Auth().KeyFile)
	s := &spec.Spec{Name: "web", Harness: harness.DefaultName(), Auth: spec.Auth{Mode: spec.AuthAPIKey,
		APIKey: &config.SecretRef{Scheme: "file", Name: putKey(t, filepath.Join(home, "key"))}}}
	for i := range 60 {
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if err := (&Projector{Home: home}).FillKey(context.Background(), s, at); err != nil {
					t.Error(err)
				}
			})
			wg.Go(func() {
				if _, err := DropKeyCopies(home, nil, func(KeyCopy) bool { return true }); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if _, err := os.Stat(at); err == nil && !isCopy(home, at) {
			t.Fatalf("round %d: a copy that isn't listed", i)
		}
	}
}
