package cli

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// told is a daemon that says each of these in turn, and the last for good.
type told struct {
	mu   sync.Mutex
	says []registry.Live
}

func (d *told) Live(context.Context) (map[string]registry.Live, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.says[0]
	if len(d.says) > 1 {
		d.says = d.says[1:]
	}
	return map[string]registry.Live{"y@b": l}, nil
}

// up y@b, whose link goes down before its start ends: that's said, not taken
// for a failure, and once the link is back the start's end is what its state
// says, as its last steps never came.
func TestUpOverALinkThatDrops(t *testing.T) {
	defer func(d time.Duration) { linkEvery = d }(linkEvery)
	linkEvery = time.Millisecond
	starting := registry.Live{State: state.Building}
	down := registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown}
	const lost = "the link to b is down"
	for _, c := range []struct {
		name string
		end  registry.Live
		want string
		fail bool
	}{
		{"up", registry.Live{State: state.Idle}, "✓ ready     idle", false},
		{"failed for good", registry.Live{State: state.Error, StateReason: state.ReasonNoDiskSpace, StartError: "b is full"}, "start failed: b is full", true},
		{"failed, and tried again", registry.Live{State: state.Stopped, StartError: "couldn't reach x.test"}, "start failed: couldn't reach x.test", true},
		{"an older one, which says no reason", registry.Live{State: state.Error, StateReason: state.ReasonStartFailed}, "error (start_failed)", true},
		{"asks", registry.Live{State: state.Blocked}, "hint: agentyard open y@b", true},
	} {
		// What was heard before the link went shows for a moment as it's back.
		src := &told{says: []registry.Live{starting, down, down, {State: state.Idle}, starting, starting, starting, c.end}}
		if c.name == "up" {
			src.says[3] = starting
		}
		var out bytes.Buffer
		r := progress.NewRenderer(&out, progress.RenderOptions{Agents: []string{"y@b"}})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := waitEvents(ctx, src, &control.EventStream{C: make(chan progress.Event)}, r, []string{"y@b"})
		cancel()
		if (err != nil) != c.fail || strings.Count(out.String(), lost) != 1 || !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: %v\n%s", c.name, err, &out)
		}
		if err != nil && !strings.HasSuffix(err.Error(), "see agentyard status and on b, agentyard log --agent y") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A failure whose steps do come is told once, by them.
	evs := make(chan progress.Event, 1)
	evs <- progress.Event{Agent: "y@b", Op: progress.OpUp, Step: progress.StepVM, Status: progress.Fail, Msg: "start failed: b is full"}
	var out bytes.Buffer
	r := progress.NewRenderer(&out, progress.RenderOptions{Agents: []string{"y@b"}})
	src := &told{says: []registry.Live{{State: state.Error, StateReason: state.ReasonNoDiskSpace, StartError: "b is full"}}}
	if err := waitEvents(context.Background(), src, &control.EventStream{C: evs}, r, []string{"y@b"}); err == nil || strings.Count(out.String(), "b is full") != 1 {
		t.Errorf("%v\n%s", err, &out)
	}
}

// status says why an agent isn't up, on another machine too, and which of
// them is tried again by itself.
func TestStatusSaysWhyAStartFailed(t *testing.T) {
	var b bytes.Buffer
	writeAgents(&b, control.Status{Live: map[string]registry.Live{
		"full@b":  {State: state.Error, StateReason: state.ReasonNoDiskSpace, StartError: "b is full"},
		"net@b":   {State: state.Stopped, StartError: "couldn't reach x.test: is b's network up?"},
		"turn@b":  {State: state.Error, StartError: "a limit was reached"},
		"older@b": {State: state.Error, StateReason: state.ReasonStartFailed},
		"away@b":  {State: state.Unknown, StateReason: state.ReasonLinkDown},
	}})
	for _, want := range []string{
		"full@b: start failed, not retried until that's fixed (agentyard up full@b tries now): b is full\n",
		"net@b: its last start failed (agentyard up net@b tries again now): couldn't reach x.test: is b's network up?\n",
		"turn@b: its last turn failed: a limit was reached (agentyard open turn@b)\n",
		"error (start_failed)", "unknown (link_down)",
	} {
		if strings.Count(b.String(), want) != 1 {
			t.Errorf("no %q in:\n%s", want, &b)
		}
	}
	if strings.Contains(b.String(), "older@b:") || strings.Contains(b.String(), "away@b:") {
		t.Errorf("a reason nobody gave:\n%s", &b)
	}
}

// list says it under its table; what a program reads stays as it was.
func TestListSaysWhyAStartFailed(t *testing.T) {
	f := newFixture(t)
	d := serveEvents(t, f)
	d.fakeDaemon["backend"] = registry.Live{State: state.Error, StateReason: state.ReasonNoFolder, StartError: "its folder isn't there"}
	const why = "backend: start failed, not retried until that's fixed (agentyard up backend tries now): its folder isn't there"
	if code := f.run("list", "--format", "table"); code != 0 || !strings.Contains(f.err.String(), why) || strings.Contains(f.out.String(), "start failed") {
		t.Errorf("list: %d\n%s\n%s", code, f.out, f.err)
	}
	if code := f.run("list", "--format", "tsv"); code != 0 || strings.Contains(f.out.String()+f.err.String(), "isn't there") {
		t.Errorf("list --format tsv: %d\n%s\n%s", code, f.out, f.err)
	}
	if code := f.run("list", "--json"); code != 0 || !strings.Contains(f.out.String(), `"start_error":"its folder isn't there"`) {
		t.Errorf("list --json: %d\n%s", code, f.out)
	}
}
