package daemon

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/a2a"
	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
)

// The A2A HTTP endpoint (PLAN.md §4.3), off unless mesh.yaml has a2a:.
// It follows mesh.yaml: adding the section starts it, removing it stops
// it, and a new listen address or allow_remote restarts it. Clients,
// peers, limits and CORS apply at once (the server reads them per
// request).

// a2aRetry is how often a listener that failed to open (the port taken)
// is tried again.
const a2aRetry = 30 * time.Second

type a2aState struct {
	mu      sync.Mutex
	srv     *a2a.Server
	key     string // listen|allow_remote being served (or tried)
	tried   time.Time
	url     string
	err     string
	clients []string
	listen  string
}

// startA2A runs the endpoint while the daemon runs, and returns its stop.
func (d *Daemon) startA2A(ctx context.Context) (stop func()) {
	st := &a2aState{}
	d.a2a.Store(st)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	d.syncA2A(ctx)
	go func() {
		defer close(done)
		t := time.NewTicker(meshEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				d.syncA2A(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
		st.mu.Lock()
		srv := st.srv
		st.srv = nil
		st.mu.Unlock()
		if srv != nil {
			sctx, c := context.WithTimeout(context.Background(), 2*time.Second)
			defer c()
			_ = srv.Shutdown(sctx)
		}
	}
}

// syncA2A starts, stops or restarts the endpoint to match mesh.yaml.
func (d *Daemon) syncA2A(ctx context.Context) {
	cfg := d.Broker.Mesh().A2A
	st := d.a2a.Load()
	key := ""
	if cfg != nil {
		key = fmt.Sprintf("%s|%v", cfg.Listen, cfg.AllowRemote)
	}
	st.mu.Lock()
	if cfg != nil {
		st.listen, st.clients = cfg.Listen, principals(cfg)
	} else {
		st.listen, st.clients = "", nil
	}
	same := key == st.key && (st.srv != nil || time.Since(st.tried) < a2aRetry)
	old := st.srv
	if same {
		st.mu.Unlock()
		return
	}
	st.key, st.tried, st.srv, st.url, st.err = key, time.Now(), nil, "", ""
	st.mu.Unlock()
	if old != nil {
		sctx, c := context.WithTimeout(ctx, 2*time.Second)
		_ = old.Shutdown(sctx)
		c()
		d.log.Info("a2a: endpoint stopped", "listen", old.Addr())
	}
	if cfg == nil {
		return
	}
	sec := a2a.Secrets{Getenv: d.o.Getenv, Run: creds.HostRunner}
	if _, generated, err := a2a.EnsureToken(ctx, d.o.Dir, cfg, sec); err != nil {
		d.a2aFailed(fmt.Sprintf("the endpoint token (%s) can't be read: %v", a2a.TokenSource(d.o.Dir, d.o.UserHome, cfg.Token), err))
		return
	} else if generated {
		d.log.Info("a2a: generated the endpoint token", "file", config.AbbrevPath(a2a.TokenFile(d.o.Dir), d.o.UserHome), "show", "agentyard a2a token")
	}
	ln, err := a2a.Listen(cfg)
	if err != nil {
		d.a2aFailed(fmt.Sprintf("can't listen on %s: %v", cfg.Listen, err))
		return
	}
	srv := a2a.New(a2a.Options{
		Backend: d.Broker, Dir: d.o.Dir, Version: d.o.Version, Secrets: sec, Log: d.log,
		Events: d.SubscribeEvents,
		Audit:  func(e audit.Entry) { d.Broker.AuditEntry(e) },
	})
	url := "http://" + ln.Addr().String()
	st.mu.Lock()
	st.srv, st.url = srv, url
	st.mu.Unlock()
	go func() {
		err := srv.Serve(ln)
		st.mu.Lock()
		current := st.srv == srv
		st.mu.Unlock()
		if err != nil && current {
			d.a2aFailed(fmt.Sprintf("serving %s: %v", cfg.Listen, err))
		}
	}()
	d.log.Info("a2a: endpoint up", "url", url, "card", url+"/.well-known/agent-card.json", "clients", principals(cfg), "token", a2a.TokenSource(d.o.Dir, d.o.UserHome, cfg.Token))
}

func (d *Daemon) a2aFailed(msg string) {
	st := d.a2a.Load()
	st.mu.Lock()
	st.err, st.srv, st.url = msg, nil, ""
	st.mu.Unlock()
	d.log.Warn("a2a: endpoint not serving: " + msg + fmt.Sprintf(" (trying again in %s, or when mesh.yaml's a2a: changes)", a2aRetry))
}

func principals(cfg *config.A2A) []string {
	out := []string{}
	for _, c := range cfg.Clients {
		out = append(out, c.Principal())
	}
	return out
}

// a2aInfo is the endpoint for status (nil: off).
func (d *Daemon) a2aInfo() *control.A2AInfo {
	st := d.a2a.Load()
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.listen == "" {
		return nil
	}
	return &control.A2AInfo{Listen: st.listen, URL: st.url, Serving: st.srv != nil, Error: st.err, Clients: st.clients}
}
