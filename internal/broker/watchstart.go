package broker

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
)

// A start runs other programs (smolvm, docker, Rex, git), and any of them may
// hang. Those known to are timed where they're run; this is for the rest: a
// start in which nothing moves ends, and says where it was, so that no agent
// is left at starting.

const (
	// quietStart is how long a start may say nothing. The steps that take
	// longer say what they do meanwhile: a download its bytes, a build its
	// lines.
	quietStart = 10 * time.Minute
	// quietBuild is that for a template, one of whose commands may compile
	// for a while without a word.
	quietBuild = 45 * time.Minute
	// quietTurn is that for one that waits for others who share its sandbox
	// to start or stop.
	quietTurn  = time.Hour
	watchEvery = 30 * time.Second
)

// hungError is why a start ended in which nothing moved.
type hungError struct {
	step  string
	quiet time.Duration
}

func (e *hungError) Error() string {
	return fmt.Sprintf("it got stuck %s: nothing happened for %s", stepDoing(e.step), waitText(e.quiet))
}

// stepDoing is a step in a sentence.
func stepDoing(step string) string {
	switch {
	case step == progress.StepSpec:
		return "getting ready"
	case step == progress.StepWorkspace:
		return "cloning its project"
	case strings.HasPrefix(step, progress.StepTemplate):
		return "building its template"
	case step == progress.StepCreds:
		return "getting its login"
	case step == progress.StepVM:
		return "starting its sandbox"
	case step == progress.StepRender:
		return "writing its coding agent's settings"
	case step == progress.StepRex:
		return "opening its window"
	}
	return "at " + step
}

// startWatch ends a start in which nothing moves.
type startWatch struct {
	waits atomic.Bool // for its turn in the sandbox it shares
	over  atomic.Bool
}

func (w *startWatch) turn(waits bool) {
	if w != nil {
		w.waits.Store(waits)
	}
}

func (w *startWatch) stop() { w.over.Store(true) }

// watchStart watches the start that rep reports, which cancel ends.
func (b *Broker) watchStart(rep *progress.Reporter, cancel context.CancelCauseFunc) *startWatch {
	w := &startWatch{}
	moved, last, quiet := rep.Moved(), b.clk.Now(), time.Duration(0)
	var look func()
	look = func() {
		if w.over.Load() {
			return
		}
		now := b.clk.Now()
		// Not all the time since the last look: a computer that slept wasn't
		// waiting for it.
		quiet, last = quiet+min(now.Sub(last), 2*watchEvery), now
		if n := rep.Moved(); n != moved {
			moved, quiet = n, 0
		}
		step, limit := rep.Current(), quietStart
		switch {
		case w.waits.Load():
			limit = quietTurn
		case strings.HasPrefix(step, progress.StepTemplate):
			limit = quietBuild
		}
		if quiet >= limit {
			cancel(&hungError{step, quiet})
			return
		}
		b.clk.AfterFunc(watchEvery, look)
	}
	b.clk.AfterFunc(watchEvery, look)
	return w
}
