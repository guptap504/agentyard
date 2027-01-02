package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/chat"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
)

var _ control.Connector = (*Daemon)(nil)

// Connectors is the user setting up the services that a machine's agents use,
// and which agent may do what with them: this machine's, or those of one that
// it dials, which does it itself.
func (d *Daemon) Connectors(ctx context.Context, p control.ConnectorsParams) (a control.ConnectorsAnswer, err error) {
	if p.Action == control.ConnectorsEverywhere {
		return a, d.connectorsEverywhere(ctx, p)
	}
	if p.Action == control.ConnectorsMove {
		a.ID, err = d.moveConnector(ctx, p)
		return a, err
	}
	if p.Host != "" && p.Host != d.Broker.Mesh().SelfName() {
		return d.connectorsOn(ctx, p.Host, p)
	}
	switch p.Action { // a chat may be another by this: its key, its name, whether it's there
	case control.ConnectorsKey, control.ConnectorsSignOut, control.ConnectorsTalk, control.ConnectorsRename, control.ConnectorsRemove, control.ConnectorsDrop, control.ConnectorsAdd, control.ConnectorsSave:
		defer func() {
			if c := d.chats.Load(); c != nil && err == nil {
				c.Changed()
			}
		}()
	}
	set := d.Broker.Connectors()
	switch p.Action {
	case control.ConnectorsList:
		if a.Connectors, err = set.List(); err == nil {
			if c := d.chats.Load(); c != nil {
				c.Tell(a.Connectors)
			}
			a.Installed, err = set.Installed()
		}
	case control.ConnectorsKey:
		if err = set.SetKey(p.ID, p.Key, p.Second); err == nil {
			_ = set.Refresh(ctx, p.ID) // its Trouble says how it went
		}
	case control.ConnectorsSignIn:
		if p.Back != "" {
			a.URL, err = set.SignInFrom(p.ID, p.ClientID, p.ClientSecret, p.Back)
			break
		}
		a.URL, err = set.SignIn(p.ID, p.ClientID, p.ClientSecret)
	case control.ConnectorsBack:
		var q url.Values
		if q, err = url.ParseQuery(p.Query); err == nil {
			a.Called, err = set.Back(p.ID, q)
		}
	case control.ConnectorsSignOut:
		err = set.SignOut(p.ID)
	case control.ConnectorsAccess:
		if !d.Broker.HasAgent(p.Agent) && !(p.Linked && strings.Contains(p.Agent, "@")) {
			if _, _, far := d.remoteAgent(p.Agent); !far || config.MainOf(p.Agent) != p.Agent {
				return a, fmt.Errorf("there's no agent %s", p.Agent)
			}
		}
		err = set.SetAccess(p.ID, p.Agent, p.Access)
	case control.ConnectorsPack, control.ConnectorsTake, control.ConnectorsGave:
		if !p.Linked {
			return a, fmt.Errorf("%s is for a computer that dials this one", p.Action)
		}
		return d.movedHere(ctx, p)
	case control.ConnectorsKeep:
		err = set.KeepFar(p.Hosts, p.Agents)
	case control.ConnectorsReview:
		if p.Source != "" {
			a.Script, a.Replaces, err = set.Review(p.Source)
			break
		}
		var src string
		if a.Script, src, a.Replaces, err = set.ReviewPlugin(ctx, p.Name); err == nil {
			a.Text = &connectors.Script{Source: src}
		}
	case control.ConnectorsServer:
		var src string
		if src, err = set.Server(ctx, p.URL, p.How); err == nil {
			a.Text = &connectors.Script{Source: src}
			a.Script, a.Replaces, err = set.Review(src)
		}
	case control.ConnectorsLook:
		err = set.Refresh(ctx, p.ID)
	case control.ConnectorsTalk:
		if p.Talk == nil {
			return a, errors.New("it says nothing to set")
		}
		for _, agent := range p.Talk.Agents {
			if host, _, far := d.remoteAgent(agent); !d.Broker.HasAgent(agent) && (!far || d.Broker.Mesh().Host(host) == nil) {
				return a, fmt.Errorf("there's no agent %s", agent)
			}
		}
		if h := p.Talk.Standby; h != "" {
			if x := d.Broker.Mesh().Host(h); x == nil || x.URL == "" {
				return a, fmt.Errorf("%s is no machine this computer connects to", h)
			}
		}
		err = set.SetTalk(p.ID, *p.Talk)
	case control.ConnectorsPair, control.ConnectorsUnpair:
		c := d.chats.Load()
		switch {
		case c == nil:
			err = errors.New("agentyard is starting: try again in a moment")
		case p.Action == control.ConnectorsPair:
			var in chat.Invite
			in, err = c.Pair(ctx, p.ID)
			a.URL, a.Code, a.How = in.Link, in.Code, in.How
		default:
			err = c.Unpair(p.ID)
		}
	case control.ConnectorsPlugins:
		x := set.Plugins(ctx, p.Now)
		a.Plugins = &x
	case control.ConnectorsFrom:
		err = set.AddRepo(ctx, p.Repo)
	case control.ConnectorsNotFrom:
		err = set.DropRepo(p.Repo)
	case control.ConnectorsAdd:
		if a.Script, a.ID, err = set.Add(p.Source, p.Called); err == nil {
			set.RefreshAll(ctx, a.Script.Name)
		}
	case control.ConnectorsMake:
		if a.ID, err = set.Make(p.Name, p.Called); err == nil {
			_ = set.Refresh(ctx, a.ID)
		}
	case control.ConnectorsRename:
		err = set.Rename(p.ID, p.Called)
	case control.ConnectorsRemove:
		err = set.Remove(p.ID)
	case control.ConnectorsDrop:
		err = set.RemovePlugin(p.Name)
	case control.ConnectorsNew:
		err = set.New(p.Name)
	case control.ConnectorsText:
		a.Text, err = set.Script(p.Name)
	case control.ConnectorsSave:
		if a.Text, err = set.Save(p.Name, p.Source); err == nil {
			set.RefreshAll(ctx, p.Name)
		}
	case control.ConnectorsCheck:
		a.Script, a.Signed, a.Problem = set.Check(p.Name, p.ID, p.Source)
	case control.ConnectorsTry:
		a.Tried = set.Try(ctx, p.Name, p.ID, p.Source, p.Tool, p.Input)
	default:
		err = fmt.Errorf("unknown connectors action %q", p.Action)
	}
	return a, err
}

// connectorsOn has the daemon on host do it. Agents are named there as they are
// from there, and here as they are from here.
func (d *Daemon) connectorsOn(ctx context.Context, host string, p control.ConnectorsParams) (a control.ConnectorsAnswer, err error) {
	self := d.Broker.Mesh().SelfName()
	p.Host = ""
	if p.Agent != "" {
		p.Agent = seenFrom(p.Agent, self, host)
	}
	if p.Talk != nil {
		t := *p.Talk
		t.Agents = allSeenFrom(t.Agents, self, host)
		p.Talk = &t
	}
	if p.Action == control.ConnectorsSignIn {
		return d.signInOn(ctx, host, p)
	}
	ctx, cancel := context.WithTimeout(ctx, farFor)
	defer cancel()
	if err := d.control(ctx, host, control.MethodConnectors, p, &a); err != nil {
		return a, tooOld(host, err)
	}
	for i := range a.Connectors {
		x := &a.Connectors[i]
		if x.Access != nil {
			access := map[string]connectors.Access{}
			for agent, may := range x.Access {
				access[seenFrom(agent, host, self)] = may
			}
			x.Access = access
		}
		if x.Talk != nil {
			t := *x.Talk
			t.Agents = allSeenFrom(t.Agents, host, self)
			x.Talk = &t
		}
	}
	return a, nil
}

// moveConnector has an account live on another machine. It's there before it's
// gone here, so that whatever goes wrong leaves it on one of them.
func (d *Daemon) moveConnector(ctx context.Context, p control.ConnectorsParams) (string, error) {
	self := d.Broker.Mesh().SelfName()
	from, to := cmp.Or(p.Host, self), cmp.Or(p.To, self)
	if from == to {
		return "", fmt.Errorf("it's on %s already", to)
	}
	on := func(host string, q control.ConnectorsParams) (control.ConnectorsAnswer, error) {
		if host == self {
			q.Linked = true
			return d.movedHere(ctx, q)
		}
		ctx, cancel := context.WithTimeout(ctx, farFor)
		defer cancel()
		var a control.ConnectorsAnswer
		err := d.control(ctx, host, control.MethodConnectors, q, &a)
		return a, tooOld(host, err)
	}
	a, err := on(from, control.ConnectorsParams{Action: control.ConnectorsPack, ID: p.ID})
	if err != nil {
		return "", err
	}
	if a.Moved == nil {
		return "", fmt.Errorf("%s didn't give it", from)
	}
	there := *a.Moved
	there.Access = map[string]connectors.Access{}
	for agent, may := range a.Moved.Access {
		there.Access[seenFrom(seenFrom(agent, from, self), self, to)] = may
	}
	if a.Moved.Talk != nil {
		t := *a.Moved.Talk
		t.Standby = ""
		// A chat is with agents of its own machine, and of those that dials.
		t.Agents = slices.DeleteFunc(allSeenFrom(allSeenFrom(t.Agents, from, self), self, to), func(agent string) bool {
			return to != self && strings.Contains(agent, "@")
		})
		there.Talk = &t
	}
	b, err := on(to, control.ConnectorsParams{Action: control.ConnectorsTake, Moved: &there})
	if err != nil {
		return "", err
	}
	if _, err := on(from, control.ConnectorsParams{Action: control.ConnectorsGave, ID: p.ID, Moved: &connectors.Moved{SignIn: a.Moved.SignIn}}); err != nil {
		if _, e := d.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsRemove, Host: to, ID: b.ID}); e != nil {
			return "", fmt.Errorf("it's on both machines now: remove it on one. %w", err)
		}
		return "", err
	}
	_, _ = d.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsLook, Host: to, ID: b.ID}) // its Trouble says how it went
	return b.ID, nil
}

// movedHere is this machine's part in a move.
func (d *Daemon) movedHere(ctx context.Context, p control.ConnectorsParams) (a control.ConnectorsAnswer, err error) {
	set := d.Broker.Connectors()
	switch {
	case p.Action == control.ConnectorsPack:
		var m connectors.Moved
		if m, err = set.Pack(p.ID); err == nil {
			a.Moved = &m
		}
		return a, err
	case p.Moved == nil:
		return a, errors.New("it says nothing to move")
	case p.Action == control.ConnectorsTake:
		a.ID, err = set.Unpack(*p.Moved)
	default:
		err = set.Gave(p.ID, p.Moved.SignIn)
	}
	if c := d.chats.Load(); c != nil && err == nil {
		c.Changed()
	}
	return a, err
}

// signInOn is the user signing in to a connector of host's, with the browser
// of this computer: it comes back here, and host is told with what.
func (d *Daemon) signInOn(ctx context.Context, host string, p control.ConnectorsParams) (a control.ConnectorsAnswer, err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return a, err
	}
	p.Back = "http://" + ln.Addr().String()
	ask, cancel := context.WithTimeout(ctx, farFor)
	defer cancel()
	if err := d.control(ask, host, control.MethodConnectors, p, &a); err != nil {
		ln.Close()
		return a, tooOld(host, err)
	}
	go func() {
		ctx, cancel := context.WithTimeout(d.ctx, connectors.SignInFor)
		defer cancel()
		connectors.Receive(ctx, ln, func(q url.Values) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, farFor)
			defer cancel()
			var a control.ConnectorsAnswer
			err := d.control(ctx, host, control.MethodConnectors, control.ConnectorsParams{Action: control.ConnectorsBack, ID: p.ID, Query: q.Encode()}, &a)
			return a.Called, err
		})
	}()
	return a, nil
}

// seenFrom is what agent, as it's named on the machine at, is called on other.
func seenFrom(agent, at, other string) string {
	a, err := config.ParseAddress(agent)
	if err != nil || at == other {
		return agent
	}
	switch a.Host {
	case "":
		a.Host = at
	case other:
		a.Host = ""
	}
	return a.String()
}

func allSeenFrom(agents []string, at, other string) []string {
	out := make([]string, len(agents))
	for i, a := range agents {
		out[i] = seenFrom(a, at, other)
	}
	return out
}

// connectorsEverywhere has this machine and those it dials have a plugin as one
// of them does, or get them from a repository too. Its error is of all that
// couldn't.
func (d *Daemon) connectorsEverywhere(ctx context.Context, p control.ConnectorsParams) error {
	if p.Repo != "" {
		return d.everywhere("-", func(host string) error {
			_, err := d.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsFrom, Host: host, Repo: p.Repo})
			return unlessThere(err)
		})
	}
	a, err := d.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsText, Host: p.Host, Name: p.Name})
	if err != nil {
		return err
	}
	if a.Text == nil {
		return fmt.Errorf("there's no connector %s there", p.Name)
	}
	return d.everywhere(p.Host, func(host string) error {
		// If it's the shared one there, it's known as that, and is told of a
		// newer one.
		_, _ = d.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsReview, Host: host, Name: p.Name})
		_, err := d.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsAdd, Host: host, Source: a.Text.Source})
		return err
	})
}
