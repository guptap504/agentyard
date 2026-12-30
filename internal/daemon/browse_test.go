package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent's browser tools are done by the app that's open, through a proxy
// that lets its pages reach what its sandbox may.
func TestBrowseInTheApp(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(root, "api"), 0o755)
	os.MkdirAll(filepath.Join(root, "free"), 0o755)
	yaml := []byte("projects:\n  api: { path: " + root + "/api, egress: [docs.test] }\n  free: { path: " + root + "/free, isolation: none }\n")
	m, err := config.ParseMesh("mesh.yaml", yaml, "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	specs, _ := spec.ResolveAll(m)
	tpl := fake.NewTemplates()
	for _, s := range specs {
		tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	}
	if err := os.WriteFile(config.MeshFile(state), yaml, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := &progress.Hub{}
	d := &Daemon{ctx: ctx, hub: hub, o: Options{Dir: state, UserHome: "/home/me"}, quit: func() {}, started: time.Now().Add(-appBack), log: slog.New(slog.DiscardHandler)}
	d.Broker, err = broker.New(broker.Config{Dir: state, Mesh: m, VM: fake.NewVM(), Rex: fake.NewRex(), Templates: tpl, Harness: &fake.Harness{}, Progress: hub, Browse: d.doBrowse})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Broker.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Broker.Close()
	events, off := hub.Subscribe(nil)
	defer off()
	sock := testkit.ShortDir(t)
	ln, err := net.Listen("unix", control.SocketPath(sock))
	if err != nil {
		t.Fatal(err)
	}
	go control.Serve(ctx, ln, d)
	c, err := control.Dial(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	call := func(ctx context.Context, agent, method, args string) (string, error) {
		r, err := d.Broker.Call(ctx, agent, method, json.RawMessage(args), nil)
		if err != nil {
			return "", err
		}
		return r.(wire.BrowseAnswer).Text, nil
	}
	refused := func(agent, method, args, want string) {
		t.Helper()
		if got, err := call(ctx, agent, method, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s %s: %q, %v", method, args, got, err)
		}
	}

	refused("api", wire.MethodBrowserOpen, `{"url":"https://docs.test"}`, "no agentyard app with a browser is open")
	refused("api", wire.MethodBrowserOpen, `{"url":"https://elsewhere.test"}`, "elsewhere.test isn't among the hosts")
	refused("api", wire.MethodBrowserOpen, `{"url":"file:///etc/passwd"}`, "must be a web address")
	refused("api", wire.MethodBrowserOpen, `{"url":""}`, "must be a web address")
	refused("api", wire.MethodBrowserRead, `{"what":1}`, "unknown field")

	mine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "mine") }))
	defer mine.Close()
	hangs := make(chan string, 1)
	gone := make(chan struct{})
	defer close(gone)
	app, quit := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- c.Browse(app, func(ctx context.Context, c wire.BrowseCall) wire.BrowseAnswer {
			switch c.Params.Script {
			case "hang":
				<-ctx.Done()
				hangs <- "stopped"
				return wire.BrowseAnswer{}
			case "stay": // no answer may overtake the news that the app is gone
				<-gone
			case "fail":
				return wire.BrowseAnswer{Error: "it fell over"}
			case "get":
				at, _ := url.Parse("http://" + c.Proxy)
				r, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(at)}}).Get(mine.URL)
				if err != nil {
					return wire.BrowseAnswer{Error: err.Error()}
				}
				defer r.Body.Close()
				b, _ := io.ReadAll(r.Body)
				return wire.BrowseAnswer{Text: fmt.Sprint(r.StatusCode, " ", string(b))}
			}
			return wire.BrowseAnswer{Text: c.Agent + " " + c.Method + " " + c.Params.URL}
		})
	}()
	for there := false; !there; time.Sleep(5 * time.Millisecond) {
		d.browse.mu.Lock()
		there = len(d.browse.apps) == 1
		d.browse.mu.Unlock()
	}
	for args, want := range map[string]string{`{"url":"docs.test/a?token=x"}`: "https://docs.test/a?token=x", `{"url":"localhost:3000"}`: "http://localhost:3000"} {
		if got, err := call(ctx, "api", wire.MethodBrowserOpen, args); err != nil || got != "api browser_open "+want {
			t.Errorf("%s: %q, %v", args, got, err)
		}
	}
	for { // Activity has the page, without what may be secret in its address
		e := <-events
		if e.Op == progress.OpBrowser {
			if e.Agent != "api" || strings.Contains(e.Msg, "token") || !strings.HasPrefix(e.Msg, "opened http") {
				t.Errorf("said %+v", e)
			}
			break
		}
	}
	refused("api", wire.MethodBrowserRun, `{"script":"fail"}`, "it fell over")
	// The user's own server is this computer's, not the sandbox's.
	if got, err := call(ctx, "api", wire.MethodBrowserRun, `{"script":"get"}`); err != nil || !strings.HasPrefix(got, "403 ") || !strings.Contains(got, "\n\nNot reached: localhost:") {
		t.Errorf("a sandboxed agent's page: %q, %v", got, err)
	}
	if got, err := call(ctx, "free", wire.MethodBrowserRun, `{"script":"get"}`); err != nil || got != "200 mine" {
		t.Errorf("an unisolated agent's page: %q, %v", got, err)
	}

	short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if _, err := call(short, "api", wire.MethodBrowserRun, `{"script":"hang"}`); err == nil || <-hangs != "stopped" {
		t.Errorf("a call given up: %v", err)
	}
	// The app is closed in the middle of one.
	time.AfterFunc(50*time.Millisecond, quit)
	refused("api", wire.MethodBrowserRun, `{"script":"stay"}`, "the agentyard app was closed")
	<-done
	refused("api", wire.MethodBrowserRead, ``, "no agentyard app with a browser is open")
}

// A daemon that took another's place waits for the app that was open, which
// is on its way; not for long, and not once the agent gives up.
func TestBrowseAfterARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &Daemon{ctx: t.Context(), started: time.Now()}
		ask := func(ctx context.Context) (string, time.Duration, error) {
			begin := time.Now()
			a, err := d.doBrowse(ctx, wire.BrowseCall{Agent: "free", Method: wire.MethodBrowserRead, Any: true, Proxy: "none"})
			return a.Text, time.Since(begin), err
		}
		if _, took, err := ask(t.Context()); err == nil || !strings.Contains(err.Error(), "ask the user to open it") || took < appBack || took > appBack+time.Second {
			t.Errorf("with no app: %v after %s", err, took)
		}
		if _, took, err := ask(t.Context()); err == nil || took != 0 {
			t.Errorf("a while after its start: %v after %s", err, took)
		}
		d.started = time.Now()
		short, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		if _, took, err := ask(short); err == nil || took > 2*time.Second {
			t.Errorf("given up: %v after %s", err, took)
		}
		d.started = time.Now()
		time.AfterFunc(3*time.Second, func() {
			d.BrowseIn(func(n control.BrowseNews) error {
				return d.Browsed(wire.BrowseAnswer{ID: n.Call.ID, Text: "a page"})
			})
		})
		if got, took, err := ask(t.Context()); err != nil || got != "a page" || took > 4*time.Second {
			t.Errorf("once it's back: %q, %v after %s", got, err, took)
		}
		for _, px := range d.browse.proxies {
			px.Close()
		}
	})
}
