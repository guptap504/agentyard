package rex

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

// serverRunner is a rex whose server is up or down; `server start` brings
// it up (or fails, with failStart).
type serverRunner struct {
	up, failStart bool
	starts        [][]string
}

func (r *serverRunner) Run(_ context.Context, args []string, _ []byte) ([]byte, error) {
	if i := slices.Index(args, "server"); i >= 0 && i+1 < len(args) && args[i+1] == "start" {
		r.starts = append(r.starts, args)
		if r.failStart {
			return nil, &Error{Args: args, Err: errors.New("exit status 1"), Stderr: "Error: cannot listen"}
		}
		r.up = true
		return []byte("Rex server running\n"), nil
	}
	if slices.Contains(args, "server.status") {
		if !r.up {
			return nil, &Error{Args: args, Err: errors.New("exit status 4"), Stderr: "Error: no Rex server is running at x, and autostart is disabled"}
		}
		return []byte(`{"instance_id":"i-1"}`), nil
	}
	return nil, errors.New("unexpected " + strings.Join(args, " "))
}

func (r *serverRunner) Stream(context.Context, []string) (io.ReadCloser, func() error, error) {
	return nil, nil, errors.New("no streams")
}

func TestStartServer(t *testing.T) {
	ctx := context.Background()

	// Running: left alone.
	r := &serverRunner{up: true}
	if started, err := New(WithRunner(r)).StartServer(ctx); started || err != nil || len(r.starts) != 0 {
		t.Errorf("running: started=%v err=%v starts=%q", started, err, r.starts)
	}

	// Down, the default server: rex server start, without autostart.
	r = &serverRunner{}
	if started, err := New(WithRunner(r)).StartServer(ctx); !started || err != nil {
		t.Fatalf("down: started=%v err=%v", started, err)
	}
	if want := []string{"--autostart=false", "server", "start"}; len(r.starts) != 1 || !slices.Equal(r.starts[0], want) {
		t.Errorf("starts %q, want %q", r.starts, want)
	}

	// Down, a socket: started at that address.
	r = &serverRunner{}
	if started, err := New(WithRunner(r), WithServer("unix:///tmp/x/rx.sock")).StartServer(ctx); !started || err != nil || !slices.Contains(r.starts[0], "unix:///tmp/x/rx.sock") {
		t.Errorf("socket: started=%v err=%v starts=%q", started, err, r.starts)
	}

	// Down, another machine's server: not started, and the error says so.
	r = &serverRunner{}
	if _, err := New(WithRunner(r), WithServer("mini")).StartServer(ctx); err == nil || !strings.Contains(err.Error(), "only a local one") || len(r.starts) != 0 {
		t.Errorf("remote: err=%v starts=%q", err, r.starts)
	}

	// The start fails: its error is the reason.
	r = &serverRunner{failStart: true}
	if _, err := New(WithRunner(r)).StartServer(ctx); err == nil || !strings.Contains(err.Error(), "rex server start") {
		t.Errorf("failed start: %v", err)
	}
}
