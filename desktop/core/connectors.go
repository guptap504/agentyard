package core

// The services the user connected for their agents. Each machine has its own:
// host is "" for this computer.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/crash"
)

// Connector is one, with its sign-in's state and who may use it.
type Connector = connectors.Info

// ConnectorPlugin is a script that connectors are made of, on this computer.
type ConnectorPlugin = connectors.Installed

// Connectors are the user's, and the plugins they're made of.
type Connectors struct {
	All     []Connector
	Plugins []ConnectorPlugin
}

// ConnectorScript is what a script the user might add declares.
type ConnectorScript struct {
	connectors.Connector
	Source   string
	Replaces bool // one that's here, of the same name
}

// Connectors lists them.
func (c *Core) Connectors(host string) (Connectors, error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsList, Host: host})
	return Connectors{All: a.Connectors, Plugins: a.Installed}, err
}

func (c *Core) connector(p control.ConnectorsParams) error {
	_, err := c.b.Connectors(c.ctx, p)
	return err
}

// SetConnectorKey keeps the user's key for one, and the second one that its
// chat may need ("": none).
func (c *Core) SetConnectorKey(host, id, key, second string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsKey, Host: host, ID: id, Key: key, Second: second})
}

// SignInConnector signs in to one in the user's browser, with their app
// there (client "": the one of the last time), and returns once that's over.
func (c *Core) SignInConnector(host, id, client, secret string) error {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsSignIn, Host: host, ID: id, ClientID: client, ClientSecret: secret})
	if err != nil {
		return err
	}
	if err := c.OpenURL(a.URL); err != nil {
		return err
	}
	for {
		select {
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-time.After(time.Second):
		}
		l, err := c.Connectors(host)
		if err != nil {
			return err
		}
		all := l.All
		i := slices.IndexFunc(all, func(x Connector) bool { return x.ID == id })
		switch {
		case i < 0 || !all[i].Signing && all[i].Error == "":
			return nil // it's done, or the user stopped it
		case !all[i].Signing:
			return errors.New(all[i].Error)
		}
	}
}

// SignOutConnector forgets a sign-in, or stops one under way.
func (c *Core) SignOutConnector(host, id string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsSignOut, Host: host, ID: id})
}

// Talk is how the user writes to their agents with a connector of a chat.
type Talk = connectors.Talk

// SetTalk sets it up, but for who it listens to.
func (c *Core) SetTalk(host, id string, t Talk) error {
	t.User = nil // only pairing says who
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsTalk, Host: host, ID: id, Talk: &t})
}

// Invite is how the user connects their account of a chat: they open URL, and
// where there's a Code, write it there as How says.
type Invite struct{ URL, Code, How string }

// PairTalk opens the chat's app, where what the user does makes their account
// the one it listens to, and returns once that's done. asked gets how, also
// for another device.
func (c *Core) PairTalk(host, id string, asked func(Invite)) error {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsPair, Host: host, ID: id})
	if err != nil {
		return err
	}
	asked(Invite{a.URL, a.Code, a.How})
	if a.URL != "" {
		_ = c.OpenURL(a.URL) // it may have to be opened elsewhere anyway
	}
	began, waited := time.Now(), false
	for {
		select {
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-time.After(time.Second):
		}
		l, err := c.Connectors(host)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(l.All, func(x Connector) bool { return x.ID == id })
		if i < 0 || l.All[i].Talk == nil || l.All[i].Talk.User != nil {
			return nil
		}
		t := l.All[i].Talk
		switch {
		case t.Trouble != "":
			return errors.New(t.Trouble)
		case t.Link != "" || t.Code != "":
			waited = true
		case waited && time.Since(began) < 9*time.Minute:
			return nil // the user stopped it
		case waited, time.Since(began) > time.Minute:
			return errors.New("nobody connected there in time: try again")
		}
	}
}

// UnpairTalk has it listen to nobody, or stops PairTalk.
func (c *Core) UnpairTalk(host, id string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsUnpair, Host: host, ID: id})
}

// LetUse is what an agent may do with a connector: "" nothing, "read", "ask"
// or "write".
func (c *Core) LetUse(host, id, agent, access string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsAccess, Host: host, ID: id, Agent: agent, Access: connectors.Access(access)})
}

// LetAll is LetUse of several agents.
func (c *Core) LetAll(host, id string, access map[string]connectors.Access) error {
	for _, agent := range slices.Sorted(maps.Keys(access)) {
		if err := c.LetUse(host, id, agent, string(access[agent])); err != nil {
			return err
		}
	}
	return nil
}

// Plugins are the connectors people share.
type (
	Plugins = connectors.Plugins
	Plugin  = connectors.Plugin
)

// Plugins lists them. now looks for newer ones even if that was just done.
func (c *Core) Plugins(host string, now bool) (Plugins, error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsPlugins, Host: host, Now: now})
	if err == nil && a.Plugins == nil {
		err = errors.New("the daemon didn't list the plugins")
	}
	if err != nil {
		return Plugins{}, err
	}
	return *a.Plugins, nil
}

// AddPluginRepo has plugins come from the repository at too, or agentyard's own
// again, and DropPluginRepo not any more.
func (c *Core) AddPluginRepo(host, at string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsFrom, Host: host, Repo: at})
}

func (c *Core) DropPluginRepo(host, at string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsNotFrom, Host: host, Repo: at})
}

// PluginEverywhere has all the machines have a plugin as host does now, and
// PluginRepoEverywhere get them from a repository too. Each is on its own again
// from then on.
func (c *Core) PluginEverywhere(host, name string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsEverywhere, Host: host, Name: name})
}

func (c *Core) PluginRepoEverywhere(at string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsEverywhere, Repo: at})
}

// ReadPlugin is ReadConnector of a plugin.
func (c *Core) ReadPlugin(host, name string) (*ConnectorScript, error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsReview, Host: host, Name: name})
	if err != nil {
		return nil, err
	}
	if a.Script == nil || a.Text == nil {
		return nil, errors.New("the daemon didn't say what's in it")
	}
	return &ConnectorScript{Connector: *a.Script, Source: a.Text.Source, Replaces: a.Replaces}, nil
}

// RestorePlugin makes a changed one what it came from again, as that is now.
func (c *Core) RestorePlugin(host, name string) error {
	x, err := c.ReadPlugin(host, name)
	if err != nil {
		return err
	}
	_, err = c.AddPlugin(host, x.Source, "")
	return err
}

// ReadConnector reads a script, for the user to see what it would do.
func (c *Core) ReadConnector(host, path string) (*ConnectorScript, error) {
	b, err := readSmall(path)
	if err != nil {
		return nil, err
	}
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsReview, Host: host, Source: string(b)})
	if err != nil {
		return nil, err
	}
	if a.Script == nil {
		return nil, errors.New("the daemon didn't say what's in it")
	}
	return &ConnectorScript{Connector: *a.Script, Source: string(b), Replaces: a.Replaces}, nil
}

// ReadServer is ReadConnector of a plugin that's written for the MCP server at
// url. how is how the user signs in there: "key", or "" to find out.
func (c *Core) ReadServer(host, url, how string) (*ConnectorScript, error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsServer, Host: host, URL: url, How: how})
	if err != nil {
		return nil, err
	}
	if a.Script == nil || a.Text == nil {
		return nil, errors.New("the daemon didn't say what's at that address")
	}
	return &ConnectorScript{Connector: *a.Script, Source: a.Text.Source, Replaces: a.Replaces}, nil
}

// LookAgain asks an MCP server which tools it has now.
func (c *Core) LookAgain(host, id string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsLook, Host: host, ID: id})
}

// AddPlugin adds one that was read, or replaces the one of its name. With a
// name for it, it makes a connector of it too, whose ID it gives.
func (c *Core) AddPlugin(host, source, called string) (id string, err error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsAdd, Host: host, Source: source, Called: called})
	return a.ID, err
}

// MakeConnector makes another of a plugin that's here, and gives its ID.
func (c *Core) MakeConnector(host, plugin, called string) (id string, err error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsMake, Host: host, Name: plugin, Called: called})
	return a.ID, err
}

// RenameConnector gives one another name; all else of it stays.
func (c *Core) RenameConnector(host, id, called string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsRename, Host: host, ID: id, Called: called})
}

// MoveConnector has one of host's live on to from now on, with its sign-in and
// its agents, and gives its ID there.
func (c *Core) MoveConnector(host, id, to string) (string, error) {
	ctx, cancel := c.call(3 * time.Minute)
	defer cancel()
	a, err := c.b.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsMove, Host: host, ID: id, To: to})
	return a.ID, err
}

// Writing one: its text, what's wrong with it, and how a tool of it did.
type (
	ConnectorText    = connectors.Script
	ConnectorProblem = connectors.Problem
	ConnectorTried   = connectors.Tried
	ConnectorRequest = connectors.Request
)

// NewPlugin writes one to start from, with a connector of it.
func (c *Core) NewPlugin(host, name string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsNew, Host: host, Name: name})
}

// ConnectorText is one's text as it's now.
func (c *Core) ConnectorText(host, name string) (ConnectorText, error) {
	return c.connectorText(control.ConnectorsParams{Action: control.ConnectorsText, Host: host, Name: name})
}

// SaveConnector writes it: agents have it from then on.
func (c *Core) SaveConnector(host, name, source string) (ConnectorText, error) {
	return c.connectorText(control.ConnectorsParams{Action: control.ConnectorsSave, Host: host, Name: name, Source: source})
}

func (c *Core) connectorText(p control.ConnectorsParams) (ConnectorText, error) {
	a, err := c.b.Connectors(c.ctx, p)
	if err == nil && a.Text == nil {
		err = errors.New("the daemon didn't give the connector's text")
	}
	if err != nil {
		return ConnectorText{}, err
	}
	return *a.Text, nil
}

// CheckedConnector is what a text that isn't saved declares, nil with a
// Problem, and whether the connector it was checked for is signed in for it.
type CheckedConnector struct {
	Script  *connectors.Connector
	Signed  bool
	Problem *ConnectorProblem
}

// CheckConnector reads a text that isn't saved.
func (c *Core) CheckConnector(host, name, id, source string) (CheckedConnector, error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsCheck, Host: host, Name: name, ID: id, Source: source})
	if err == nil && a.Script == nil && a.Problem == nil {
		err = errors.New("the daemon didn't say what's in it")
	}
	return CheckedConnector{Script: a.Script, Signed: a.Signed, Problem: a.Problem}, err
}

// TryConnector runs a tool of a text that isn't saved with the sign-in of the
// connector id, for real.
func (c *Core) TryConnector(host, name, id, source, tool string, input map[string]any) (*ConnectorTried, error) {
	in, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsTry, Host: host, Name: name, ID: id, Source: source, Tool: tool, Input: in})
	if err == nil && a.Tried == nil {
		err = errors.New("the daemon didn't say how it went")
	}
	return a.Tried, err
}

// FollowConnector calls changed with one's text as it is, and each time it
// isn't what it was, as when the user saves it in another editor, until stop.
func (c *Core) FollowConnector(host, name string, changed func(ConnectorText)) (stop func()) {
	ctx, cancel := context.WithCancel(c.ctx)
	go crash.Keep(ctx, func() {
		var last ConnectorText
		for first := true; ; {
			if now, err := c.ConnectorText(host, name); err == nil && ctx.Err() == nil {
				if first || now != last { // it may have changed since the caller read it
					changed(now)
				}
				last, first = now, false
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(followEvery):
			}
		}
	})
	return cancel
}

const followEvery = time.Second

// RemoveConnector removes one, and its sign-in. Its plugin stays.
func (c *Core) RemoveConnector(host, id string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsRemove, Host: host, ID: id})
}

// RemovePlugin removes one, and every connector made of it.
func (c *Core) RemovePlugin(host, name string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsDrop, Host: host, Name: name})
}

// ReadClient reads the file Google gives for an app made there: its ID and
// secret.
func (c *Core) ReadClient(path string) (id, secret string, err error) {
	b, err := readSmall(path)
	if err != nil {
		return "", "", err
	}
	type client struct {
		ID     string `json:"client_id"`
		Secret string `json:"client_secret"`
	}
	var f struct{ Installed, Web client }
	if json.Unmarshal(b, &f) != nil || f.Installed.ID == "" && f.Web.ID == "" {
		return "", "", errors.New("that isn't the file Google gives for a client: it's named client_secret_….json")
	}
	if f.Installed.ID == "" {
		return "", "", errors.New("that client is a web application's: make one of the type Desktop app")
	}
	return f.Installed.ID, f.Installed.Secret, nil
}

func readSmall(path string) ([]byte, error) {
	const most = 1 << 20
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > most {
		return nil, fmt.Errorf("%s isn't a file of this kind", path)
	}
	return os.ReadFile(path)
}
