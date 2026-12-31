package daemon

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
)

var _ control.Connector = (*Daemon)(nil)

// Connectors is the user setting up the services their agents use, and which
// agent may do what with them. They're this machine's, and its agents'.
func (d *Daemon) Connectors(ctx context.Context, p control.ConnectorsParams) (a control.ConnectorsAnswer, err error) {
	set := d.Broker.Connectors()
	switch p.Action {
	case control.ConnectorsList:
		a.Connectors, err = set.List()
	case control.ConnectorsKey:
		err = set.SetKey(p.Name, p.Key)
	case control.ConnectorsSignIn:
		a.URL, err = set.SignIn(p.Name, p.ClientID, p.ClientSecret)
	case control.ConnectorsSignOut:
		err = set.SignOut(p.Name)
	case control.ConnectorsAccess:
		if !d.Broker.HasAgent(p.Agent) {
			return a, fmt.Errorf("there's no agent %s on this computer", p.Agent)
		}
		err = set.SetAccess(p.Name, p.Agent, p.Access)
	case control.ConnectorsReview:
		if p.Source != "" {
			a.Script, a.Replaces, err = set.Review(p.Source)
			break
		}
		var src string
		if a.Script, src, a.Replaces, err = set.ReviewPlugin(ctx, p.Name); err == nil {
			a.Text = &connectors.Script{Source: src}
		}
	case control.ConnectorsPlugins:
		x := set.Plugins(ctx, p.Now)
		a.Plugins = &x
	case control.ConnectorsAdd:
		a.Script, err = set.Add(p.Source)
	case control.ConnectorsRemove:
		err = set.Remove(p.Name)
	case control.ConnectorsNew:
		err = set.New(p.Name)
	case control.ConnectorsText:
		a.Text, err = set.Script(p.Name)
	case control.ConnectorsSave:
		a.Text, err = set.Save(p.Name, p.Source)
	case control.ConnectorsCheck:
		a.Script, a.Signed, a.Problem = set.Check(p.Name, p.Source)
	case control.ConnectorsTry:
		a.Tried = set.Try(ctx, p.Name, p.Source, p.Tool, p.Input)
	default:
		err = fmt.Errorf("unknown connectors action %q", p.Action)
	}
	return a, err
}
