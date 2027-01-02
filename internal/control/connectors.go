package control

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/guptap504/agentyard/internal/connectors"
)

// MethodConnectors is plugins, and the connectors the user made of them: the services the user connected, for a UI:
// ConnectorsParams → ConnectorsAnswer (a Connector daemon only). They're the
// user's alone to change: no agent, and no other machine, has a call for it.
const MethodConnectors = "connectors"

// Connectors actions.
const (
	ConnectorsList    = "list"     // Connectors, and the plugins here: Installed
	ConnectorsKey     = "key"      // Key is the user's for ID
	ConnectorsSignIn  = "sign_in"  // with the app ClientID, ClientSecret ("": the last one): URL is for the user's browser
	ConnectorsSignOut = "sign_out" // or stop a sign-in under way
	ConnectorsAccess  = "access"   // Agent may do Access with ID
	ConnectorsReview  = "review"   // what the script Source declares, or the plugin Name, whose Text it gives: Script, and Replaces
	ConnectorsServer  = "server"   // as review, of a plugin written for the MCP server at URL; How "key": the user has a key for it
	ConnectorsLook    = "look"     // ask the MCP server of ID for its tools again
	ConnectorsAdd     = "add"      // add it, or replace the one of its name, and with Called make a connector of it: ID
	ConnectorsMake    = "make"     // make one named Called of the plugin Name: ID
	ConnectorsRename  = "rename"   // ID is named Called
	ConnectorsRemove  = "remove"   // ID, with its sign-in
	ConnectorsDrop    = "drop"     // the plugin Name, with every connector of it
	ConnectorsTalk    = "talk"     // Talk is how the user writes to agents with ID
	ConnectorsPair    = "pair"     // URL is for the user to open in the chat's app, and Code for them to write there as How says: who does is the one ID listens to
	ConnectorsUnpair  = "unpair"   // ID listens to nobody
	ConnectorsPlugins = "plugins"  // what others share: Plugins, looked for again with Now
	ConnectorsFrom    = "from"     // they come from the repository Repo too
	ConnectorsNotFrom = "not_from" // or not any more

	ConnectorsNew   = "new"   // write a plugin named Name, to start from, and a connector of it
	ConnectorsText  = "text"  // the Text of Name
	ConnectorsSave  = "save"  // write Source as Name's; Text is what it is then
	ConnectorsCheck = "check" // what Source declares as Name: Script, and whether ID is Signed in for it, or Problem
	ConnectorsTry   = "try"   // run Tool of Source with Input and the sign-in of ID, for real: Tried
)

// ConnectorsParams is one connectors call.
type ConnectorsParams struct {
	Action       string            `json:"action"`
	Name         string            `json:"name,omitempty"`   // a plugin's
	ID           string            `json:"id,omitempty"`     // a connector's
	Called       string            `json:"called,omitempty"` // what the user calls a connector
	Key          string            `json:"key,omitempty"`
	Second       string            `json:"second,omitempty"` // the key that a chat needs besides
	ClientID     string            `json:"client_id,omitempty"`
	ClientSecret string            `json:"client_secret,omitempty"`
	Agent        string            `json:"agent,omitempty"`
	Access       connectors.Access `json:"access,omitempty"`
	Source       string            `json:"source,omitempty"`
	Tool         string            `json:"tool,omitempty"`
	Input        json.RawMessage   `json:"input,omitempty"`
	Now          bool              `json:"now,omitempty"`
	URL          string            `json:"url,omitempty"` // an MCP server's
	Repo         string            `json:"repo,omitempty"`
	How          string            `json:"how,omitempty"`
	Talk         *connectors.Talk  `json:"talk,omitempty"`
}

// ConnectorsAnswer is its answer.
type ConnectorsAnswer struct {
	Connectors []connectors.Info      `json:"connectors,omitempty"`
	Installed  []connectors.Installed `json:"installed,omitempty"`
	ID         string                 `json:"id,omitempty"`
	URL        string                 `json:"url,omitempty"`
	Code       string                 `json:"code,omitempty"`
	How        string                 `json:"how,omitempty"`
	Script     *connectors.Connector  `json:"script,omitempty"`
	Replaces   bool                   `json:"replaces,omitempty"`
	Text       *connectors.Script     `json:"text,omitempty"`
	Signed     bool                   `json:"signed,omitempty"`
	Problem    *connectors.Problem    `json:"problem,omitempty"`
	Tried      *connectors.Tried      `json:"tried,omitempty"`
	Plugins    *connectors.Plugins    `json:"plugins,omitempty"`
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
