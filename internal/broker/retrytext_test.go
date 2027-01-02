package broker

import (
	"strings"
	"testing"
	"time"
)

// A start that failed for good is let go the moment what's wrong changes, which
// can be between an open's two questions: it still says what to do.
func TestRetryTextOfOneLetGo(t *testing.T) {
	f := &startFail{permanent: true, hint: "agentyard spec y shows the resolved spec"}
	a := &agent{addr: "y", startFail: f, lastFail: f}
	b := &Broker{agents: map[string]*agent{"y": a}}
	if got := b.RetryText("y"); got != "it isn't retried until that's fixed: "+f.hint {
		t.Error(got)
	}
	a.forgetFailure()
	if got := b.RetryText("y"); !strings.Contains(got, "again now") || !strings.Contains(got, f.hint) {
		t.Error(got)
	}
	a.startFail = &startFail{retryIn: time.Minute}
	if got := b.RetryText("y"); !strings.HasPrefix(got, "it tries again in 1m") {
		t.Error(got)
	}
}
