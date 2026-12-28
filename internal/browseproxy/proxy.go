// Package browseproxy is what an agent's web pages go through (the app's
// browser pane, wire.MethodBrowserOpen): Chromium runs on the user's computer,
// outside the agent's sandbox, so this decides where its pages get to. They
// reach the hosts that the sandbox may, and localhost is the agent's own
// machine, not the user's.
package browseproxy

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/guptap504/agentyard/internal/swapproxy"
)

// Rule is what an agent's pages may reach.
type Rule struct {
	// Any: every host. Otherwise only Hosts (exact names, or *.example.com
	// for any name under it).
	Any   bool
	Hosts []string
	// Here: the agent runs on this computer without a sandbox, so a name that
	// leads to this computer is fine.
	Here bool
	// Far: it runs on another machine, so this computer's network isn't its.
	Far bool
	// Own connects to a port of localhost, as the agent has it.
	Own func(ctx context.Context, port int) (net.Conn, error)
}

// Proxy is an agent's, on a port of 127.0.0.1.
type Proxy struct {
	rule   func() Rule
	ln     net.Listener
	srv    *http.Server
	secret string

	mu      sync.Mutex
	refused []string
	open    map[net.Conn]bool
}

// user is the name that goes with the secret.
const user = "agent"

// New starts one. rule is asked for each connection, so that a change of the
// agent's settings holds at once.
func New(rule func() Rule) (*Proxy, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &Proxy{rule: rule, ln: ln, secret: rand.Text(), open: map[net.Conn]bool{}}
	plain := &httputil.ReverseProxy{
		Rewrite:       func(r *httputil.ProxyRequest) { r.Out.Header.Del("Proxy-Authorization") },
		FlushInterval: -1,
		Transport:     &http.Transport{DialContext: p.dial, MaxIdleConnsPerHost: 6, IdleConnTimeout: 30 * time.Second, DisableCompression: true},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			status := http.StatusBadGateway
			if no, ok := errors.AsType[refusal](err); ok {
				status, err = http.StatusForbidden, no
			}
			w.WriteHeader(status)
			fmt.Fprintf(w, "agentyard: %v\n", err)
		},
	}
	p.srv = &http.Server{ReadHeaderTimeout: 30 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !p.known(r.Header.Get("Proxy-Authorization")):
			w.Header().Set("Proxy-Authenticate", `Basic realm="agentyard"`)
			w.WriteHeader(http.StatusProxyAuthRequired)
		case r.Method == http.MethodConnect:
			p.tunnel(w, r)
		case r.URL.Scheme != "http" || r.URL.Host == "":
			http.Error(w, "agentyard: this is a proxy", http.StatusBadRequest)
		default:
			plain.ServeHTTP(w, r)
		}
	})}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Address is where it is, with what lets a client in: name:secret@host:port.
func (p *Proxy) Address() string { return user + ":" + p.secret + "@" + p.ln.Addr().String() }

// Refused are the hosts that weren't reached since it was last asked, with
// why.
func (p *Proxy) Refused() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.refused
	p.refused = nil
	return out
}

// Close ends it, with what goes through it.
func (p *Proxy) Close() {
	_ = p.srv.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.open {
		c.Close()
	}
}

func (p *Proxy) known(auth string) bool {
	b64, ok := strings.CutPrefix(auth, "Basic ")
	b, err := base64.StdEncoding.DecodeString(b64)
	return ok && err == nil && subtle.ConstantTimeCompare(b, []byte(user+":"+p.secret)) == 1
}

func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	up, err := p.dial(ctx, "tcp", r.Host)
	if err != nil {
		status := http.StatusBadGateway
		if errors.As(err, new(refusal)) {
			status = http.StatusForbidden
		}
		http.Error(w, "agentyard: "+err.Error(), status)
		return
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		return
	}
	down, buf, err := h.Hijack()
	if err != nil {
		up.Close()
		return
	}
	p.keep(down, up)
	defer p.drop(down, up)
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var from io.Reader = down
		if n := buf.Reader.Buffered(); n > 0 {
			from = io.MultiReader(io.LimitReader(buf.Reader, int64(n)), down)
		}
		_, _ = io.Copy(up, from)
		half(up)
	}()
	_, _ = io.Copy(down, up)
	half(down)
	<-done
}

// half says that nothing more comes, and leaves the other way open.
func half(c net.Conn) {
	if w, ok := c.(interface{ CloseWrite() error }); ok {
		_ = w.CloseWrite()
		return
	}
	c.Close()
}

func (p *Proxy) keep(cs ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range cs {
		p.open[c] = true
	}
}

func (p *Proxy) drop(cs ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range cs {
		delete(p.open, c)
		c.Close()
	}
}

// refusal is why a host isn't reached.
type refusal struct{ why string }

func (r refusal) Error() string { return r.why }

func (p *Proxy) refuse(why string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Contains(p.refused, why) && len(p.refused) < 10 {
		p.refused = append(p.refused, why)
	}
	return refusal{why}
}

func (p *Proxy) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, ports, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(ports)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("%q is no port", ports)
	}
	rule := p.rule()
	if Local(host) {
		c, err := rule.Own(ctx, port)
		if err != nil {
			return nil, p.refuse(fmt.Sprintf("localhost:%d: %v", port, err))
		}
		return &own{Conn: c, silent: func() error { return p.refuse(fmt.Sprintf("localhost:%d: nothing answers there", port)) }}, nil
	}
	if err := rule.Check(host); err != nil {
		return nil, p.refuse(err.Error())
	}
	// The address is looked at as it's connected to: a name can lead anywhere.
	d := net.Dialer{Timeout: 20 * time.Second, Control: func(_, to string, _ syscall.RawConn) error {
		at, err := netip.ParseAddrPort(to)
		if err != nil {
			return err
		}
		return p.leads(rule, host, at.Addr().Unmap())
	}}
	c, err := d.DialContext(ctx, network, addr)
	if err != nil && ctx.Err() == nil && !errors.As(err, new(refusal)) {
		// Chromium says only that the tunnel failed.
		_ = p.refuse(host + ": " + reason(err))
	}
	return c, err
}

// own is a connection to a port of the agent's machine. The way into a sandbox
// is there also when nothing listens at its end: it's closed without a word.
type own struct {
	net.Conn
	silent func() error
	heard  atomic.Bool
}

func (c *own) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.heard.Store(true)
	}
	return n, c.why(err)
}

func (c *own) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	return n, c.why(err)
}

func (c *own) why(err error) error {
	if err == nil || c.heard.Load() || errors.Is(err, net.ErrClosed) {
		return err
	}
	return c.silent()
}

func (c *own) CloseWrite() error {
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return c.Close()
}

// reason is why a host couldn't be connected to, without its addresses.
func reason(err error) string {
	if dns, ok := errors.AsType[*net.DNSError](err); ok {
		return dns.Err
	}
	if n, ok := errors.AsType[net.Error](err); ok && n.Timeout() {
		return "no answer"
	}
	for err2 := err; err2 != nil; err2 = errors.Unwrap(err2) {
		err = err2
	}
	return err.Error()
}

// leads says whether host may be the address it leads to.
func (p *Proxy) leads(rule Rule, host string, at netip.Addr) error {
	switch {
	case rule.Here:
	case at.IsLoopback() || at.IsUnspecified():
		return p.refuse(host + " leads to the user's own computer")
	case rule.Far && (at.IsPrivate() || at.IsLinkLocalUnicast() || cgnat.Contains(at)):
		return p.refuse(host + " is in the network of the user's computer, not in yours")
	case at.IsLinkLocalUnicast() && !rule.names(at.String()):
		return p.refuse(host + " leads to an address of the user's computer")
	}
	return nil
}

// cgnat is what providers and VPNs use inside.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func (r Rule) names(host string) bool { return swapproxy.Allowed(r.Hosts, host) }

// Check says why a host may not be reached, nil if it may.
func (r Rule) Check(host string) error {
	if Local(host) || r.Any || r.names(host) {
		return nil
	}
	return fmt.Errorf("%s isn't among the hosts this agent may reach (only the user can add it, in the agent's settings)", host)
}

// Local says whether host is the machine itself.
func Local(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	at, err := netip.ParseAddr(host)
	return err == nil && (at.Unmap().IsLoopback() || at.IsUnspecified())
}
