package core

import (
	"context"
	"errors"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
)

// A search of a project's files ends the one before it: its call is let go
// of, and the daemon is told the same session, which ends it there. Nothing
// is asked for a text too short to search for, unless there's one to end.
func TestFileSearchEndsTheOneBefore(t *testing.T) {
	r := start(t)
	if got, err := r.FileSearch("web", "", control.FileQuery{Text: "l"}, true); err != nil || got.Matches == nil || len(got.Matches) != 0 || len(r.daemon.Searched()) != 0 {
		t.Fatalf("a letter: %+v, %v, asked %v", got, err, r.daemon.Searched())
	}
	got, err := r.FileSearch("web", "", control.FileQuery{Text: "login"}, true)
	if err != nil || len(got.Matches) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	release := r.daemon.Hold("FileSearch")
	defer release()
	first := make(chan error, 1)
	go func() {
		_, err := r.FileSearch("web", "", control.FileQuery{Text: "login"}, false)
		first <- err
	}()
	wait(t, "the search", func() bool { return len(r.daemon.Searched()) == 2 })
	second := make(chan error, 1)
	go func() {
		_, err := r.FileSearch("web", "", control.FileQuery{Text: "logins"}, false)
		second <- err
	}()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("the search before ended with %v", err)
	}
	wait(t, "the next search", func() bool { return len(r.daemon.Searched()) == 3 })
	// Nothing to find now: the one under way is ended, here and there.
	third := make(chan error, 1)
	go func() {
		_, err := r.FileSearch("web", "", control.FileQuery{}, false)
		third <- err
	}()
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Errorf("the search before ended with %v", err)
	}
	if err := <-third; err != nil {
		t.Errorf("ending it: %v", err)
	}
	s := r.daemon.Searched()
	if len(s) != 4 || !s[3].Query.Short() || s[0].Session == "" || len(s[0].Session) > 128 {
		t.Fatalf("asked %+v", s)
	}
	for _, x := range s {
		if x.Session != s[0].Session || x.Agent != "web" {
			t.Errorf("asked %+v in session %q", x, s[0].Session)
		}
	}
	if !s[0].Fresh || s[1].Fresh {
		t.Errorf("fresh: %+v", s)
	}
	// With none under way, nothing more is asked.
	if _, err := r.FileSearch("web", "", control.FileQuery{}, false); err != nil || len(r.daemon.Searched()) != 4 {
		t.Errorf("%v, asked %d", err, len(r.daemon.Searched()))
	}
	// Another app's searches are another session's.
	other := start(t)
	if _, err := other.FileSearch("web", "", control.FileQuery{Text: "login"}, true); err != nil {
		t.Error(err)
	}
	if o := other.daemon.Searched(); len(o) != 1 || o[0].Session == s[0].Session {
		t.Errorf("another app asked %+v", o)
	}
	// As the app closes, a search under way is let go of.
	last := make(chan error, 1)
	go func() {
		_, err := r.FileSearch("web", "", control.FileQuery{Text: "login"}, false)
		last <- err
	}()
	wait(t, "the search", func() bool { return len(r.daemon.Searched()) == 5 })
	r.Close()
	if err := <-last; !errors.Is(err, context.Canceled) {
		t.Errorf("as the app closed the search ended with %v", err)
	}
}
