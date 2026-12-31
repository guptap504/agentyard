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
		if a.Connectors, err = set.List(); err == nil {
			a.Installed, err = set.Installed()
		}
	case control.ConnectorsKey:
		if err = set.SetKey(p.ID, p.Key); err == nil {
			_ = set.Refresh(ctx, p.ID) // its Trouble says how it went
		}
	case control.ConnectorsSignIn:
		a.URL, err = set.SignIn(p.ID, p.ClientID, p.ClientSecret)
	case control.ConnectorsSignOut:
		err = set.SignOut(p.ID)
	case control.ConnectorsAccess:
		if !d.Broker.HasAgent(p.Agent) {
			return a, fmt.Errorf("there's no agent %s on this computer", p.Agent)
		}
		err = set.SetAccess(p.ID, p.Agent, p.Access)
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
	case control.ConnectorsPlugins:
		x := set.Plugins(ctx, p.Now)
		a.Plugins = &x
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
