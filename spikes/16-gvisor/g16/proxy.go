package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The egress proxy runs on the host, outside the sandbox, and listens on a
// Unix socket that is the sandbox's only way out. It accepts CONNECT for
// allowlisted hosts only. For swap hosts it terminates TLS with its own CA,
// replaces the placeholder in Authorization / x-api-key with the real token
// (re-read from a host-only file on every request, like smolvm) and
// re-originates TLS upstream. Everything else is spliced through untouched.

type proxy struct {
	allow       []string
	swap        map[string]bool
	placeholder string
	tokenFile   string
	resolve     map[string]string
	ports       map[string]bool
	leaves      *leafCache
	logMu       sync.Mutex
	logW        io.Writer
	connID      atomic.Int64
	mitm        *chanListener
}

type ctxKey struct{}

type connInfo struct {
	id   int64
	host string // CONNECT target host, no port
}

func cmdProxy(args []string) error {
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	listen := fs.String("listen", "", "unix:/path or tcp:host:port (repeatable via comma)")
	allow := fs.String("allow", "", "comma list of allowed hosts (exact, or *.suffix)")
	swap := fs.String("swap", "", "comma list of hosts whose TLS is terminated for the token swap")
	placeholder := fs.String("placeholder", "", "the placeholder the sandbox holds")
	tokenFile := fs.String("token-file", "", "host-only file holding the real token, read per request")
	caDir := fs.String("ca", "", "dir with ca.pem/ca.key")
	resolve := fs.String("resolve", "", "comma list host=ip:port overrides (for the fake upstream)")
	upCA := fs.String("upstream-ca", "", "extra PEM roots for upstream TLS")
	ports := fs.String("ports", "443", "allowed CONNECT ports")
	logPath := fs.String("log", "", "JSON-lines log file (default stderr)")
	fs.Parse(args)

	p := &proxy{swap: map[string]bool{}, resolve: map[string]string{}, ports: map[string]bool{}, placeholder: *placeholder, tokenFile: *tokenFile, logW: os.Stderr}
	for _, h := range splitList(*allow) {
		p.allow = append(p.allow, strings.ToLower(h))
	}
	for _, h := range splitList(*swap) {
		p.swap[strings.ToLower(h)] = true
	}
	for _, kv := range splitList(*resolve) {
		k, v, _ := strings.Cut(kv, "=")
		p.resolve[strings.ToLower(k)] = v
	}
	for _, pt := range splitList(*ports) {
		p.ports[pt] = true
	}
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		p.logW = f
	}
	if len(p.swap) > 0 {
		lc, err := loadCA(*caDir)
		if err != nil {
			return err
		}
		p.leaves = lc
	}
	roots, _ := x509.SystemCertPool()
	if roots == nil {
		roots = x509.NewCertPool()
	}
	if *upCA != "" {
		b, err := os.ReadFile(*upCA)
		if err != nil {
			return err
		}
		roots.AppendCertsFromPEM(b)
	}
	tr := &http.Transport{
		DialContext:         p.dialUpstream,
		TLSClientConfig:     &tls.Config{RootCAs: roots},
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			ci := pr.In.Context().Value(ctxKey{}).(*connInfo)
			pr.Out.URL.Scheme = "https"
			pr.Out.URL.Host = ci.host
			pr.Out.Host = ci.host
		},
		Transport:     tr,
		FlushInterval: -1,
		ErrorLog:      nil,
	}
	p.mitm = newChanListener()
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p.serveMITM(w, r, rp) }),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, ctxKey{}, c.(*mitmConn).info)
		},
		ReadHeaderTimeout: 30 * time.Second,
	}
	go srv.Serve(p.mitm)

	var wg sync.WaitGroup
	for _, l := range splitList(*listen) {
		network, addr, _ := strings.Cut(l, ":")
		if network == "unix" {
			os.Remove(addr)
		}
		ln, err := net.Listen(network, addr)
		if err != nil {
			return err
		}
		if network == "unix" {
			os.Chmod(addr, 0o600)
		}
		p.log(map[string]any{"event": "listen", "addr": l, "allow": p.allow, "swap": *swap})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go p.handle(c)
			}
		}()
	}
	wg.Wait()
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func (p *proxy) log(m map[string]any) {
	m["t"] = time.Now().UTC().Format("15:04:05.000")
	b, _ := json.Marshal(m)
	p.logMu.Lock()
	p.logW.Write(append(b, '\n'))
	p.logMu.Unlock()
}

func (p *proxy) allowed(host string) bool {
	for _, a := range p.allow {
		if a == host || (strings.HasPrefix(a, "*.") && strings.HasSuffix(host, a[1:])) {
			return true
		}
	}
	return false
}

func (p *proxy) dialUpstream(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, _ := net.SplitHostPort(addr)
	if r, ok := p.resolve[strings.ToLower(host)]; ok {
		addr = r
	} else {
		addr = net.JoinHostPort(host, port)
	}
	var d net.Dialer
	d.Timeout = 10 * time.Second
	return d.DialContext(ctx, "tcp", addr)
}

func (p *proxy) handle(c net.Conn) {
	id := p.connID.Add(1)
	br := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(30 * time.Second))
	req, err := http.ReadRequest(br)
	if err != nil {
		p.log(map[string]any{"event": "bad-request", "conn": id, "err": err.Error()})
		c.Close()
		return
	}
	c.SetReadDeadline(time.Time{})
	if req.Method != http.MethodConnect {
		p.log(map[string]any{"event": "deny", "conn": id, "why": "not CONNECT", "method": req.Method, "url": req.URL.String()})
		fmt.Fprintf(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nX-Agentyard-Denied: only CONNECT\r\n\r\n")
		c.Close()
		return
	}
	host, port, err := net.SplitHostPort(req.Host)
	if err != nil {
		host, port = req.Host, "443"
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !p.allowed(host) || !p.ports[port] {
		p.log(map[string]any{"event": "deny", "conn": id, "host": host, "port": port})
		fmt.Fprintf(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nX-Agentyard-Denied: %s\r\n\r\n", host)
		c.Close()
		return
	}
	if p.swap[host] {
		p.log(map[string]any{"event": "connect", "conn": id, "host": host, "mode": "mitm"})
		fmt.Fprintf(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
		var raw net.Conn = c
		if br.Buffered() > 0 {
			raw = &bufConn{Conn: c, r: br}
		}
		tc := tls.Server(raw, &tls.Config{
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return p.leaves.get(host) },
			NextProtos:     []string{"http/1.1"},
		})
		p.mitm.ch <- &mitmConn{Conn: tc, info: &connInfo{id: id, host: host}}
		return
	}
	up, err := p.dialUpstream(context.Background(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		p.log(map[string]any{"event": "upstream-error", "conn": id, "host": host, "err": err.Error()})
		fmt.Fprintf(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		c.Close()
		return
	}
	p.log(map[string]any{"event": "connect", "conn": id, "host": host, "mode": "splice", "upstream": up.RemoteAddr().String()})
	fmt.Fprintf(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
	var n1, n2 int64
	done := make(chan struct{})
	go func() {
		n1, _ = io.Copy(up, br)
		if tc, ok := up.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		close(done)
	}()
	n2, _ = io.Copy(c, up)
	<-done
	c.Close()
	up.Close()
	p.log(map[string]any{"event": "close", "conn": id, "host": host, "up_bytes": n1, "down_bytes": n2})
}

// serveMITM swaps the placeholder in the two auth headers, refuses requests
// that carry some other placeholder or whose Host differs from the CONNECT
// target, then proxies.
func (p *proxy) serveMITM(w http.ResponseWriter, r *http.Request, rp *httputil.ReverseProxy) {
	ci := r.Context().Value(ctxKey{}).(*connInfo)
	reqHost := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		reqHost = h
	}
	entry := map[string]any{"event": "request", "conn": ci.id, "host": ci.host, "method": r.Method, "path": r.URL.Path}
	if reqHost != ci.host {
		entry["deny"] = "Host header " + reqHost + " != CONNECT " + ci.host
		p.log(entry)
		http.Error(w, "host mismatch", http.StatusForbidden)
		return
	}
	var swapped []string
	for _, hn := range []string{"Authorization", "X-Api-Key"} {
		v := r.Header.Get(hn)
		if v == "" {
			continue
		}
		if p.placeholder != "" && strings.Contains(v, p.placeholder) {
			tok, err := os.ReadFile(p.tokenFile)
			if err != nil {
				entry["deny"] = "token file: " + err.Error()
				p.log(entry)
				http.Error(w, "agentyard: credential unavailable", http.StatusBadGateway)
				return
			}
			r.Header.Set(hn, strings.ReplaceAll(v, p.placeholder, strings.TrimSpace(string(tok))))
			swapped = append(swapped, strings.ToLower(hn))
		} else if strings.Contains(v, "SMOL_PLACEHOLDER_") {
			entry["deny"] = "unknown placeholder in " + hn
			p.log(entry)
			http.Error(w, "agentyard: unknown placeholder", http.StatusForbidden)
			return
		}
	}
	// A placeholder anywhere else (query, other headers) is not swapped: say so.
	if p.placeholder != "" && strings.Contains(r.URL.RawQuery, p.placeholder) {
		entry["note"] = "placeholder in query left as is"
	}
	entry["swapped"] = swapped
	sw := &statusWriter{ResponseWriter: w}
	start := time.Now()
	rp.ServeHTTP(sw, r)
	entry["status"] = sw.code
	entry["ms"] = time.Since(start).Milliseconds()
	p.log(entry)
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufConn) Read(p []byte) (int, error) { return b.r.Read(p) }

type mitmConn struct {
	net.Conn
	info *connInfo
}

type chanListener struct{ ch chan net.Conn }

func newChanListener() *chanListener              { return &chanListener{ch: make(chan net.Conn, 16)} }
func (l *chanListener) Accept() (net.Conn, error) { return <-l.ch, nil }
func (l *chanListener) Close() error              { return nil }
func (l *chanListener) Addr() net.Addr            { return &net.UnixAddr{Name: "mitm", Net: "unix"} }
