package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// publishAs publishes one file as an agent's tool does.
func publishAs(t *testing.T, ctx context.Context, d *Daemon, agent, name, body, title string) wire.ResultLine {
	t.Helper()
	call := func(method string, p any) any {
		t.Helper()
		raw, _ := json.Marshal(p)
		r, err := d.Broker.Call(ctx, agent, method, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	up := call(wire.MethodResultPart, wire.ResultPart{Name: name, Data: []byte(body)}).(wire.ResultParted).Upload
	return call(wire.MethodResultPublish, wire.ResultPublish{Upload: up, Title: title}).(wire.ResultLine)
}

// What y publishes on B shows on A, which hears of it, reads it, and marks
// and deletes it there. A result of x, on A, is listed with it.
func testResultsOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon) {
	evs, stop := a.SubscribeEvents([]string{"y@b"})
	defer stop()
	heard := func(step string) {
		t.Helper()
		waitUntil(t, step+" on A", 10*time.Second, func() bool {
			select {
			case e := <-evs:
				return e.Op == progress.OpResult && e.Step == step
			default:
				return false
			}
		})
	}
	r := publishAs(t, ctx, b, "y", "index.html", "<h1>GPU</h1>", "GPU report")
	heard(progress.StepResult)
	publishAs(t, ctx, a, "x", "a.txt", "mine", "Of x")
	list := func() string {
		t.Helper()
		l, err := a.Results(ctx, control.ResultsParams{Action: control.ResultsList})
		if err != nil || len(l.Missing) > 0 {
			t.Fatalf("results on A: %v, missing %v", err, l.Missing)
		}
		var out []string
		for _, r := range l.Results {
			s := r.Agent + " " + r.ID + " " + r.Title
			if r.New() {
				s += " new"
			}
			out = append(out, s)
		}
		return strings.Join(out, "; ")
	}
	far := r.ID + "@b"
	if got := list(); got != "x r-1 Of x new; y@b "+far+" GPU report new" {
		t.Errorf("results on A: %s", got)
	}
	f, err := a.Results(ctx, control.ResultsParams{Action: control.ResultsRead, ID: far})
	if err != nil || string(f.Data) != "<h1>GPU</h1>" {
		t.Errorf("y's page on A = %q, %v", f.Data, err)
	}
	if _, err := a.Results(ctx, control.ResultsParams{Action: control.ResultsSee, ID: far, Version: 1}); err != nil {
		t.Error(err)
	}
	heard(progress.StepResults)
	if got := list(); strings.Contains(got, "GPU report new") {
		t.Errorf("still new: %s", got)
	}
	// The user, on A, asks y for a change: a task on B that names it there.
	q, err := a.Results(ctx, control.ResultsParams{Action: control.ResultsAsk, ID: far, Version: 1, Text: " make it shorter "})
	if err != nil || q.Task == "" {
		t.Errorf("asking y: %+v, %v", q, err)
	} else if raw, err := b.Broker.Call(ctx, "y", wire.MethodCheckInbox, nil, nil); err != nil {
		t.Error(err)
	} else if got, _ := json.Marshal(raw); !strings.Contains(string(got), "make it shorter") || !strings.Contains(string(got), "update: "+r.ID+".") {
		t.Errorf("y's inbox: %s", got)
	}
	for _, p := range []control.ResultsParams{{ID: far, Version: 1, Text: "  "}, {ID: far, Version: 9, Text: "x"}, {ID: "r-99", Version: 1, Text: "x"}} {
		p.Action = control.ResultsAsk
		if _, err := a.Results(ctx, p); err == nil {
			t.Errorf("asked with %+v", p)
		}
	}
	if _, err := a.Results(ctx, control.ResultsParams{Action: control.ResultsDelete, ID: far}); err != nil {
		t.Error(err)
	}
	if got := list(); got != "x r-1 Of x new" {
		t.Errorf("after deleting y's: %s", got)
	}
	for _, id := range []string{far, "r-1@nowhere", "r-1@b@b", "../x@b", "@b"} {
		if _, err := a.Results(ctx, control.ResultsParams{Action: control.ResultsRead, ID: id}); err == nil {
			t.Errorf("read %s", id)
		}
	}
}
