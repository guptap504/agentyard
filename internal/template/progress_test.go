package template

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/progress"
)

// streamVM is a fakeVM that prints a line per command.
type streamVM struct{ *fakeVM }

func (s streamVM) CommandLines(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	line("running " + argv[1] + " " + argv[2])
	return s.Command(ctx, argv)
}

// Build reports each step (i of n, what, how long) and, from a driver
// that streams, each output line, to the reporter in ctx.
func TestBuildProgress(t *testing.T) {
	tp := plan(t)
	var evs []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), "a", progress.OpBuild, nil)
	b := &Builder{VM: streamVM{&fakeVM{}}}
	if err := b.Build(progress.With(context.Background(), rep), tp); err != nil {
		t.Fatal(err)
	}
	n := len(tp.Build)
	var starts, oks, outputs int
	for _, e := range evs {
		switch {
		case e.Step == progress.StepTemplateStep && e.Status == progress.Start:
			starts++
		case e.Step == progress.StepTemplateStep && e.Status == progress.OK:
			oks++
		case e.Step == progress.StepTemplateOutput:
			outputs++
		}
	}
	if starts != n || oks != n || outputs < n {
		t.Errorf("%d steps: %d starts, %d oks, %d outputs:\n%+v", n, starts, oks, outputs, evs)
	}
	if e := evs[0]; e.Msg != fmt.Sprintf("1/%d machine create", n) || e.Detail["i"] != 1 || e.Detail["of"] != n || e.Agent != "a" || e.Op != progress.OpBuild {
		t.Errorf("first: %+v", e)
	}
	if e := evs[1]; e.Step != progress.StepTemplateOutput || e.Msg != "running machine create" {
		t.Errorf("output: %+v", e)
	}

	// A failing step: no ok for it, and Current names it.
	evs = nil
	tp2 := plan(t)
	rep = progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), "a", progress.OpBuild, nil)
	b = &Builder{VM: &fakeVM{failOn: "pack create"}}
	if err := b.Build(progress.With(context.Background(), rep), tp2); err == nil || !strings.Contains(err.Error(), "pack create") {
		t.Fatalf("err = %v", err)
	}
	if last := evs[len(evs)-1]; last.Status != progress.Start || !strings.Contains(last.Msg, "pack create") || rep.Current() != progress.StepTemplateStep {
		t.Errorf("last: %+v", last)
	}
}

type dropVM struct{ *fakeVM }

func (s dropVM) CommandLines(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	if argv[2] == "start" {
		line("agentyard: couldn't download https://nodejs.org/x.tar.gz (4 tries): curl: (56) Recv failure: Connection reset by peer")
		line("tar: Unexpected EOF in archive")
	}
	return s.Command(ctx, argv)
}

// A build that a download ended says which, with nobody following it too.
func TestBuildNamesTheDownload(t *testing.T) {
	err := (&Builder{VM: dropVM{&fakeVM{failOn: "machine start"}}}).Build(context.Background(), plan(t))
	if err == nil || !strings.Contains(err.Error(), "runs init)): couldn't download https://nodejs.org/x.tar.gz (4 tries): curl: (56) Recv failure: Connection reset by peer: ") {
		t.Errorf("err = %v", err)
	}
}
