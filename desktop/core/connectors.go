package core

// The services the user connected for their agents, on this computer.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
)

// Connector is one, with its sign-in's state and who may use it.
type Connector = connectors.Info

// ConnectorScript is what a script the user might add declares.
type ConnectorScript struct {
	connectors.Connector
	Source   string
	Replaces bool // one of the user's of the same name
}

// Connectors are agentyard's own and the user's.
func (c *Core) Connectors() ([]Connector, error) {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsList})
	return a.Connectors, err
}

func (c *Core) connector(p control.ConnectorsParams) error {
	_, err := c.b.Connectors(c.ctx, p)
	return err
}

// SetConnectorKey keeps the user's key for one.
func (c *Core) SetConnectorKey(name, key string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsKey, Name: name, Key: key})
}

// SignInConnector signs in to one in the user's browser, with their app
// there (id "": the one of the last time), and returns once that's over.
func (c *Core) SignInConnector(name, id, secret string) error {
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsSignIn, Name: name, ClientID: id, ClientSecret: secret})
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
		all, err := c.Connectors()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(x Connector) bool { return x.Name == name })
		switch {
		case i < 0 || !all[i].Signing && all[i].Error == "":
			return nil // it's done, or the user stopped it
		case !all[i].Signing:
			return errors.New(all[i].Error)
		}
	}
}

// SignOutConnector forgets a sign-in, or stops one under way.
func (c *Core) SignOutConnector(name string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsSignOut, Name: name})
}

// LetUse is what an agent may do with a connector: "" nothing, "read", "ask"
// or "write".
func (c *Core) LetUse(name, agent, access string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsAccess, Name: name, Agent: agent, Access: connectors.Access(access)})
}

// ReadConnector reads a script, for the user to see what it would do.
func (c *Core) ReadConnector(path string) (*ConnectorScript, error) {
	b, err := readSmall(path)
	if err != nil {
		return nil, err
	}
	a, err := c.b.Connectors(c.ctx, control.ConnectorsParams{Action: control.ConnectorsReview, Source: string(b)})
	if err != nil {
		return nil, err
	}
	if a.Script == nil {
		return nil, errors.New("the daemon didn't say what's in it")
	}
	return &ConnectorScript{Connector: *a.Script, Source: string(b), Replaces: a.Replaces}, nil
}

// AddConnector adds one that was read.
func (c *Core) AddConnector(source string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsAdd, Source: source})
}

// RemoveConnector removes one of the user's own.
func (c *Core) RemoveConnector(name string) error {
	return c.connector(control.ConnectorsParams{Action: control.ConnectorsRemove, Name: name})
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
