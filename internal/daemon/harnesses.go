package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/versions"
)

var _ control.Harnesser = (*Daemon)(nil)

// harnessesOfAgents are the coding agents that the user's agents are, here and
// on the machines this one dials.
func (d *Daemon) harnessesOfAgents() []string {
	if d.Broker == nil {
		return nil
	}
	return d.Broker.HarnessesOfAgents()
}

// Harnesses is the user setting up the coding agents they have. There's one
// list, and one version of each, for this computer and the machines it dials:
// those are told of each change, and of all of it when they link.
func (d *Daemon) Harnesses(ctx context.Context, p control.HarnessesParams) (a control.HarnessesAnswer, err error) {
	m := d.versions
	if m == nil {
		return a, errors.New("agentyard isn't set up here yet")
	}
	switch p.Action {
	case control.HarnessesAdd, control.HarnessesVersion, control.HarnessesWrite, control.HarnessesRestore, control.HarnessesFrom, control.HarnessesNotFrom:
		defer func() {
			if err == nil {
				d.tellHarnesses()
			}
		}()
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
	case control.HarnessesAway:
		a.Away = d.harnessesAway(ctx)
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

// tellHarnesses has the machines that this one dials do as the user chose here.
func (d *Daemon) tellHarnesses() {
	for _, l := range d.Links() {
		if l.Dials && l.Up {
			crash.Go(func() { d.tellHarnessesTo(l.Host) })
		}
	}
}

// farTry is how long another machine may take to do as it's told: it may get a
// script or two.
const farTry = 2 * time.Minute

func (d *Daemon) tellHarnessesTo(host string) {
	if d.versions == nil {
		return
	}
	ctx, cancel := context.WithTimeout(d.ctx, farTry)
	defer cancel()
	say := control.HarnessChoices{Choices: d.versions.Choices()}
	if r, err := d.versions.Repos(); err == nil {
		say.Repos = &r
	}
	err := d.control(ctx, host, control.MethodFollowHarnesses, say, nil)
	if err != nil && ctx.Err() == nil && !isUnknownMethod(err) { // an older one goes on by itself
		d.log.Warn("links: "+host+" can't have all the coding agents as they are here", "host", host, "error", err.Error())
	}
}

func isUnknownMethod(err error) bool {
	return strings.Contains(err.Error(), "unknown control method") || strings.Contains(err.Error(), "unknown method")
}

// harnessesAway says which coding agents the machines this one dials have at
// another version than here, or couldn't be had as they were asked for.
func (d *Daemon) harnessesAway(ctx context.Context) []control.HarnessAway {
	here := map[string]versions.Status{}
	for _, x := range d.versions.Listed() {
		here[x.Name] = x.Program
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out = []control.HarnessAway{}
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, l := range d.Links() {
		if !l.Dials || !l.Up {
			continue
		}
		wg.Go(func() {
			var mi control.MachineInfo
			if d.control(ctx, l.Host, "machine", control.MachineParams{}, &mi) != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, s := range mi.Versions {
				if h, ok := here[s.Harness]; ok && (s.Version != h.Version || s.State != versions.Current) {
					out = append(out, control.HarnessAway{Host: l.Host, Name: s.Harness, Is: s})
				}
			}
		})
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b control.HarnessAway) int { return strings.Compare(a.Name+"\x00"+a.Host, b.Name+"\x00"+b.Host) })
	return out
}
