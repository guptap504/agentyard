package creds

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
)

// In a space the machine's own login and the forwarded one never stand in
// for each other, in the sources or on disk.
func TestSpaceSourcesAreApart(t *testing.T) {
	user := t.TempDir()
	space := filepath.Join(user, config.SpaceName("abc123"))
	if _, err := config.JoinSpace(space, "me0001", "mine", time.Now()); err != nil {
		t.Fatal(err)
	}
	owners := 0
	for _, a := range harness.All() {
		name := a.Info().Name
		if a.Auth().Host == nil {
			continue
		}
		own := map[string]Source{name: SourceFunc(func(context.Context) (Login, error) {
			owners++
			return Login{AccessToken: "fake-owners-key-0123", Meta: Meta{Kind: harness.KindAPIKey}}, nil
		})}
		sent := errors.New("nothing forwarded")
		srcs := SourcesIn(space, own, func(harness.Adapter) Source {
			return SourceFunc(func(context.Context) (Login, error) { return Login{}, sent })
		})
		owners = 0
		if l, err := srcs[name].Login(t.Context()); !errors.Is(err, sent) || owners != 0 {
			t.Errorf("%s: with nothing forwarded it got %+v %v, and asked the owner's %d times", name, l, err, owners)
		}
		if l, err := srcs[OfMachine(name)].Login(t.Context()); err != nil || l.AccessToken != "fake-owners-key-0123" {
			t.Errorf("%s@machine: %v", name, err)
		}
		if at := SourcesIn(filepath.Join(user, ".agentyard"), own, func(harness.Adapter) Source { return srcs[name] }); at[OfMachine(name)] != nil {
			t.Errorf("%s: two logins on one's own computer", name)
		} else if l, err := at[name].Login(t.Context()); err != nil || l.AccessToken == "" {
			t.Errorf("%s: one's own computer: %v", name, err)
		}
		one, two := StoreNamed(space, name), StoreNamed(space, OfMachine(name))
		if one.Token == "" {
			continue
		}
		if one.Token == two.Token || one.Meta == two.Meta || two.Harness != name || !strings.HasPrefix(two.Token, space) {
			t.Errorf("%s: stores %+v and %+v", name, one, two)
		}
		for _, f := range []string{one.Token, two.Token, two.Meta} {
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte("fake"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := DropMachine(space, name); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(one.Token); err != nil {
			t.Errorf("%s: the forwarded copy went with the machine's: %v", name, err)
		}
		if _, err := os.Stat(two.Token); err == nil {
			t.Errorf("%s: the machine's copy stays", name)
		}
	}
}
