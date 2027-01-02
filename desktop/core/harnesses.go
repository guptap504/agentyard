package core

// The coding agents that a machine has: each has its own list, versions,
// scripts and repositories. host is "" for this computer.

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
)

// AgentScript is one the user might add from a file: what it says, or what's
// wrong with it.
type AgentScript struct {
	control.HarnessReview
	Files map[string][]byte
}

// CodingAgents are those host has.
func (c *Core) CodingAgents(host string) ([]CodingAgent, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesList, Host: host})
	return a.Installed, err
}

// AgentShelf is what there is to add. now looks again even if that was just
// done.
func (c *Core) AgentShelf(host string, now bool) (AgentShelf, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesLibrary, Host: host, Now: now})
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
func (c *Core) AddCodingAgent(host, name string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesAdd, Host: host, Name: name})
}

// RemoveCodingAgent removes one that no agent is, with its program.
func (c *Core) RemoveCodingAgent(host, name string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesRemove, Host: host, Name: name})
}

// SetCodingAgent has agents on host that are name stay on version from their
// next start ("": the newest that works).
func (c *Core) SetCodingAgent(host, name, version string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesVersion, Host: host, Name: name, Version: version})
}

// LookForCodingAgents looks for newer ones of all the user has.
func (c *Core) LookForCodingAgents(host string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesLook, Host: host})
}

// ReadCodingAgent reads the one whose script is the file at path, for the user
// to see what it is.
func (c *Core) ReadCodingAgent(host, path string) (*AgentScript, error) {
	name, files, err := plugins.Read(path)
	if err != nil {
		return nil, err
	}
	r, err := c.CheckCodingAgent(host, name, files)
	if err != nil {
		return nil, err
	}
	return &AgentScript{HarnessReview: *r, Files: files}, nil
}

// CheckCodingAgent says what files are, or what's wrong with them, unsaved.
func (c *Core) CheckCodingAgent(host, name string, files map[string][]byte) (*control.HarnessReview, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesReview, Host: host, Name: name, Files: files})
	if err == nil && a.Review == nil {
		err = errors.New("the daemon didn't say what's in it")
	}
	return a.Review, err
}

// CodingAgentFiles are the files of its script, as they're in use.
func (c *Core) CodingAgentFiles(host, name string) (map[string][]byte, error) {
	a, err := c.b.Harnesses(c.ctx, control.HarnessesParams{Action: control.HarnessesFiles, Host: host, Name: name})
	return a.Files, err
}

// SaveCodingAgent makes files the user's own script of name, which is added if
// it isn't there.
func (c *Core) SaveCodingAgent(host, name string, files map[string][]byte) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesWrite, Host: host, Name: name, Files: files})
}

// RestoreCodingAgent drops the user's own script for the shared one.
func (c *Core) RestoreCodingAgent(host, name string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesRestore, Host: host, Name: name})
}

// AddAgentRepo has coding agents come from the repository at too, or
// agentyard's own again, and DropAgentRepo not any more.
func (c *Core) AddAgentRepo(host, at string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesFrom, Host: host, Repo: at})
}

func (c *Core) DropAgentRepo(host, at string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesNotFrom, Host: host, Repo: at})
}

// CodingAgentEverywhere has all the machines do with name as host does now: its
// version, and the user's own script if it has one. Each is on its own again
// from then on. AgentRepoEverywhere is that for a repository.
func (c *Core) CodingAgentEverywhere(host, name string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesEverywhere, Host: host, Name: name})
}

func (c *Core) AgentRepoEverywhere(at string) error {
	return c.harnesses(control.HarnessesParams{Action: control.HarnessesEverywhere, Repo: at})
}
