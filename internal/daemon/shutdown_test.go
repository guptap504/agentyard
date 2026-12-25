package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/wire"
)

// runForShutdown runs a whole daemon on fakes for home, until it ends.
func runForShutdown(t *testing.T, home string) (*Daemon, *control.Client, chan error) {
	t.Helper()
	ready, done := make(chan *Daemon, 1), make(chan error, 1)
	go func() {
		done <- Run(t.Context(), Options{
			Dir: home, UserHome: home, GuestBinary: filepath.Join(home, "guestbin"), Log: io.Discard, Getenv: func(string) string { return "" },
			Drivers: &Drivers{VM: fake.NewVM(), Rex: fake.NewRex(), Templates: fake.NewTemplates(), Harness: &fake.Harness{}},
			Started: func(d *Daemon) { ready <- d },
		})
	}()
	select {
	case d := <-ready:
		c, err := control.Dial(t.Context(), home)
		if err != nil {
			t.Fatal(err)
		}
		return d, c, done
	case err := <-done:
		t.Fatal(err)
	case <-time.After(20 * time.Second):
		t.Fatal("it didn't start")
	}
	return nil, nil, nil
}

func shutdownHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("", "smsd") // short: it has sockets
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	os.MkdirAll(filepath.Join(home, "p"), 0o755)
	os.WriteFile(filepath.Join(home, "guestbin"), []byte("x"), 0o755)
	mesh := "version: 1\nprojects:\n  one: { path: '" + filepath.Join(home, "p") + "' }\n"
	if err := os.WriteFile(filepath.Join(home, "mesh.yaml"), []byte(mesh), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// A daemon asked to end over its control socket ends in order, on every OS:
// what was done just before is there for the next one.
func TestShutdownKeepsWhatWasJustDone(t *testing.T) {
	home := shutdownHome(t)
	const rounds = 8
	for n := range rounds + 1 {
		_, c, done := runForShutdown(t, home)
		st, err := c.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Tasks) != n || n > 0 && (st.Paused == nil || !st.Paused.All) {
			t.Fatalf("after %d orderly ends: %d tasks, paused %+v", n, len(st.Tasks), st.Paused)
		}
		if n == 0 {
			if _, err := c.Pause(t.Context(), ""); err != nil {
				t.Fatal(err)
			}
		}
		if n < rounds {
			if _, err := c.Send(t.Context(), "one", "hello"); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("it didn't end")
		}
		if Held(home) {
			t.Fatal("it ended, holding its lock")
		}
	}
}

// Only the user's programs, on the control socket, end the daemon: neither
// an agent, on its own socket, nor another machine over its link.
func TestShutdownIsTheUsers(t *testing.T) {
	d, c, done := runForShutdown(t, shutdownHome(t))
	mine, its := net.Pipe()
	go d.ServeConn(t.Context(), "one", its)
	r, w := wire.NewReader(mine), wire.NewWriter(mine)
	ask := func(id int, method string, params any) *wire.Message {
		t.Helper()
		req, err := wire.NewRequest(id, method, params)
		if err != nil {
			t.Fatal(err)
		}
		go w.Send(req)
		m, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := ask(1, wire.MethodHello, wire.HelloParams{Proto: wire.Proto}); m.Error != nil {
		t.Fatal(m.Error)
	}
	for i, method := range []string{control.MethodShutdown, control.MethodDown} {
		if m := ask(i+2, method, struct{}{}); m.Error == nil {
			t.Errorf("an agent's %s was taken", method)
		}
		if _, err := (&linkLocal{d: d}).Control(t.Context(), "b", link.ControlParams{Method: method, Params: json.RawMessage("{}")}); err == nil {
			t.Errorf("another machine's %s was taken", method)
		}
	}
	mine.Close()
	select {
	case <-done:
		t.Fatal("the daemon ended")
	case <-time.After(500 * time.Millisecond): // Shutdown ends it after 200 ms
	}
	if err := c.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-done
}
