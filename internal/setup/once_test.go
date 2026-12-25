package setup

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/testpath"
)

// The app sets the machine up as it opens while an added project has the
// daemon do so: the second finds what the first installed, and unpacks
// nothing over it.
func TestSetupsAtOnce(t *testing.T) {
	testpath.NeedSymlinks(t)
	m := newMachine(t, false, debOf(t, []entry{{name: "./usr/bin/rex", body: "#!/bin/sh\n"}}))
	var mu sync.Mutex
	run := m.o.Run
	m.o.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		return run(ctx, name, args...)
	}
	var fetched atomic.Int32
	inner := m.o.HTTP.Transport
	m.o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/rex.deb") {
			fetched.Add(1)
		}
		return inner.RoundTrip(r)
	})}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			rep := progress.NewReporter(progress.SinkFunc(func(progress.Event) {}), "setup", progress.OpSetup, nil)
			if man, err := Ensure(context.Background(), m.o, rep); err != nil || man.Rex == nil {
				t.Errorf("%+v, %v", man, err)
			}
		})
	}
	wg.Wait()
	if n := fetched.Load(); n != 1 {
		t.Errorf("Rex was downloaded %d times", n)
	}

	// One that waits can be cancelled.
	done, err := alone(context.Background(), m.o.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Ensure(ctx, m.o, m.rep()); err == nil {
		t.Error("it went on beside another")
	}
}
