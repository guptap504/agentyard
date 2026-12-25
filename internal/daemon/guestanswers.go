package daemon

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/swapproxy"
)

// GuestAnswers answers what a harness in a VM asks of a service its VM
// can't reach (harness.Auth.GuestAnswers): the harness asks its own
// loopback, and the VM's relay, which the daemon starts itself, brings the
// connection here. Which agent asks is therefore the VM the relay runs
// in, never anything the request says, so an agent gets answers only with
// its own credential, and one with none gets none. The credential is read
// on the host for each request and never written back; anything but the
// harness's own paths is refused.
type GuestAnswers struct {
	log        *slog.Logger
	client     *http.Client
	credential func(vm string) (harnessName, file string, ok bool)
	conns      chan net.Conn
	done       <-chan struct{}
	// Unopened are the hosts the harness in a VM may CONNECT to here, for
	// traffic that must not be opened (harness.Auth.Unopened): smolvm opens
	// TLS for every host it swaps a credential in for. Dial (nil: directly)
	// reaches them. Both are set before the first connection.
	Unopened func(vm string) []string
	Dial     swapproxy.DialFunc
}

var _ smolvm.Answers = (*GuestAnswers)(nil)

type vmKey struct{}

// vmConn is a relay's connection from vm.
type vmConn struct {
	net.Conn
	vm string
}

// NewGuestAnswers serves until ctx ends. credential says which harness
// runs in a VM and which file holds the credential to answer it with;
// client (nil: a direct one) reaches the harness's service.
func NewGuestAnswers(ctx context.Context, log *slog.Logger, client *http.Client, credential func(vm string) (string, string, bool)) *GuestAnswers {
	if client == nil {
		client = directClient()
	}
	g := &GuestAnswers{log: log, client: client, credential: credential, conns: make(chan net.Conn), done: ctx.Done(), Dial: providerDial}
	srv := &http.Server{
		Handler: http.HandlerFunc(g.serve),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, vmKey{}, c.(*vmConn).vm)
		},
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go srv.Serve(connListener{g})
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	return g
}

// directClient reaches the internet itself, never through a proxy.
var directClient = func() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: nil, ForceAttemptHTTP2: true}, Timeout: time.Minute}
}

// Wanted implements smolvm.Answers.
func (g *GuestAnswers) Wanted(vm string) bool {
	_, _, ok := g.credential(vm)
	return ok || len(g.unopened(vm)) > 0
}

func (g *GuestAnswers) unopened(vm string) []string {
	if g.Unopened == nil {
		return nil
	}
	return g.Unopened(vm)
}

// tunnel is a CONNECT: to one of the harness's unopened hosts only.
func (g *GuestAnswers) tunnel(w http.ResponseWriter, r *http.Request, vm string) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		http.Error(w, "agentyard: bad request", http.StatusBadRequest)
		return
	}
	c, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "agentyard: bad request", http.StatusInternalServerError)
		return
	}
	if rw.Reader.Buffered() > 0 { // a client speaks only once it's answered
		c.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	swapproxy.Tunnel(c, strings.ToLower(host), port, g.unopened(vm), g.Dial, g.log.With("vm", vm))
}

// Serve implements smolvm.Answers.
func (g *GuestAnswers) Serve(vm string, c net.Conn) {
	if !g.Wanted(vm) {
		c.Close()
		return
	}
	select {
	case g.conns <- &vmConn{Conn: c, vm: vm}:
	case <-g.done:
		c.Close()
	}
}

func (g *GuestAnswers) serve(w http.ResponseWriter, r *http.Request) {
	vm := r.Context().Value(vmKey{}).(string)
	if r.Method == http.MethodConnect {
		g.tunnel(w, r, vm)
		return
	}
	sw := swapproxy.NewStatusWriter(w)
	defer func(method, path string) {
		// given_up: the harness ended the request itself, so whatever
		// status it got isn't the service's word.
		level := slog.LevelDebug
		if sw.Status() >= 400 {
			level = slog.LevelInfo
		}
		g.log.Log(context.Background(), level, "guest answer: request", "vm", vm, "method", method, "path", path, "status", sw.Status(), "given_up", r.Context().Err() != nil)
	}(r.Method, r.URL.Path)
	// Asked again for each request: the agent's login may have changed.
	name, file, ok := g.credential(vm)
	a, known := harness.Get(name)
	if !ok || !known {
		http.Error(sw, "agentyard: nothing is answered for this agent", http.StatusForbidden)
		return
	}
	for _, ans := range a.Auth().GuestAnswers {
		// An escaped path could mean another one to the service.
		if r.URL.EscapedPath() != r.URL.Path || !swapproxy.Under(r.URL.Path, ans.Path) {
			continue
		}
		b, err := os.ReadFile(file)
		secret := []byte(strings.TrimSpace(string(b)))
		clear(b)
		defer clear(secret)
		if err != nil || len(secret) == 0 {
			http.Error(sw, "agentyard: the credential isn't available on the host now", http.StatusBadGateway)
			return
		}
		ans.Serve(sw, r, secret, g.client)
		return
	}
	http.Error(sw, "agentyard: that isn't answered in a VM", http.StatusNotFound)
}

// connListener hands the HTTP server the relays' connections, until the
// daemon ends.
type connListener struct{ g *GuestAnswers }

func (l connListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.g.conns:
		return c, nil
	case <-l.g.done:
		return nil, net.ErrClosed
	}
}

func (connListener) Close() error   { return nil }
func (connListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
