package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/wire"
)

// An account is used where it lives (connectors.Answer). The machine asked is
// one this one is linked with, either way round; or one further on, which the
// computer that dials both asks: two servers aren't linked with each other.

// listWait is how long a machine may take to say what an agent has there.
const listWait = 15 * time.Second

// farAccounts is broker.Config.Far.
func (d *Daemon) farAccounts(ctx context.Context, c connectors.FarCall) (a connectors.FarAnswer, err error) {
	mgr := d.links.Load()
	if mgr == nil {
		if c.What == connectors.FarList {
			return a, nil
		}
		return a, fmt.Errorf("%s isn't linked to this machine", c.On)
	}
	if c.What == connectors.FarList && c.On == "" {
		return d.askAll(ctx, mgr, c, "", true), nil
	}
	// Itself, or the computers that dial this one, which may know it.
	on := c.On
	hops := []string{}
	for _, l := range mgr.Status() {
		switch {
		case !l.Up:
		case l.Host == on:
			hops = append([]string{on}, hops...)
		case l.Direction == "accepted":
			hops = append(hops, l.Host)
		}
	}
	for _, host := range hops {
		c.On = on
		if host == on {
			c.On = ""
		}
		a, err = mgr.Account(ctx, host, c)
		if we, ok := errors.AsType[*wire.Error](err); ok && we.Code == link.CodeUnknownHost {
			continue
		}
		return a, accountErr(host, err)
	}
	return a, fmt.Errorf("you have no connector %q: %s isn't linked now, or isn't a machine of the user's. connector_list shows those you can use", c.Call.Connector+"@"+on, on)
}

func accountErr(host string, err error) error {
	we, ok := errors.AsType[*wire.Error](err)
	switch {
	case err == nil:
		return nil
	case ok && we.Code == wire.CodeMethodNotFound:
		return fmt.Errorf("agentyard on %s is older than this one: the user can update it, on its page", host)
	case ok:
		return errors.New(we.Message)
	case errors.Is(err, link.ErrAway):
		return fmt.Errorf("%s isn't linked now", host)
	}
	return fmt.Errorf("the link to %s went down before it answered, so it may have done this or not", host)
}

// askAll asks every machine but one what an agent has there: those this one
// dials, and with up the computers that dial it, and what's behind them.
func (d *Daemon) askAll(ctx context.Context, mgr *link.Manager, c connectors.FarCall, but string, up bool) (all connectors.FarAnswer) {
	ctx, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	answered := map[string]bool{}
	var behind []connectors.Usable
	for _, l := range mgr.Status() {
		down := l.Direction == "accepted"
		switch {
		case l.Host == but || down && !up:
			continue
		case !l.Up:
			if l.Dials {
				all.Away = append(all.Away, l.Host)
			}
			continue
		}
		wg.Go(func() {
			a, err := mgr.Account(ctx, l.Host, c)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if we, ok := errors.AsType[*wire.Error](err); !ok || we.Code != wire.CodeMethodNotFound { // an older one has nothing for it
					all.Away = append(all.Away, l.Host)
				}
				return
			}
			answered[l.Host] = true
			for _, u := range a.Has {
				if u.On == "" {
					u.On = l.Host
					all.Has = append(all.Has, u)
				} else {
					behind = append(behind, u)
				}
			}
			all.Away = append(all.Away, a.Away...)
		})
	}
	wg.Wait()
	for _, u := range behind { // the same by two ways is one
		if !answered[u.On] && !slices.ContainsFunc(all.Has, func(h connectors.Usable) bool { return h.On == u.On && h.Connector == u.Connector }) {
			all.Has = append(all.Has, u)
		}
	}
	slices.SortFunc(all.Has, func(a, b connectors.Usable) int {
		return strings.Compare(a.On+"\x00"+a.Connector, b.On+"\x00"+b.Connector)
	})
	all.Away = slices.DeleteFunc(all.Away, func(h string) bool { return answered[h] })
	slices.Sort(all.Away)
	all.Away = slices.Compact(all.Away)
	return all
}

// Account answers host for one of its agents. The user's computer may ask for
// an agent of another of their machines, and passes on what one asks of it.
func (l *linkLocal) Account(ctx context.Context, host string, owner bool, c connectors.FarCall) (a connectors.FarAnswer, err error) {
	at, err := config.ParseAddress(c.Agent)
	if err != nil {
		return a, fmt.Errorf("%q is no agent", c.Agent)
	}
	self := l.d.Broker.Mesh().SelfName()
	switch {
	case at.Host == "":
		at.Host = host
	case !owner, at.Host == self:
		return a, link.Refused("%s asks for its own agents only, and %s isn't", host, c.Agent)
	}
	c.Agent = config.MainOf(at.String())
	if owner || c.On == self {
		c.On = ""
	}
	mgr := l.d.links.Load()
	if c.On != "" {
		if h := l.d.Broker.Mesh().Host(c.On); mgr == nil || h == nil || !h.Dials() || c.On == host {
			return a, &wire.Error{Code: link.CodeUnknownHost, Message: "there's no machine " + c.On}
		}
		on := c.On
		c.On = ""
		a, err = mgr.Account(ctx, on, c)
		return a, accountErr(on, err)
	}
	if a, err = l.d.Broker.AnswerFar(ctx, c.Agent, c); err == nil && c.What == connectors.FarList && !owner && mgr != nil {
		more := l.d.askAll(ctx, mgr, c, host, false)
		a.Has, a.Away = append(a.Has, more.Has...), more.Away
	}
	return a, err
}

// tellAgents has this machine, and those it dials, take away what agents that
// are gone could do with accounts there: another of such a name starts at
// nothing. It speaks for its own agents, and for those of machines that it's
// linked with, which said what they have.
func (d *Daemon) tellAgents() {
	mgr := d.links.Load()
	if mgr == nil {
		return
	}
	d.tellingAgents.Lock() // the newest list is the last
	defer d.tellingAgents.Unlock()
	m := d.Broker.Mesh()
	k := control.ConnectorsParams{Action: control.ConnectorsKeep, Hosts: []string{m.SelfName()}}
	for _, n := range m.NamesOn("") {
		k.Agents = append(k.Agents, n+"@"+m.SelfName())
	}
	links := mgr.Status()
	for _, l := range links {
		v, ok := d.saidAgents.Load(l.Host)
		if !ok || !l.Up || l.Direction != "dialed" || !v.(hostAgents).all {
			continue
		}
		k.Hosts = append(k.Hosts, l.Host)
		for _, n := range v.(hostAgents).names {
			k.Agents = append(k.Agents, n+"@"+l.Host)
		}
	}
	if err := d.Broker.Connectors().KeepFar(k.Hosts, k.Agents); err != nil {
		d.log.Warn("what agents that are gone could do with accounts stays", "error", err.Error())
	}
	for _, l := range links {
		if l.Up && l.Direction == "dialed" {
			raw, _ := json.Marshal(k)
			ctx, cancel := context.WithTimeout(d.ctx, listWait)
			if _, err := mgr.Control(ctx, l.Host, link.ControlParams{Method: control.MethodConnectors, Params: raw}); err != nil {
				d.log.Debug("links: "+l.Host+" wasn't told which agents there are", "error", err.Error())
			}
			cancel()
		}
	}
}
