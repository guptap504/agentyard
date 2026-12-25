package monkey

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/signin"
)

// signingIn has a sign-in's terminal on screen, from an agent's menu.
func signingIn(t *testing.T, r *uitest.Rig) *uitest.Term {
	t.Helper()
	r.App.SignInAgain("claude", "", func() {})
	r.Settle()
	time.Sleep(750 * time.Millisecond) // it takes no press at once
	r.Settle()
	r.Click("Sign in on this Mac")
	r.Until("its terminal", func() bool { return len(r.Terms) > 0 && r.Terms[len(r.Terms)-1].Shown })
	return r.Terms[len(r.Terms)-1]
}

// A right click on a sign-in's terminal, which the app adds nothing to.
func TestSignInTerminalMenu(t *testing.T) {
	r := rig(t, 1320, 840, nil)
	signingIn(t, r)
	if err := r.RightClick("Terminal"); err != nil {
		t.Fatal(err)
	}
	if n := len(r.MenuPaths()); n != 1 {
		t.Errorf("%d items: %q", n, r.MenuPaths())
	}
	r.CloseMenu()
}

// The app that closes lets go of a sign-in's terminal.
func TestSignInAsTheAppCloses(t *testing.T) {
	var r *uitest.Rig
	t.Run("app", func(t *testing.T) {
		r = rig(t, 1320, 840, nil)
		signingIn(t, r)
	})
	if !r.Terms[0].Closed {
		t.Error("its terminal is left open")
	}
}

// A bug that closes the dialog ends the sign-in it showed, and Try again has
// the choices back, from which another starts.
func TestSignInDialogBreaks(t *testing.T) {
	was := app.SignInEvery
	app.SignInEvery = 20 * time.Millisecond
	t.Cleanup(func() { app.SignInEvery = was })
	r, bug := breaking(t, "agent")
	x := signingIn(t, r)
	bug.Set(true)
	r.Settle()
	bug.Set(false)
	r.Has("hit a bug and closed")
	ended := func() bool { return strings.HasSuffix(strings.Join(r.Daemon.Calls(), "; "), "SignIn end claude") }
	if !x.Closed || !ended() {
		t.Errorf("the terminal closed: %v; the sign-in ended: %v", x.Closed, ended())
	}
	r.Click("Try again")
	r.Settle()
	r.Has("Sign in on this Mac")
	time.Sleep(750 * time.Millisecond)
	r.Settle()
	r.Click("Sign in on this Mac")
	r.Until("another terminal", func() bool { return len(r.Terms) > 1 })
	r.Daemon.Update(func(m *coretest.Mesh) {
		for _, x := range m.SignIns {
			x.Exited, x.Found = true, "a file"
		}
	})
	r.Until("it's followed", func() bool { return r.App.SignIn.Peek() == nil })
	r.Key(0, ui.KeyEscape)
	if !r.Terms[1].Closed {
		t.Error("the second terminal is left open")
	}
}

// An error as long as it likes leaves a dialog its buttons, and room for what
// it asks; the error scrolls. It takes the place of what was said before.
func TestSignInWithALongError(t *testing.T) {
	r := rig(t, 900, 460, func(m *coretest.Mesh) { m.Needs = map[string]*signin.Need{"billing": need("billing", 0)} })
	r.App.Open("billing")
	r.Settle()
	time.Sleep(750 * time.Millisecond)
	r.Click("Look again")
	r.Settle()
	const old = "There's still no login that agents can use."
	r.Has(old)
	r.Daemon.Fail("SignIn", errors.New(strings.Repeat("a very long reason ", 60)))
	r.Click("Look again")
	r.Settle()
	r.Has("a very long reason")
	r.Hasnt(old)
	clean(t, r, "with a long error")
	r.Shots("signin-long-error")
}
