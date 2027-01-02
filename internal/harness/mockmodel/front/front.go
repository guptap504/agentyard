// Package front plays every model provider at once, for trying the whole
// agentyard with no account: agents, their sandboxes, the swap proxy and the
// logins are all as they always are, and only the providers aren't
// themselves. It's an HTTPS server for the providers' hosts, with a
// certificate authority made here, whose models are mockmodel's; and on the
// same port a proxy (CONNECT), so a program that takes HTTPS_PROXY reaches
// them with no name server. A host gets a tunnel to itself only when Pass
// says so; else, if it isn't a provider's, it's refused and logged, so
// nothing asks the internet unseen.
//
// A request without one of Keys (the fake keys of the machine's logins) is
// refused with a 401, so a placeholder that isn't swapped shows. <dir>/log
// has a line for each request (the host, the path, the answer's status) and
// for each question to a model, with the key's name, never a key;
// <dir>/body.<name> is its last one. A model answers "ping-one" with "pong
// one", "slow-one" after six seconds, "peers-please" with a2a_list_peers, "ask-<peer>" with a waiting
// a2a_send_task to it, a task "[a2a · … · task t-N]" with a2a_reply, and
// "refuse-<status>" with that status.
package front

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/klauspost/compress/zstd"
)

// service is what one harness asks (harness.Check), with the hosts it asks.
type service struct {
	harness.Check
	hosts []string // one that starts with a dot is every name under it
}

// services are those of every harness there is.
func services() []service {
	var out []service
	for _, a := range harness.All() {
		c := a.Info().Check
		out = append(out, service{Check: c, hosts: slices.Concat(a.Auth().SwapHosts, c.Hosts)})
	}
	return out
}

func (s service) at(host string) bool {
	return slices.ContainsFunc(s.hosts, func(h string) bool { return h != "" && (h == host || h[0] == '.' && strings.HasSuffix(host, h)) })
}

// Played says that host is one a harness asks (harness.Auth.SwapHosts, and
// Check.Hosts). After Start.
func (f *Front) Played(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return slices.ContainsFunc(f.services, func(s service) bool { return s.at(host) })
}

// Front is the stand-in, serving on any number of listeners (Serve).
type Front struct {
	// Dir has its CA (ca.pem), its log and the last question to each model.
	Dir string
	// Keys are the logins' fake keys, with a name each: a harness's, and
	// what tells it from its others after a dot.
	Keys map[string]string
	// Placeholder, if set, is the secret that smolvm would send to host in
	// place of a VM's placeholder, "" if it knows of none: smolvm does so only
	// on a VM's direct way to a provider, not on its way here.
	Placeholder func(host, placeholder string) string
	// Ended says that a login has ended: its key is refused like a wrong one.
	Ended func(name string) bool
	// Peers are the agents that "ask-<peer>" sends a task to.
	Peers []string
	// Pass, when set, is which hosts the proxy tunnels to, played or not.
	Pass func(host string) bool
	// Before, when set, gets every request first: it may keep one waiting.
	Before func(*http.Request)

	services []service
	models   map[string]*httputil.ReverseProxy // by the key's name
	asks     map[string]*mockmodel.Server
	certs    func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	mu       sync.Mutex
	out      *os.File
}

// Start makes the CA and the models. Call it once, before Serve.
func (f *Front) Start() error {
	f.services = services()
	var offers []string
	for _, s := range f.services {
		offers = append(offers, s.Models...)
	}
	f.models, f.asks = map[string]*httputil.ReverseProxy{}, map[string]*mockmodel.Server{}
	for _, name := range f.Keys { // a model each: one's turns aren't another's
		if f.models[name] != nil {
			continue
		}
		turns := script(checkOf(name), f.Peers)
		turns.Models = offers
		mm, err := mockmodel.Listen("127.0.0.1:0", turns)
		if err != nil {
			return err
		}
		mu, _ := url.Parse(mm.URL())
		to := httputil.NewSingleHostReverseProxy(mu)
		to.FlushInterval = -1
		f.models[name], f.asks[name] = to, mm
		go f.asked(name, mm, f.Dir)
	}
	var err error
	if f.out, err = os.OpenFile(filepath.Join(f.Dir, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		return err
	}
	f.certs, err = authority(f.Dir, f.Played)
	return err
}

// Asked are the questions to the model of the login named name so far.
func (f *Front) Asked(name string) []mockmodel.Request { return f.asks[name].Requests() }

// Serve takes ln's connections until it closes: TLS, as the provider its
// client names, or a proxy's CONNECT.
func (f *Front) Serve(ln net.Listener) error {
	inner := &conns{addr: ln.Addr(), c: make(chan net.Conn), done: make(chan struct{})}
	srv := &http.Server{Handler: f, TLSConfig: &tls.Config{GetCertificate: f.certs, NextProtos: []string{"http/1.1"}},
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){}, ErrorLog: nil}
	go srv.ServeTLS(inner, "", "")
	defer srv.Close()
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go f.take(c, inner)
	}
}

func (f *Front) take(c net.Conn, inner *conns) {
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	b := &peeked{Conn: c, r: bufio.NewReader(c)}
	first, err := b.r.Peek(1)
	if err != nil {
		c.Close()
		return
	}
	if first[0] != 0x16 { // not a TLS hello: a proxy's client
		r, err := http.ReadRequest(b.r)
		if err != nil {
			c.Close()
			return
		}
		host, _, _ := net.SplitHostPort(r.Host)
		switch {
		case r.Method != http.MethodConnect:
			f.line(time.Now(), "REFUSED %s %s%s", r.Method, r.Host, r.URL.Path)
			fmt.Fprint(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
			c.Close()
			return
		case f.Pass != nil && f.Pass(host):
			f.line(time.Now(), "PASSED %s", r.Host)
			up, err := net.DialTimeout("tcp", r.Host, 20*time.Second)
			if err != nil {
				fmt.Fprint(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
				c.Close()
				return
			}
			_ = c.SetReadDeadline(time.Time{})
			fmt.Fprint(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
			go func() { _, _ = io.Copy(up, b); up.Close() }()
			_, _ = io.Copy(c, up)
			c.Close()
			up.Close()
			return
		case f.Played(host):
			fmt.Fprint(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
		default:
			f.line(time.Now(), "REFUSED %s", r.Host)
			fmt.Fprint(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
			c.Close()
			return
		}
	}
	_ = c.SetReadDeadline(time.Time{})
	select {
	case inner.c <- b:
	case <-inner.done:
		c.Close()
	}
}

// peeked is a connection whose first bytes were looked at.
type peeked struct {
	net.Conn
	r *bufio.Reader
}

func (p *peeked) Read(b []byte) (int, error) { return p.r.Read(b) }

// conns are the connections take passes on, as a listener.
type conns struct {
	addr net.Addr
	c    chan net.Conn
	once sync.Once
	done chan struct{}
}

func (l *conns) Accept() (net.Conn, error) {
	select {
	case c := <-l.c:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *conns) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *conns) Addr() net.Addr { return l.addr }

// checkOf is the harness's whose login is named name.
func checkOf(name string) harness.Check {
	n, _, _ := strings.Cut(name, ".")
	if a, ok := harness.Get(n); ok {
		return a.Info().Check
	}
	return harness.Check{}
}

func script(of harness.Check, peers []string) mockmodel.Script {
	// A turn is for the first peer its words fit, and "ask-web@far" has
	// "ask-web" in it: the longer name is looked at first.
	peers = slices.Clone(peers)
	slices.SortStableFunc(peers, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	args := func(a map[string]any) map[string]any {
		for k, v := range of.Args { // one harness wants them, and others refuse them
			a[k] = v
		}
		return a
	}
	var t []mockmodel.Turn
	for range 60 {
		for _, s := range []int{401, 402, 403, 429, 500} {
			t = append(t, mockmodel.Turn{Status: s, Text: fmt.Sprintf("mockfront refuses with %d", s), Match: fmt.Sprintf("refuse-%d", s)})
		}
	}
	for range 500 { // agents that are started over and over are each asked
		t = append(t, mockmodel.Say("pong one").On("ping-one"))
	}
	for range 20 {
		t = append(t, mockmodel.Say("42").On("19 plus 23"),
			mockmodel.Say("slow one").On("slow-one").After(6*time.Second),
			mockmodel.Call("a2a_list_peers", args(map[string]any{})).On("peers-please"), mockmodel.Say("peers listed").On("peers-please"))
		for _, p := range peers {
			t = append(t, mockmodel.Call("a2a_send_task", args(map[string]any{"peer": p, "message": "hello from a peer", "wait": true})).On("ask-"+p), mockmodel.Say("asked "+p).On("ask-"+p))
		}
	}
	for range 5 {
		for n := 400; n > 0; n-- { // the last one asked: a refused one before it is still in the conversation
			id := fmt.Sprintf("t-%d", n)
			t = append(t, mockmodel.Call("a2a_reply", args(map[string]any{"task_id": id, "summary": "done " + id})).On("task "+id+"]"), mockmodel.Say("replied "+id).On("task "+id+"]"))
		}
	}
	return mockmodel.Script{Turns: t, Default: mockmodel.Say("mock reply"), WebSocket: true}
}

type status struct {
	http.ResponseWriter
	code int
}

func (s *status) WriteHeader(c int)           { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *status) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.Before != nil {
		f.Before(r)
	}
	st := &status{ResponseWriter: w, code: 200}
	key := f.key(r)
	start := time.Now()
	f.serve(st, r, key)
	f.line(start, "%d %s %s%s key=%s", st.code, r.Method, r.Host, r.URL.Path, key)
}

func (f *Front) line(at time.Time, format string, a ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fmt.Fprintf(f.out, "%s "+format+"\n", append([]any{at.Format("15:04:05")}, a...)...)
}

// asked logs what a login's model was asked, each request on a WebSocket
// too, and keeps the last request's body in dir.
func (f *Front) asked(name string, mm *mockmodel.Server, dir string) {
	for seen := 0; ; time.Sleep(200 * time.Millisecond) {
		for _, q := range mm.Requests()[seen:] {
			if time.Since(q.Time) < 500*time.Millisecond {
				break // its turn may not be picked yet
			}
			seen++
			if q.Turn == mockmodel.TurnNone {
				continue
			}
			var results strings.Builder
			for _, t := range q.ToolResults {
				results.WriteString(fmt.Sprintf(" result=%q", tail(t.Content, 900)))
			}
			if q.ToolCalled != "" && !slices.ContainsFunc(q.Tools, func(t string) bool { return strings.HasSuffix(t, q.ToolCalled) }) {
				results.WriteString(" not among its tools: " + strings.Join(q.Tools, " "))
			}
			f.line(q.Time, "MODEL key=%s api=%s model=%s turn=%d tools=%d called=%s asked=%q%s", name, q.API, q.Model, q.Turn, len(q.Tools), q.ToolCalled, tail(q.UserText, 90), results.String())
			_ = os.WriteFile(filepath.Join(dir, "body."+name), q.Body, 0o600)
		}
	}
}

func tail(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return "…" + string(r[len(r)-n:])
	}
	return s
}

// key is the name of the key r carries: "none", or "WRONG" for one that
// is no login's (a placeholder).
func (f *Front) key(r *http.Request) string {
	h := r.Header
	_, bearer, _ := strings.Cut(h.Get("Authorization"), " ")
	for _, v := range []string{bearer, h.Get("X-Api-Key"), h.Get("X-Goog-Api-Key"), r.URL.Query().Get("key")} {
		if v == "" {
			continue
		}
		if f.Ended != nil && f.Ended(f.Keys[v]) {
			return "WRONG"
		}
		if n, ok := f.Keys[v]; ok {
			return n
		}
		if f.Placeholder != nil {
			if n, ok := f.Keys[f.Placeholder(r.Host, v)]; ok {
				return n
			}
		}
		return "WRONG"
	}
	return "none"
}

func (f *Front) serve(w http.ResponseWriter, r *http.Request, key string) {
	js := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	if a := f.answer(r, key != "WRONG" && key != "none"); a != nil {
		w.Header().Set("Content-Type", "application/json")
		for k, v := range a.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(cmp.Or(a.Status, 200))
		_, _ = io.WriteString(w, a.Body)
		return
	}
	if key == "WRONG" || key == "none" {
		js(401, map[string]any{"type": "error", "message": "mockfront: not a login's key", "error": map[string]any{"type": "authentication_error", "message": "mockfront: not a login's key"}})
		return
	}
	if r.Header.Get("Content-Encoding") == "zstd" {
		d, err := zstd.NewReader(r.Body)
		if err != nil {
			js(400, map[string]any{"message": "bad zstd"})
			return
		}
		defer d.Close()
		b, _ := io.ReadAll(d)
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		r.Header.Del("Content-Encoding")
		r.Header.Set("Content-Length", fmt.Sprint(len(b)))
	}
	f.models[key].ServeHTTP(w, r)
}

// answer is what the service at r's host says to it by itself, as a harness that
// asks it has it (nil: it's for a model, or refused).
func (f *Front) answer(r *http.Request, signed bool) *harness.CheckAnswer {
	q := harness.CheckRequest{Method: r.Method, Host: strings.ToLower(r.Host), Path: r.URL.Path, Signed: signed, Headers: map[string]string{}}
	for k := range r.Header {
		k = strings.ToLower(k)
		if !strings.Contains(k, "auth") && k != "cookie" && !strings.Contains(k, "key") && !strings.Contains(k, "token") {
			q.Headers[k] = r.Header.Get(k)
		}
	}
	for _, s := range f.services {
		if s.Answer != nil && s.at(q.Host) {
			if a := s.Answer(q); a != nil {
				return a
			}
		}
	}
	return nil
}

// authority makes a CA in dir, or takes the one there (so that what
// trusts it goes on after a restart), and gives each host a certificate
// as it's asked for, if it's played.
func authority(dir string, played func(host string) bool) (func(*tls.ClientHelloInfo) (*tls.Certificate, error), error) {
	certFile, keyFile := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key")
	if _, err := os.Stat(keyFile); err != nil {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		ca := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "mockfront"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(240 * time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
		if err != nil {
			return nil, err
		}
		k, _ := x509.MarshalPKCS8PrivateKey(key)
		if err := errors.Join(os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644),
			os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}), 0o600)); err != nil {
			return nil, err
		}
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	ca, key := pair.Leaf, pair.PrivateKey.(*ecdsa.PrivateKey)
	var mu sync.Mutex
	made := map[string]*tls.Certificate{}
	return func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if !played(h.ServerName) {
			return nil, fmt.Errorf("%q isn't played here", h.ServerName)
		}
		mu.Lock()
		defer mu.Unlock()
		if c := made[h.ServerName]; c != nil {
			return c, nil
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: h.ServerName}, DNSNames: []string{h.ServerName}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
		if err != nil {
			return nil, err
		}
		c := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
		made[h.ServerName] = c
		return c, nil
	}, nil
}
