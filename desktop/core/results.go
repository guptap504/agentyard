package core

// What agents published: agentyard's own copies, on the machine each agent
// runs on, through the daemon.

import (
	"errors"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/results"
)

// Result is one, with its versions.
type Result = results.Result

// Results are every machine's, the one last published first, and why those of
// a machine are missing, by its name. A change comes as a Progress with op
// progress.OpResult.
func (c *Core) Results() ([]Result, map[string]string, error) {
	a, err := c.b.Results(c.ctx, control.ResultsParams{Action: control.ResultsList})
	return a.Results, a.Missing, err
}

// ResultFile is a file of a version, whole.
func (c *Core) ResultFile(id string, version, file int) ([]byte, error) {
	var out []byte
	for {
		a, err := c.b.Results(c.ctx, control.ResultsParams{Action: control.ResultsRead, ID: id, Version: version, File: file, Off: int64(len(out))})
		if err != nil {
			return nil, err
		}
		if out = append(out, a.Data...); int64(len(out)) >= a.Size {
			return out, nil
		}
		if len(a.Data) == 0 || len(out) > results.MaxBytes {
			return nil, errors.New("the file is shorter than its record says")
		}
	}
}

// SeeResult notes that the user looked at a version.
func (c *Core) SeeResult(id string, version int) error {
	_, err := c.b.Results(c.ctx, control.ResultsParams{Action: control.ResultsSee, ID: id, Version: version})
	return err
}

// DeleteResult deletes one, all its versions.
func (c *Core) DeleteResult(id string) error {
	_, err := c.b.Results(c.ctx, control.ResultsParams{Action: control.ResultsDelete, ID: id})
	return err
}

// AskOfResult gives a version's agent, wherever it runs, what the user says
// of it as a task, and returns the task's id.
func (c *Core) AskOfResult(id string, version int, text string) (string, error) {
	defer c.forceRefresh()
	a, err := c.b.Results(c.ctx, control.ResultsParams{Action: control.ResultsAsk, ID: id, Version: version, Text: text})
	return a.Task, err
}
