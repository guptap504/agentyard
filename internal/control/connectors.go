package control

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/guptap504/agentyard/internal/connectors"
)

// MethodConnectors is the services the user connected, for a UI:
// ConnectorsParams → ConnectorsAnswer (a Connector daemon only). They're the
// user's alone to change: no agent, and no other machine, has a call for it.
const MethodConnectors = "connectors"

// Connectors actions.
const (
	ConnectorsList    = "list"
	ConnectorsKey     = "key"      // Key is the user's for Name
	ConnectorsSignIn  = "sign_in"  // with the app ClientID, ClientSecret ("": the last one): URL is for the user's browser
	ConnectorsSignOut = "sign_out" // or stop a sign-in under way
	ConnectorsAccess  = "access"   // Agent may do Access with Name
	ConnectorsReview  = "review"   // what the script Source declares, or the plugin Name, whose Text it gives: Script, and Replaces
	ConnectorsAdd     = "add"      // add it
	ConnectorsRemove  = "remove"   // with its sign-in
	ConnectorsPlugins = "plugins"  // what others share: Plugins, looked for again with Now

	ConnectorsNew   = "new"   // make one named Name, to start from
	ConnectorsText  = "text"  // the Text of Name
	ConnectorsSave  = "save"  // write Source as Name's; Text is what it is then
	ConnectorsCheck = "check" // what Source declares as Name: Script and Signed, or Problem
	ConnectorsTry   = "try"   // run Tool of Source with Input, for real: Tried
)

// ConnectorsParams is one connectors call.
type ConnectorsParams struct {
	Action       string            `json:"action"`
	Name         string            `json:"name,omitempty"`
	Key          string            `json:"key,omitempty"`
	ClientID     string            `json:"client_id,omitempty"`
	ClientSecret string            `json:"client_secret,omitempty"`
	Agent        string            `json:"agent,omitempty"`
	Access       connectors.Access `json:"access,omitempty"`
	Source       string            `json:"source,omitempty"`
	Tool         string            `json:"tool,omitempty"`
	Input        json.RawMessage   `json:"input,omitempty"`
	Now          bool              `json:"now,omitempty"`
}

// ConnectorsAnswer is its answer.
type ConnectorsAnswer struct {
	Connectors []connectors.Info     `json:"connectors,omitempty"`
	URL        string                `json:"url,omitempty"`
	Script     *connectors.Connector `json:"script,omitempty"`
	Replaces   bool                  `json:"replaces,omitempty"`
	Text       *connectors.Script    `json:"text,omitempty"`
	Signed     bool                  `json:"signed,omitempty"`
	Problem    *connectors.Problem   `json:"problem,omitempty"`
	Tried      *connectors.Tried     `json:"tried,omitempty"`
	Plugins    *connectors.Plugins   `json:"plugins,omitempty"`
}

// Connector is a daemon that has connectors.
type Connector interface {
	Connectors(ctx context.Context, p ConnectorsParams) (ConnectorsAnswer, error)
}

func handleConnectors(ctx context.Context, d Daemon, decode func(any) error) (any, error) {
	r, ok := d.(Connector)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", MethodConnectors)
	}
	var p ConnectorsParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return r.Connectors(ctx, p)
}

// Connectors runs a connectors call.
func (c *Client) Connectors(ctx context.Context, p ConnectorsParams) (ConnectorsAnswer, error) {
	var r ConnectorsAnswer
	err := c.call(ctx, MethodConnectors, p, &r)
	return r, err
}
