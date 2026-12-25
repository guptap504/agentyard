package core

import (
	"time"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/signin"
)

type (
	SignInNeed = signin.Need       // what's wrong with a login, and what can be done
	SignInRun  = control.SignInRun // a harness's sign-in in a terminal
)

func (c *Core) signIn(limit time.Duration, p control.SignInParams) (control.SignInResult, error) {
	if c.stopping.Load() {
		return control.SignInResult{}, ErrStopping
	}
	ctx, cancel := c.call(limit)
	defer cancel()
	return c.b.SignIn(ctx, p)
}

// LoginNeed is what's wrong with the login an agent would start with (nil:
// nothing), or, with agent "", a harness's own on a machine ("" this one);
// again: it was refused, whatever it looks like.
func (c *Core) LoginNeed(agent, harness, host string, again bool) (*SignInNeed, error) {
	r, err := c.signIn(time.Minute, control.SignInParams{Action: control.SignInLook, Agent: agent, Harness: harness, Host: host, Again: again})
	return r.Need, err
}

// LoginSeen changes as something is written where LoginNeed last looked for
// the harness's login; it reads none of it.
func (c *Core) LoginSeen(harness, host string) (string, error) {
	r, err := c.signIn(time.Minute, control.SignInParams{Action: control.SignInSeen, Harness: harness, Host: host})
	return r.Seen, err
}

// SignIn runs the harness's own sign-in as the user on a machine ("" this
// one), installing the harness first if it's missing, or joins the one that
// runs. pick is one of SignInNeed.Pick, or "". SignInStatus follows it, and
// one that nobody follows ends after a while; EndSignIn ends it.
func (c *Core) SignIn(harness, host, pick string) (*SignInRun, error) {
	r, err := c.signIn(15*time.Minute, control.SignInParams{Action: control.SignInStart, Harness: harness, Host: host, Pick: pick})
	return r.Run, err
}

func (c *Core) SignInStatus(harness, host string) (*SignInRun, error) {
	r, err := c.signIn(time.Minute, control.SignInParams{Action: control.SignInStatus, Harness: harness, Host: host})
	if r.Run != nil && r.Run.Found != "" {
		c.forceRefresh()
	}
	return r.Run, err
}

func (c *Core) EndSignIn(harness, host string) error {
	_, err := c.signIn(time.Minute, control.SignInParams{Action: control.SignInEnd, Harness: harness, Host: host})
	return err
}

// OwnLogin has agent sign in to harness in its own window from its next
// start, for it alone (mode login in its mesh.yaml).
func (c *Core) OwnLogin(agent, harness string) error {
	defer c.forceRefresh()
	return c.b.OwnLogin(agent, harness)
}

// MoveFolder says where agent's project folder is now, after it was moved.
func (c *Core) MoveFolder(agent, dir string) error {
	defer c.forceRefresh()
	return c.b.MoveFolder(agent, dir)
}

// SignInAttach says where a sign-in's terminal is. Nobody's keys are told
// to anyone: it's no agent's.
func (c *Core) SignInAttach(r SignInRun) (Attach, error) {
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	t, err := c.gui.SignInTarget(ctx, r)
	if err != nil {
		return Attach{}, err
	}
	return Attach{Window: r.Window, Addr: t.Addr, SessionID: t.SessionID, Session: t.Session, Version: cli.Version, Asks: true}, nil
}
