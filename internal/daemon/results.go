package daemon

// What agents published, for the app (control.MethodResults). Each machine
// keeps its own agents' (internal/results); a linked host's are read over the
// link, and named with @host here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/results"
)

var _ control.Resulter = (*Daemon)(nil)

// farResults is how long a host may take to list its results: the others
// show without it.
const farResults = 10 * time.Second

// Results lists results, reads one, notes that it was seen or deletes it.
func (d *Daemon) Results(ctx context.Context, p control.ResultsParams) (control.ResultsAnswer, error) {
	if p.Action == control.ResultsList {
		return d.allResults(ctx)
	}
	if id, host, ok := strings.Cut(p.ID, "@"); ok {
		p.ID = id
		var a control.ResultsAnswer
		return a, farResult(host, d.control(ctx, host, control.MethodResults, p, &a))
	}
	return d.ownResults(p)
}

func (d *Daemon) ownResults(p control.ResultsParams) (a control.ResultsAnswer, err error) {
	st := d.Broker.Results()
	switch p.Action {
	case control.ResultsList:
		a.Results, err = st.List()
	case control.ResultsRead:
		a.Data, a.Size, err = st.Read(p.ID, p.Version, p.File, p.Off)
	case control.ResultsSee:
		var r results.Result
		if r, err = st.See(p.ID, p.Version); err == nil {
			d.Broker.ResultsChanged(r.Agent)
		}
	case control.ResultsDelete:
		var r results.Result
		if r, err = st.Delete(p.ID); err == nil {
			d.Broker.ResultsChanged(r.Agent)
		}
	case control.ResultsAsk:
		a.Task, err = d.askOfResult(p)
	default:
		err = fmt.Errorf("unknown results action %q", p.Action)
	}
	return a, err
}

// askOfResult gives a result's agent what the user says of it as a task.
func (d *Daemon) askOfResult(p control.ResultsParams) (string, error) {
	text := strings.TrimSpace(p.Text)
	if text == "" {
		return "", errors.New("say what to change")
	}
	r, err := d.Broker.Results().Get(p.ID)
	if err != nil {
		return "", err
	}
	v, ok := r.Version(p.Version)
	if !ok {
		return "", results.ErrNone
	}
	about := fmt.Sprintf("About the result you published as %s, “%s”", r.ID, r.Title)
	if v.N != r.Last().N {
		about += fmt.Sprintf(" (its version %d, not the newest)", v.N)
	}
	t, err := d.Broker.SendFromUser(r.Agent, about+":\n\n"+text+"\n\nIf that changes it, publish the new version with result_publish, update: "+r.ID+".")
	return t.TaskID, err
}

func (d *Daemon) allResults(ctx context.Context) (control.ResultsAnswer, error) {
	out, err := d.ownResults(control.ResultsParams{Action: control.ResultsList})
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, farResults)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, l := range d.Links() {
		if !l.Dials || !l.Up {
			continue // it's not ours to ask, or it's away: its machine says so
		}
		wg.Go(func() {
			var a control.ResultsAnswer
			err := farResult(l.Host, d.control(ctx, l.Host, control.MethodResults, control.ResultsParams{Action: control.ResultsList}, &a))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if out.Missing == nil {
					out.Missing = map[string]string{}
				}
				out.Missing[l.Host] = err.Error()
				return
			}
			for _, r := range a.Results {
				if len(r.Versions) == 0 || strings.Contains(r.ID+r.Agent, "@") {
					continue
				}
				r.ID, r.Agent = r.ID+"@"+l.Host, r.Agent+"@"+l.Host
				out.Results = append(out.Results, r)
			}
		})
	}
	wg.Wait()
	results.Sort(out.Results)
	return out, nil
}

func farResult(host string, err error) error {
	if err != nil && strings.Contains(err.Error(), "unknown control method") {
		return fmt.Errorf("%s's agentyard is older than this one and keeps no results: update it in Machines", host)
	}
	return err
}

// resultsFromLink is the dialing host's app asking for our agents' results.
func (d *Daemon) resultsFromLink(_ context.Context, raw json.RawMessage) (any, error) {
	var p control.ResultsParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if strings.Contains(p.ID, "@") {
		return nil, errors.New("a result from another host names one of this one")
	}
	return d.ownResults(p)
}
