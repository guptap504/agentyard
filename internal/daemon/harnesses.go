package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/versions"
)

var _ control.Harnesser = (*Daemon)(nil)

// harnessesOfAgents are the coding agents that the agents here are.
func (d *Daemon) harnessesOfAgents() []string {
	if d.Broker == nil {
		return nil
	}
	return d.Broker.HarnessesOfAgents()
}

// Harnesses is the user setting up the coding agents that a machine has: this
// one, or one that it dials, which does it itself. Each has its own list,
// versions, scripts and repositories.
func (d *Daemon) Harnesses(ctx context.Context, p control.HarnessesParams) (a control.HarnessesAnswer, err error) {
	if p.Action == control.HarnessesEverywhere {
		return a, d.harnessesEverywhere(ctx, p)
	}
	if p.Host != "" && p.Host != d.Broker.Mesh().SelfName() {
		return d.harnessesOn(ctx, p.Host, p)
	}
	m := d.versions
	if m == nil {
		return a, errors.New("agentyard isn't set up here yet")
	}
	switch p.Action {
	case control.HarnessesList:
		a.Installed = m.Listed()
	case control.HarnessesLibrary:
		l := m.Library(ctx, p.Now)
		a.Library = &l
	case control.HarnessesAdd:
		err = m.Add(ctx, p.Name)
	case control.HarnessesRemove:
		err = m.Drop(ctx, p.Name)
	case control.HarnessesVersion:
		err = m.Set(ctx, p.Name, p.Version)
	case control.HarnessesLook:
		m.LookAll()
	case control.HarnessesReview:
		a.Review = review(p.Name, p.Files)
		a.Review.Replaces = slices.Contains(harness.Names(), p.Name)
	case control.HarnessesFiles:
		a.Files, err = m.Files(p.Name)
	case control.HarnessesWrite:
		err = m.Write(p.Name, p.Files)
	case control.HarnessesRestore:
		err = m.Restore(ctx, p.Name)
	case control.HarnessesChoice:
		var c versions.Choice
		if c, err = m.Choice(p.Name); err == nil {
			a.Choice = &c
		}
	case control.HarnessesTake:
		if p.Choice == nil {
			return a, errors.New("it says nothing to do")
		}
		err = m.Take(ctx, *p.Choice)
	case control.HarnessesFrom:
		err = m.AddRepo(ctx, p.Repo)
	case control.HarnessesNotFrom:
		err = m.DropRepo(p.Repo)
	default:
		err = fmt.Errorf("unknown harnesses action %q", p.Action)
	}
	return a, err
}

// review reads files as the plugin of name, without using them.
func review(name string, files map[string][]byte) *control.HarnessReview {
	out := &control.HarnessReview{}
	out.Name, out.Title = name, name
	a, err := plugins.Made(name, files, func(v int) string { return fmt.Sprint(v) })
	if err != nil {
		out.Problem = err.Error()
		return out
	}
	out.Plugin = plugins.Entry(a)
	return out
}

// harnessesFor is how long another machine may take: it may get a script or
// two.
const harnessesFor = 2 * time.Minute

// harnessesOn has the daemon on host do it.
func (d *Daemon) harnessesOn(ctx context.Context, host string, p control.HarnessesParams) (a control.HarnessesAnswer, err error) {
	ctx, cancel := context.WithTimeout(ctx, harnessesFor)
	defer cancel()
	p.Host = ""
	if err := d.control(ctx, host, control.MethodHarnesses, p, &a); err != nil {
		if strings.Contains(err.Error(), "unknown control method") || strings.Contains(err.Error(), "unknown harnesses action") {
			err = fmt.Errorf("%s's agentyard is older than this one: update it on its page first", host)
		}
		return a, err
	}
	return a, nil
}

// harnessesEverywhere has this machine and those it dials do with a coding
// agent as one of them does, or get them from a repository too. Its error is of
// all that couldn't.
func (d *Daemon) harnessesEverywhere(ctx context.Context, p control.HarnessesParams) error {
	do := control.HarnessesParams{Action: control.HarnessesFrom, Repo: p.Repo}
	if p.Name != "" {
		a, err := d.Harnesses(ctx, control.HarnessesParams{Action: control.HarnessesChoice, Host: p.Host, Name: p.Name})
		if err != nil {
			return err
		}
		do = control.HarnessesParams{Action: control.HarnessesTake, Choice: a.Choice}
	}
	self := d.Broker.Mesh().SelfName()
	on := []string{""}
	for _, h := range d.Broker.Mesh().Hosts {
		if h.URL != "" {
			on = append(on, h.Name)
		}
	}
	errs := make([]error, len(on))
	var wg sync.WaitGroup
	for i, host := range on {
		if p.Name != "" && (host == p.Host || host == "" && p.Host == self) {
			continue
		}
		wg.Go(func() {
			do := do
			do.Host = host
			_, err := d.Harnesses(ctx, do)
			if err != nil && p.Repo != "" && strings.Contains(err.Error(), pluginindex.ErrThere) {
				err = nil // that's what was asked for
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", cmp.Or(host, "this computer"), err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}
