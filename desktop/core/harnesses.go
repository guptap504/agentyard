package core

// The coding agents the user has: one list, and one version of each, for this
// computer and the machines it's linked to.

import (
	"errors"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/versions"
)

type (
	// CodingAgent is one that the user has, and SharedAgent one to add.
	CodingAgent = versions.Listed
	SharedAgent = versions.Shared
	AgentShelf  = versions.Library
	// AgentAway is one that's another on a linked machine.
	AgentAway = control.HarnessAway
)

// AgentScript is one the user might add from a file: what it says, or what's
// wrong with it.
type AgentScript struct {
	control.HarnessReview
	Files map[string][]byte
}

// CodingAgents are those the user has.
func (c *Core) CodingAgents() ([]CodingAgent, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesList})
	return a.Installed, err
}

// CodingAgentsAway are those that a linked machine has at another version.
func (c *Core) CodingAgentsAway() ([]AgentAway, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesAway})
	return a.Away, err
}

// AgentShelf is what there is to add. now looks again even if that was just
// done.
func (c *Core) AgentShelf(now bool) (AgentShelf, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesLibrary, Now: now})
	if err == nil && a.Library == nil {
		err = errors.New("the daemon didn't list the coding agents")
	}
	if err != nil {
		return AgentShelf{}, err
	}
	return *a.Library, nil
}

func (c *Core) harnesses(p control.HarnessesParams) error {
	ctx, cancel := c.call(2 * time.Minute) // it may get a script
	defer cancel()
	defer c.forceRefresh()
	_, err := c.b.Harnesses(ctx, p)
	return err
}

// AddCodingAgent adds one of the AgentShelf. Its program comes with the first
// agent that is one.
func (c *Core) AddCodingAgent(name string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesAdd, Name: name})
}

// RemoveCodingAgent removes one that no agent is, with its program.
func (c *Core) RemoveCodingAgent(name string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesRemove, Name: name})
}

// SetCodingAgent has agents that are name stay on version from their next
// start, on every machine ("": the newest that works).
func (c *Core) SetCodingAgent(name, version string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesVersion, Name: name, Version: version})
}

// LookForCodingAgents looks for newer ones of all the user has.
func (c *Core) LookForCodingAgents() error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesLook})
}

// ReadCodingAgent reads the one whose script is the file at path, for the user
// to see what it is.
func (c *Core) ReadCodingAgent(path string) (*AgentScript, error) {
	name, files, err := plugins.Read(path)
	if err != nil {
		return nil, err
	}
	r, err := c.CheckCodingAgent(name, files)
	if err != nil {
		return nil, err
	}
	return &AgentScript{HarnessReview: *r, Files: files}, nil
}

// CheckCodingAgent says what files are, or what's wrong with them, unsaved.
func (c *Core) CheckCodingAgent(name string, files map[string][]byte) (*control.HarnessReview, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesReview, Name: name, Files: files})
	if err == nil && a.Review == nil {
		err = errors.New("the daemon didn't say what's in it")
	}
	return a.Review, err
}

// CodingAgentFiles are the files of its script, as they're in use.
func (c *Core) CodingAgentFiles(name string) (map[string][]byte, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesFiles, Name: name})
	return a.Files, err
}

// SaveCodingAgent makes files the user's own script of name, which is added if
// it isn't there.
func (c *Core) SaveCodingAgent(name string, files map[string][]byte) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesWrite, Name: name, Files: files})
}

// RestoreCodingAgent drops the user's own script for the shared one.
func (c *Core) RestoreCodingAgent(name string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesRestore, Name: name})
}

// AddAgentRepo has coding agents come from the repository at too, or
// agentyard's own again, and DropAgentRepo not any more.
func (c *Core) AddAgentRepo(at string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesFrom, Repo: at})
}

func (c *Core) DropAgentRepo(at string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesNotFrom, Repo: at})
}
