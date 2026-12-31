package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/results"
)

// MethodResults is what agents published, for a UI: ResultsParams →
// ResultsAnswer (a Resulter daemon only). An id and an agent on a linked host
// end in @host.
const MethodResults = "results"

// Results actions.
const (
	ResultsList   = "list"   // every one, linked hosts' too: Results, and Missing hosts
	ResultsRead   = "read"   // a part of a file: Data and Size
	ResultsSee    = "see"    // the user looked at Version
	ResultsDelete = "delete" // all its versions
	ResultsAsk    = "ask"    // Text goes to its agent as a task from the user: Task
)

// ResultsParams is one results call.
type ResultsParams struct {
	Action  string `json:"action"`
	ID      string `json:"id,omitempty"`
	Version int    `json:"version,omitempty"`
	File    int    `json:"file,omitempty"`
	Off     int64  `json:"off,omitempty"`
	Text    string `json:"text,omitempty"`
}

// ResultsAnswer is its answer.
type ResultsAnswer struct {
	Results []results.Result `json:"results,omitempty"`
	// Missing are linked hosts whose results couldn't be read, and why.
	Missing map[string]string `json:"missing,omitempty"`
	Data    []byte            `json:"data,omitempty"`
	Size    int64             `json:"size,omitempty"`
	Task    string            `json:"task,omitempty"`
}

// Resulter is a daemon that keeps results.
type Resulter interface {
	Results(ctx context.Context, p ResultsParams) (ResultsAnswer, error)
}

func handleResults(ctx context.Context, d Daemon, decode func(any) error) (any, error) {
	r, ok := d.(Resulter)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", MethodResults)
	}
	var p ResultsParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return r.Results(ctx, p)
}

// Results runs a results call.
func (c *Client) Results(ctx context.Context, p ResultsParams) (ResultsAnswer, error) {
	var r ResultsAnswer
	err := c.call(ctx, MethodResults, p, &r)
	return r, err
}
