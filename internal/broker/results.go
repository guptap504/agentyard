package broker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/results"
	"github.com/guptap504/agentyard/internal/wire"
)

// Results are what this machine's agents published, for the daemon.
func (b *Broker) Results() *results.Store { return b.results }

// ResultsChanged tells the apps to read the list again: a result was seen, or
// deleted.
func (b *Broker) ResultsChanged(agent string) {
	b.note(agent, progress.OpResult, progress.StepResults, "a result was seen or deleted", nil)
}

// resultCall runs a result tool for caller.
func (b *Broker) resultCall(caller, method string, params json.RawMessage) (any, error) {
	decode := func(v any) error {
		if len(params) == 0 || string(params) == "null" {
			return nil
		}
		d := json.NewDecoder(bytes.NewReader(params))
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			return toolErr("invalid arguments: %v", strings.TrimPrefix(err.Error(), "json: "))
		}
		return nil
	}
	switch method {
	case wire.MethodResultPart:
		var p wire.ResultPart
		if err := decode(&p); err != nil {
			return nil, err
		}
		id, err := b.results.Add(caller, p.Upload, p.Name, p.Data)
		if err != nil {
			return nil, toolErr("%v. Nothing was published", err)
		}
		return wire.ResultParted{Upload: id}, nil
	case wire.MethodResultPublish:
		var p wire.ResultPublish
		if err := decode(&p); err != nil {
			return nil, err
		}
		r, err := b.results.Publish(caller, p.Upload, results.Meta{Title: p.Title, Note: p.Note, Main: p.Main, Update: p.Update})
		if err != nil {
			return nil, toolErr("%v. Nothing was published", err)
		}
		v := r.Last()
		did := fmt.Sprintf("published %s: %s", r.ID, r.Title)
		if v.N > 1 {
			did = fmt.Sprintf("published version %d of %s: %s", v.N, r.ID, r.Title)
		}
		b.mu.Lock()
		b.audit(audit.Entry{Kind: "result_published", Agent: caller, Detail: map[string]any{"did": did, "id": r.ID, "version": v.N, "kind": v.Kind, "files": len(v.Files), "bytes": v.Size()}})
		b.mu.Unlock()
		b.note(caller, progress.OpResult, progress.StepResult, did, map[string]any{"id": r.ID, "version": v.N})
		return resultLine(r), nil
	case wire.MethodResultList:
		if err := decode(&struct{}{}); err != nil {
			return nil, err
		}
		all, err := b.results.List()
		if err != nil {
			return nil, toolErr("reading your results: %v", err)
		}
		out := []wire.ResultLine{}
		for _, r := range all {
			if r.Agent == caller {
				out = append(out, resultLine(r))
			}
		}
		return out, nil
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}

func resultLine(r results.Result) wire.ResultLine {
	v := r.Last()
	return wire.ResultLine{ID: r.ID, Title: r.Title, Version: v.N, Shows: v.Files[v.Main].Name, Kind: string(v.Kind), Note: v.Note, Published: v.At.Format(time.RFC3339), Seen: !r.New()}
}
