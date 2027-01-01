// Package swapproxy is the credential swap for agents without isolation:
// the same thing smolvm's egress proxy does for a VM, on the host.
//
// The agent's harness holds a placeholder instead of its credential and
// reaches the internet through this proxy (HTTPS_PROXY on loopback). For
// the hosts a binding names, the proxy terminates TLS with its own
// name-constrained CA (which only the agent's processes trust), replaces
// the placeholder in the request headers with the secret, read from its
// host-only file on every request, and re-originates TLS upstream. Every
// other connection is spliced through untouched. The secret never enters
// the agent's environment, so it can rotate under a running harness.
//
// A WebSocket is a request like any other until its 101: the upgrade's
// headers are swapped, then the socket is relayed both ways, its messages
// untouched. A binding may limit its secret to some paths on a host
// (BindRoutes), and the proxy may answer some host and path itself
// (Serve), so a request there never leaves the machine.
//
// Nothing here is harness-specific: a binding is an id, the hosts (and
// paths), the secret file and the placeholder's look.
package swapproxy

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/sys"
)

// Binding is one credential the proxy swaps in.
type Binding struct {
	ID          string `json:"id"`          // e.g. <harness>-login, <harness>-key/backend
	Placeholder string `json:"placeholder"` // what the harness holds
	// Earlier are placeholders it had with another prefix: an agent started
	// with one still holds it.
	Earlier []string `json:"earlier,omitempty"`
	Hosts   []string `json:"hosts"` // where the secret may go
	File    string   `json:"file"`  // the secret, host-only (0600)
	// Paths limits the secret, on a host named here, to these paths and
	// what's under them. A host not named here: any path.
	Paths map[string][]string `json:"paths,omitempty"`
}

// Route is a host a binding's secret may go to, and on it the paths: each
// one and everything under it ("/v1/" or "/v1" both cover /v1/x but not
// /v1x). No paths: any.
type Route struct {
	Host  string
	Paths []string
}

// RoutesOf is the routes for hosts, each limited to its paths in paths
// (a host it doesn't name: any path).
func RoutesOf(hosts []string, paths map[string][]string) []Route {
	out := make([]Route, len(hosts))
	for i, h := range hosts {
		out[i] = Route{Host: h, Paths: paths[h]}
	}
	return out
}

// in is v's placeholder of b ("": it holds none).
func (b Binding) in(v string) string {
	if strings.Contains(v, b.Placeholder) {
		return b.Placeholder
	}
	for _, ph := range b.Earlier {
		if strings.Contains(v, ph) {
			return ph
		}
	}
	return ""
}

// swap is v with s in place of each of b's placeholders.
func (b Binding) swap(v, s string) string {
	v = strings.ReplaceAll(v, b.Placeholder, s)
	for _, ph := range b.Earlier {
		v = strings.ReplaceAll(v, ph, s)
	}
	return v
}

// placeholder has b use one that starts with prefix: one it has had, else a
// new one.
func (b *Binding) placeholder(prefix string) error {
	fits := func(ph string) bool { return strings.HasPrefix(ph, prefix+"smph") }
	if fits(b.Placeholder) {
		return nil
	}
	var next string
	if i := slices.IndexFunc(b.Earlier, fits); i >= 0 {
		next = b.Earlier[i]
		b.Earlier = slices.Delete(slices.Clone(b.Earlier), i, i+1)
	} else {
		r := make([]byte, 24)
		if _, err := rand.Read(r); err != nil {
			return err
		}
		next = prefix + "smph" + hex.EncodeToString(r)
	}
	if b.Placeholder != "" {
		b.Earlier = append(slices.Clone(b.Earlier), b.Placeholder)
	}
	b.Placeholder = next
	return nil
}

// allows says whether the binding's secret may go to path on host. A
// path limited host takes only a clean path (no "..", "//" or "."
// segments, which the upstream might resolve outside the paths).
func (b Binding) allows(host, p string) bool {
	if !slices.Contains(b.Hosts, host) {
		return false
	}
	ps, limited := b.Paths[host]
	if !limited {
		return true
	}
	return slices.ContainsFunc(ps, func(pat string) bool { return under(p, pat) })
}

// Under says whether p is pat or below it, p being a clean path (one with
// "..", "." or "//" isn't).
func Under(p, pat string) bool { return under(p, pat) }

// under is Under.
func under(p, pat string) bool {
	if !clean(p) {
		return false
	}
	pat = strings.TrimSuffix(pat, "/")
	return pat == "" || p == pat || strings.HasPrefix(p, pat+"/")
}

// clean says whether p is already in canonical form (a trailing slash
// allowed).
func clean(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	c := path.Clean(p)
	return c == p || c+"/" == p
}

// Options configure the proxy.
type Options struct {
	Dir   string   // its state: ca.pem, ca.key, port, bindings.json
	Hosts []string // every host a binding may name (the CA's constraint)
	Log   *slog.Logger
	// UnopenedUser is the proxy user that asks for a tunnel nothing opens
	// or swaps in, and Unopened the only hosts it gets one to
	// (harness.Auth.Unopened).
	UnopenedUser string
	Unopened     []string
	// For tests: how to reach upstream, and which roots to trust there.
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)
	RootCAs *x509.CertPool
}

// Proxy is a running swap proxy.
type Proxy struct {
	o        Options
	ca       *cas
	ln       net.Listener
	token    string // the session token every CONNECT must carry (Proxy-Authorization)
	mu       sync.Mutex
	bindings []Binding
	mitm     *chanListener
	rp       *httputil.ReverseProxy
	local    []local  // Serve's handlers
	unopened []string // Options.Unopened, and Allow's
}

// local is a host and path the proxy answers itself.
type local struct {
	host, path string
	h          http.Handler
	// takes, for an answer (ServeAnswer), says which bindings it answers
	// for: the proxy terminates TLS for its host only while one is bound.
	takes func(id string) bool
}

type ctxKey struct{}

type boundKey struct{}

// Start listens on loopback (the port of the last run, when it's free,
// so agents started then still reach it) until ctx ends.
func Start(ctx context.Context, o Options) (*Proxy, error) {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	c, err := loadCA(o.Dir, o.Hosts)
	if err != nil {
		return nil, fmt.Errorf("swap proxy CA: %w", err)
	}
	p := &Proxy{o: o, ca: c, mitm: newChanListener(), unopened: o.Unopened}
	if p.token, err = loadToken(filepath.Join(o.Dir, "token")); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(p.bindingsFile()); err == nil {
		_ = json.Unmarshal(b, &p.bindings)
	}
	portFile := filepath.Join(o.Dir, "port")
	var ln net.Listener
	if b, err := os.ReadFile(portFile); err == nil {
		if port, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && port > 0 {
			ln, _ = net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		}
	}
	if ln == nil {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			return nil, err
		}
		_ = sys.WriteAtomic(portFile, []byte(strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)+"\n"), 0o600)
	}
	p.ln = ln
	roots := o.RootCAs
	if roots == nil {
		if roots, _ = x509.SystemCertPool(); roots == nil {
			roots = x509.NewCertPool()
		}
	}
	dial := o.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	tr := &http.Transport{
		Proxy:               nil, // straight out: never through the agent's own proxy settings
		DialContext:         dial,
		TLSClientConfig:     &tls.Config{RootCAs: roots},
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			host := pr.In.Context().Value(ctxKey{}).(string)
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "https", host, host
		},
		Transport:      tr,
		FlushInterval:  -1, // streamed responses (SSE) as they come
		ErrorLog:       nil,
		ModifyResponse: scrubResponse,
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(p.serveSwap),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, ctxKey{}, c.(*mitmConn).host)
		},
		ReadHeaderTimeout: 30 * time.Second,
	}
	go srv.Serve(p.mitm)
	go func() {
		<-ctx.Done()
		ln.Close()
		srv.Close()
	}()
	go func() {
		for {
			c, err := listen.Next(ln)
			if err != nil {
				return
			}
			go p.handle(c, nil)
		}
	}()
	o.Log.Info("credential swap proxy listening", "addr", ln.Addr().String())
	return p, nil
}

// URL is the HTTPS_PROXY value. It carries the session token as userinfo,
// so only a process that was given it can use the proxy at all (another
// account on the machine can reach loopback, but not read the agent's
// env file).
func (p *Proxy) URL() string { return "http://agentyard:" + p.token + "@" + p.ln.Addr().String() }

// loadToken reads the proxy's session token, or makes one: 32 random
// bytes, kept across daemon restarts so running agents keep working.
func loadToken(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(b)); len(t) == 64 {
			return t, nil
		}
	}
	r := make([]byte, 32)
	if _, err := rand.Read(r); err != nil {
		return "", err
	}
	t := hex.EncodeToString(r)
	return t, sys.WriteAtomic(path, []byte(t+"\n"), 0o600)
}

// authorized checks a CONNECT's Proxy-Authorization (Basic, any user, the
// token as password; or Bearer), in constant time.
func (p *Proxy) authorized(h string) bool {
	var got string
	switch scheme, rest, _ := strings.Cut(h, " "); strings.ToLower(scheme) {
	case "basic":
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
		if err != nil {
			return false
		}
		_, got, _ = strings.Cut(string(b), ":")
	case "bearer":
		got = strings.TrimSpace(rest)
	default:
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(p.token)) == 1
}

// Allow has the proxy serve more hosts than it was started with: those a
// credential may be swapped in for, and those nothing opens the traffic of.
// What runs already goes on as it was.
func (p *Proxy) Allow(hosts, unopened []string) error {
	if err := p.ca.cover(hosts); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, h := range unopened {
		if !slices.Contains(p.unopened, h) {
			p.unopened = append(slices.Clone(p.unopened), h)
		}
	}
	return nil
}

// CAFile is the interception CA alone (NODE_EXTRA_CA_CERTS).
func (p *Proxy) CAFile() string { return filepath.Join(p.o.Dir, "ca.pem") }

// BundleFile is a trust bundle for SSL_CERT_FILE and its kin, which
// replace the roots rather than add to them: the roots the daemon itself
// was given (its SSL_CERT_FILE, e.g. a company's), the system's, then the
// CA (as nono builds its bundle). Where the system has no such file
// (Windows), its roots are rootsPEM's.
func (p *Proxy) BundleFile() (string, error) {
	var out []byte
	if f := os.Getenv("SSL_CERT_FILE"); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			out = append(append(out, b...), '\n')
		}
	}
	found := false
	for _, f := range systemBundles {
		if b, err := os.ReadFile(f); err == nil {
			out, found = append(append(out, b...), '\n'), true
			break
		}
	}
	if !found {
		out = append(out, rootsPEM()...)
	}
	path := filepath.Join(p.o.Dir, "bundle.pem")
	return path, sys.WriteAtomic(path, append(out, p.ca.pem()...), 0o644)
}

var systemBundles = []string{
	"/etc/ssl/certs/ca-certificates.crt", // Debian, Ubuntu, Alpine
	"/etc/pki/tls/certs/ca-bundle.crt",   // Fedora, RHEL
	"/etc/ssl/ca-bundle.pem",             // openSUSE
	"/etc/ssl/cert.pem",                  // macOS, BSDs
}

// Bind registers a credential and returns its placeholder: the same one as
// before for the same id, file and prefix, so a harness restarted with it
// (or one still running across a daemon restart) keeps working. With other
// hosts or paths than before, every placeholder of it goes where the new
// ones say and nowhere else: its file holds another login now. prefix
// makes the placeholder look like the real thing to a harness that checks
// (a token prefix): the whole placeholder, prefix and all, is what's
// replaced, so the secret goes out exactly as it is in its file.
func (p *Proxy) Bind(id, prefix, file string, hosts []string) (string, error) {
	return p.BindRoutes(id, prefix, file, RoutesOf(hosts, nil))
}

// BindRoutes is Bind with the secret limited to some paths on a host.
// A placeholder sent to a path its binding doesn't cover is refused, as
// one sent to another host is.
func (p *Proxy) BindRoutes(id, prefix, file string, routes []Route) (string, error) {
	var hosts []string
	paths := map[string][]string{}
	anyPath := map[string]bool{}
	for _, r := range routes {
		if !p.ca.covers(r.Host) {
			return "", fmt.Errorf("swap proxy: %s isn't a host credentials may be swapped for", r.Host)
		}
		if !slices.Contains(hosts, r.Host) {
			hosts = append(hosts, r.Host)
		}
		if len(r.Paths) == 0 {
			anyPath[r.Host] = true
		}
		for _, pat := range r.Paths {
			if !clean(pat) {
				return "", fmt.Errorf("swap proxy: %q isn't a clean absolute path", pat)
			}
			if !slices.Contains(paths[r.Host], pat) {
				paths[r.Host] = append(paths[r.Host], pat)
			}
		}
	}
	for h := range anyPath {
		delete(paths, h)
	}
	for _, ps := range paths {
		slices.Sort(ps)
	}
	if len(paths) == 0 {
		paths = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	b, at := Binding{ID: id}, slices.IndexFunc(p.bindings, func(b Binding) bool { return b.ID == id })
	if at >= 0 && p.bindings[at].File == file {
		b = p.bindings[at]
	}
	had := b.Placeholder
	if err := b.placeholder(prefix); err != nil {
		return "", err
	}
	if b.Placeholder == had && slices.Equal(b.Hosts, hosts) && maps.EqualFunc(b.Paths, paths, slices.Equal) {
		return had, nil
	}
	b.Hosts, b.File, b.Paths = hosts, file, paths
	if at >= 0 {
		p.bindings = slices.Delete(p.bindings, at, at+1)
	}
	p.bindings = append(p.bindings, b)
	data, err := json.MarshalIndent(p.bindings, "", "  ")
	if err != nil {
		return "", err
	}
	return b.Placeholder, sys.WriteAtomic(p.bindingsFile(), data, 0o600)
}

// Serve has the proxy answer requests for host at path, or under it, with
// h instead of sending them on: what the daemon can answer for a harness
// without the secret leaving (an account lookup, say). h sees the request
// as the agent sent it, placeholders and all (BindingsOf says whose);
// nothing is swapped in, and its answer isn't scrubbed, so h must not
// write a secret. h nil removes the handler. Handlers aren't saved: a
// restarted daemon registers them again. The longest matching path wins.
func (p *Proxy) Serve(host, at string, h http.Handler) error { return p.serve(host, at, nil, h) }

func (p *Proxy) serve(host, at string, takes func(string) bool, h http.Handler) error {
	if !p.ca.covers(host) {
		return fmt.Errorf("swap proxy: %s isn't a host the proxy may answer for", host)
	}
	if !clean(at) {
		return fmt.Errorf("swap proxy: %q isn't a clean absolute path", at)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.local = slices.DeleteFunc(p.local, func(l local) bool { return l.host == host && l.path == at })
	if h != nil {
		p.local = append(p.local, local{host: host, path: at, h: h, takes: takes})
	}
	return nil
}

// ServeAnswer has the proxy answer requests for host at path, or under
// it, that carry a placeholder of a binding takes accepts: serve gets the
// request (placeholders and all) and that binding's secret, read from its
// file as a swap would, to answer with (it may call upstream itself with
// the secret; its answer isn't scrubbed, so it must not write the
// secret). A request carrying no placeholder there goes upstream as it
// is, and one carrying only other bindings' is refused, as a swap would.
//
// Only while a binding it takes is registered does the proxy terminate
// TLS for host on its account (other clients there, which may not trust
// the proxy's CA, are spliced through otherwise).
func (p *Proxy) ServeAnswer(host, at string, takes func(id string) bool, serve func(w http.ResponseWriter, r *http.Request, secret []byte)) error {
	if takes == nil {
		return errors.New("swap proxy: an answer takes no bindings")
	}
	return p.serve(host, at, takes, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids := BindingsOf(r)
		if len(ids) == 0 {
			p.rp.ServeHTTP(w, r)
			return
		}
		for _, b := range p.snapshot() {
			if !slices.Contains(ids, b.ID) || !takes(b.ID) {
				continue
			}
			secret, err := sys.ReadAtomic(b.File)
			if err != nil || len(strings.TrimSpace(string(secret))) == 0 {
				clear(secret)
				p.o.Log.Warn("credential swap: no secret to answer with", "binding", b.ID, "host", host)
				http.Error(w, "agentyard: the credential for "+b.ID+" isn't available on this machine now", http.StatusBadGateway)
				return
			}
			s := []byte(strings.TrimSpace(string(secret)))
			clear(secret)
			defer clear(s)
			serve(w, r, s)
			return
		}
		p.o.Log.Warn("credential swap: refused a placeholder sent where it isn't for", "bindings", ids, "host", host, "path", r.URL.Path)
		http.Error(w, "agentyard: that credential isn't for "+host, http.StatusForbidden)
	}))
}

// BindingsOf is, for a handler given to Serve, the ids of the bindings
// whose placeholders the request carries in its headers.
func BindingsOf(r *http.Request) []string {
	ids, _ := r.Context().Value(boundKey{}).([]string)
	return ids
}

// handler is Serve's handler for a request to host at p, or nil.
func (p *Proxy) handler(host, at string) http.Handler {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *local
	for i, l := range p.local {
		if l.host == host && under(at, l.path) && (best == nil || len(l.path) > len(best.path)) {
			best = &p.local[i]
		}
	}
	if best == nil {
		return nil
	}
	return best.h
}

func (p *Proxy) bindingsFile() string { return filepath.Join(p.o.Dir, "bindings.json") }

// Saved is the ids of the bindings a proxy with dir registered, which
// outlive it: agents still running may hold their placeholders. None: no
// proxy ran there, or it bound nothing.
func Saved(dir string) []string {
	b, err := os.ReadFile(filepath.Join(dir, "bindings.json"))
	if err != nil {
		return nil
	}
	var bs []Binding
	if json.Unmarshal(b, &bs) != nil {
		return nil
	}
	var ids []string
	for _, x := range bs {
		ids = append(ids, x.ID)
	}
	return ids
}

func (p *Proxy) snapshot() []Binding {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.bindings)
}

// swaps says whether the proxy terminates TLS for host: some binding
// names it, or the proxy answers something there itself.
func (p *Proxy) swaps(host string) bool {
	bs := p.snapshot()
	for _, b := range bs {
		if slices.Contains(b.Hosts, host) {
			return true
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.local, func(l local) bool {
		return l.host == host && (l.takes == nil || slices.ContainsFunc(bs, func(b Binding) bool { return l.takes(b.ID) }))
	})
}

// ServeConn serves one proxy connection that came some other way than
// its loopback port: a dev container's relay, which only that agent's
// processes reach, so no session token is asked for. It may CONNECT only
// to the hosts in allow (exact names, or *.example.com for any name under
// it); anything else is refused with 403.
func (p *Proxy) ServeConn(c net.Conn, allow []string) {
	if allow == nil {
		allow = []string{}
	}
	p.handle(c, allow)
}

// Allowed reports whether host is in an allowlist (ServeConn's).
func Allowed(allow []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, a := range allow {
		a = strings.ToLower(a)
		if a == host || strings.HasPrefix(a, "*.") && strings.HasSuffix(host, a[1:]) {
			return true
		}
	}
	return false
}

// handle serves one connection. allow nil: the loopback port, which needs
// the session token and reaches any host; otherwise ServeConn's.
func (p *Proxy) handle(c net.Conn, allow []string) {
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	req, err := http.ReadRequest(br)
	if err != nil {
		c.Close()
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if allow == nil && !p.authorized(req.Header.Get("Proxy-Authorization")) {
		fmt.Fprintf(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"agentyard\"\r\nContent-Length: 0\r\n\r\n")
		c.Close()
		return
	}
	if req.Method != http.MethodConnect {
		// Plain http:// through a proxy: there's nothing to swap there
		// (a secret never goes over cleartext), so refuse it.
		fmt.Fprintf(c, "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\nX-Agentyard: only CONNECT (https)\r\n\r\n")
		c.Close()
		return
	}
	host, port, err := net.SplitHostPort(req.Host)
	if err != nil {
		host, port = req.Host, "443"
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if allow != nil && !Allowed(allow, host) {
		p.o.Log.Info("egress refused: not on the agent's allowlist", "host", host)
		fmt.Fprintf(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nX-Agentyard: %s isn't on this agent's network allowlist\r\n\r\n", host)
		c.Close()
		return
	}
	var raw net.Conn = c
	if br.Buffered() > 0 {
		raw = &bufConn{Conn: c, r: br}
	}
	if u := p.o.UnopenedUser; u != "" && proxyUser(req.Header.Get("Proxy-Authorization")) == u {
		p.mu.Lock()
		unopened := p.unopened
		p.mu.Unlock()
		Tunnel(raw, host, port, unopened, p.o.Dial, p.o.Log)
		return
	}
	if port == "443" && p.swaps(host) {
		fmt.Fprintf(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
		tc := tls.Server(raw, &tls.Config{
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return p.ca.leaf(host) },
			NextProtos:     []string{"http/1.1"},
		})
		p.mitm.ch <- &mitmConn{Conn: tc, host: host}
		return
	}
	p.o.Log.Debug("swap proxy: passed through", "host", host, "port", port)
	up, err := dialer(p.o.Dial)(context.Background(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		p.o.Log.Info("swap proxy: couldn't connect", "host", host, "port", port, "error", err.Error())
		fmt.Fprintf(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		c.Close()
		return
	}
	fmt.Fprintf(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
	splice(c, raw, up)
	c.Close()
	up.Close()
}

// serveSwap replaces each binding's placeholder in the headers of a
// request to one of its hosts (and paths), then sends it on; a WebSocket
// upgrade the same, then the socket both ways. A placeholder of a binding
// for other hosts or paths is refused, not sent: it's a mistake, or a
// probe. A request Serve answers never leaves.
//
// Each one's outcome is logged (method, host, path and status; never its
// query, headers or body): an error status at info, so why a harness
// complained can be read there, any other at debug.
func (p *Proxy) serveSwap(w http.ResponseWriter, r *http.Request) {
	host := r.Context().Value(ctxKey{}).(string)
	sw := &statusWriter{ResponseWriter: w}
	w = sw
	defer func(method, path string) {
		level := slog.LevelDebug
		if sw.status >= 400 {
			level = slog.LevelInfo
		}
		p.o.Log.Log(context.Background(), level, "swap proxy: request", "method", method, "host", host, "path", path, "status", sw.status)
	}(r.Method, r.URL.Path)
	reqHost := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		reqHost = h
	}
	if reqHost != host {
		http.Error(w, "agentyard: Host "+reqHost+" isn't the tunnel's "+host, http.StatusForbidden)
		return
	}
	type hit struct {
		b     Binding
		names []string
	}
	var hits []hit
	var ids []string
	for _, b := range p.snapshot() {
		var names []string
		for name, vs := range r.Header {
			if slices.ContainsFunc(vs, func(v string) bool { return b.in(v) != "" }) {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			hits = append(hits, hit{b, names})
			ids = append(ids, b.ID)
		}
	}
	if h := p.handler(host, r.URL.Path); h != nil {
		p.o.Log.Debug("credential swap: answered here", "host", host, "path", r.URL.Path, "bindings", ids)
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), boundKey{}, ids)))
		return
	}
	var pairs [][2]string // secret → placeholder, for the response's scrub
	for _, x := range hits {
		b := x.b
		if !b.allows(host, r.URL.Path) {
			where := host
			if slices.Contains(b.Hosts, host) {
				where += " at that path"
			}
			p.o.Log.Warn("credential swap: refused a placeholder sent where it isn't for", "binding", b.ID, "host", host, "path", r.URL.Path)
			http.Error(w, "agentyard: that credential isn't for "+where, http.StatusForbidden)
			return
		}
		secret, err := sys.ReadAtomic(b.File)
		if err != nil || len(strings.TrimSpace(string(secret))) == 0 {
			clear(secret)
			p.o.Log.Warn("credential swap: no secret to swap in", "binding", b.ID, "host", host)
			http.Error(w, "agentyard: the credential for "+b.ID+" isn't available on this machine now", http.StatusBadGateway)
			return
		}
		s := strings.TrimSpace(string(secret))
		clear(secret)
		held := b.Placeholder // the one it sent, for the answer
		for _, name := range x.names {
			vs := r.Header[name]
			for i, v := range vs {
				if ph := b.in(v); ph != "" {
					held, vs[i] = ph, b.swap(v, s)
				}
			}
		}
		pairs = append(pairs, [2]string{s, held})
	}
	if len(pairs) > 0 {
		p.o.Log.Debug("credential swap", "host", host, "path", r.URL.Path, "bindings", ids)
		// A body the scrub can read: with no Accept-Encoding the transport
		// asks for gzip itself and hands back the decompressed body.
		r.Header.Del("Accept-Encoding")
		r = r.WithContext(context.WithValue(r.Context(), scrubKey{}, pairs))
	}
	if len(hits) > 0 && r.Header.Get("Upgrade") != "" {
		ctx, end := context.WithCancel(r.Context())
		defer end()
		var files []string
		for _, x := range hits {
			files = append(files, x.b.File)
		}
		go func() {
			defer end()
			whileThere(ctx, files)
		}()
		r = r.WithContext(ctx)
	}
	p.rp.ServeHTTP(w, r)
}

// lookEvery is how often an open socket's credentials are looked for.
var lookEvery = 2 * time.Second

// whileThere returns once ctx ends or one of files is gone: a socket stays
// open for as long as a harness likes, and a login that was taken away, by
// its machine's user or another's, ends with it.
func whileThere(ctx context.Context, files []string) {
	t := time.NewTicker(lookEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, f := range files {
				if _, err := os.Stat(f); errors.Is(err, fs.ErrNotExist) {
					return
				}
			}
		}
	}
}

// StatusWriter is a response that notes the status it got, for a log.
type StatusWriter struct{ statusWriter }

// NewStatusWriter wraps w.
func NewStatusWriter(w http.ResponseWriter) *StatusWriter {
	return &StatusWriter{statusWriter{ResponseWriter: w}}
}

// Status is the status written so far (0: none yet).
func (w *StatusWriter) Status() int { return w.status }

// statusWriter notes the status a request got.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status < 200 { // an informational one isn't the answer
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status < 200 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Hijack is a WebSocket's: the reverse proxy writes its 101 on the socket.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.status = http.StatusSwitchingProtocols
	}
	return c, rw, err
}

// Unwrap gives http.ResponseController the rest (Flush).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

type mitmConn struct {
	net.Conn
	host string
}

type chanListener struct {
	ch   chan net.Conn
	once sync.Once
	done chan struct{}
}

func newChanListener() *chanListener {
	return &chanListener{ch: make(chan net.Conn, 16), done: make(chan struct{})}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
