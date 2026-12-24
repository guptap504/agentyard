package core

// The macOS permissions of agents without isolation (Screen Recording and
// Accessibility). macOS gives them to the app responsible for a process: for
// an agent, whichever app started the daemon that started agentyard's Rex
// server, which may be another app than this one, or a terminal. So the
// status is always the daemon's (internal/macperm, asked from inside that
// server) and never this app's own, and the guide is for that app.

import (
	"context"
	"errors"
	"time"

	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/macperm"
)

// MacPermissions is what macOS lets the agents do, and the app it judges
// them by (App's bundle path and Name; "" when none is known). nil off
// macOS.
type MacPermissions = macperm.Status

func (c *Core) MacPermissions() (*MacPermissions, error) { return c.b.MacPermissions(c.ctx) }

// ErrNoApp: macOS has no app to give the permission to that agentyard knows
// of (launchd or ssh started the daemon).
var ErrNoApp = errors.New("agentyard doesn't know which app macOS judges the agents by, so there's nothing to add")

// Guided is how GuideMac ended.
type Guided struct {
	Status *MacPermissions // the agents' own, read after
	// Granted: the agents have the permission.
	Granted bool
	// Manual: the guide couldn't watch for it, since this app has the
	// permission already and the agents' app hasn't. The settings page is
	// open; show the steps to add the app by hand.
	Manual bool
}

// GuideMac opens System Settings at the permission and shows the steps to
// give it to the app the agents answer to, until they have it, the user
// closes it, or ctx ends. Start it only by the user's click.
func (c *Core) GuideMac(ctx context.Context, p native.Permission) (Guided, error) {
	st, err := c.MacPermissions()
	switch {
	case err != nil:
		return Guided{}, err
	case st == nil:
		return Guided{}, errors.ErrUnsupported
	case hasPermission(st, p):
		return Guided{Status: st, Granted: true}, nil
	case st.App == "":
		return Guided{Status: st}, ErrNoApp
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.ctx, cancel)()
	watched := make(chan struct{})
	crash.Go(func() { // the daemon's answer ends the guide
		defer close(watched)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(c.every.macPoll):
			}
			if s, err := c.MacPermissions(); err == nil && s != nil && hasPermission(s, p) {
				cancel()
				return
			}
		}
	})
	own, err := c.sys.GuidePermission(ctx, p, st.App, st.Name)
	ended := ctx.Err() != nil
	cancel()
	<-watched
	if s, serr := c.MacPermissions(); serr == nil && s != nil {
		st = s
	}
	g := Guided{Status: st, Granted: hasPermission(st, p)}
	if g.Granted || ended {
		return g, nil
	}
	if own { // this app's own answer, which says nothing of the agents'
		g.Manual = true
		return g, c.sys.OpenPrivacySettings(p)
	}
	return g, err
}

func hasPermission(s *MacPermissions, p native.Permission) bool {
	if !s.Checked {
		return false
	}
	switch p {
	case native.ScreenRecording:
		return s.ScreenRecording
	case native.Accessibility:
		return s.Accessibility
	}
	return false
}
