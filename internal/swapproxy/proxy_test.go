package swapproxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/guptap504/agentyard/internal/testkit"
)

const (
	anthropic = "api.anthropic.com"
	google    = "generativelanguage.googleapis.com"
	other     = "github.com"
	// Neutral names for the newer tests: a model API over WebSocket, an
	// account API with path-limited swaps, a model API that takes any
	// path, and a host only the proxy itself answers (no upstream has it).
	wsHost    = "ws.example.com"
	acctHost  = "api.example.com"
	modelHost = "model.example.net"
	localHost = "local.example.org"
)

// swapHosts is the test CA's constraint.
var swapHosts = []string{anthropic, google, wsHost, acctHost, modelHost, localHost}

// upstream is a TLS server for every host above that echoes the request's
// credential headers.
func upstream(t *testing.T) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "upstream"},
		DNSNames: []string{anthropic, google, other, wsHost, acctHost, modelHost}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	// It answers reversed, which the scrub can't recognise, so a test can
	// still see what was swapped in; /echo answers verbatim, in a header and
	// the body, for the scrub to catch; /body answers with the request's
	// body, reversed; /ws is a WebSocket echo (wsEcho).
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Host + " auth=" + r.Header.Get("Authorization") + " key=" + r.Header.Get("X-Api-Key")
		switch r.URL.Path {
		case "/echo":
			w.Header().Set("X-Echo", got)
			io.WriteString(w, got)
			return
		case "/body":
			b, _ := io.ReadAll(r.Body)
			io.WriteString(w, reverse(got+" body="+string(b)))
			return
		case "/ws":
			wsEcho(w, r, got)
			return
		}
		io.WriteString(w, reverse(got))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, pool
}

// wsEcho upgrades, echoes what the request carried in the 101's X-Echo
// (for the scrub) and reversed in the first message (so a test sees the
// swap), then sends every message back as it came, prefixed "echo:".
func wsEcho(w http.ResponseWriter, r *http.Request, got string) {
	w.Header().Set("X-Echo", got)
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	ctx := r.Context()
	if c.Write(ctx, websocket.MessageText, []byte("auth:"+reverse(got))) != nil {
		return
	}
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		if c.Write(ctx, typ, append([]byte("echo:"), b...)) != nil {
			return
		}
	}
}

func start(t *testing.T, ctx context.Context, dir string, up *httptest.Server, roots *x509.CertPool) *Proxy {
	t.Helper()
	return startLog(t, ctx, dir, up, roots, nil)
}

// startLog is start with the proxy's log (at debug) kept in buf.
func startLog(t *testing.T, ctx context.Context, dir string, up *httptest.Server, roots *x509.CertPool, buf *logBuf) *Proxy {
	t.Helper()
	var log *slog.Logger
	if buf != nil {
		log = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	p, err := Start(ctx, Options{Dir: dir, Hosts: swapHosts, RootCAs: roots, Log: log,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
		}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// client is a harness: through the proxy, trusting its CA and (for spliced
// hosts) the real upstream's.
func client(t *testing.T, p *Proxy, upRoots *x509.CertPool) *http.Client {
	t.Helper()
	pool := upRoots.Clone()
	b, err := os.ReadFile(p.CAFile())
	if err != nil {
		t.Fatal(err)
	}
	pool.AppendCertsFromPEM(b)
	u, _ := url.Parse(p.URL())
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u), TLSClientConfig: &tls.Config{RootCAs: pool}}}
}

// logBuf is a log sink a test can read while the proxy writes it.
type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// get returns the upstream's answer, un-reversed.
func get(t *testing.T, c *http.Client, host string, h http.Header) (int, string) {
	t.Helper()
	code, body, _ := fetch(t, c, "https://"+host+"/v1/messages", h)
	if code == 200 {
		body = reverse(body)
	}
	return code, body
}

func fetch(t *testing.T, c *http.Client, url string, h http.Header) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header = h
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func TestSwap(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte("real-token-1\n"), 0o600)
	up, roots := upstream(t)
	ctx, cancel := context.WithCancel(context.Background())
	p := start(t, ctx, dir, up, roots)
	ph, err := p.Bind("claude-login", "sk-ant-oat01-", secret, []string{anthropic})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ph, "sk-ant-oat01-smph") || strings.Contains(ph, "real") {
		t.Fatalf("placeholder %q", ph)
	}
	if again, _ := p.Bind("claude-login", "sk-ant-oat01-", secret, []string{anthropic}); again != ph {
		t.Error("a second Bind changed the placeholder")
	}
	gph, err := p.Bind("gemini-key/x", "", secret, []string{google})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Bind("evil", "", secret, []string{"evil.example"}); err == nil {
		t.Error("bound a host outside the CA's constraint")
	}
	c := client(t, p, roots)

	// Swapped, in any header, and re-read on every request.
	code, body := get(t, c, anthropic, http.Header{"Authorization": {"Bearer " + ph}})
	if code != 200 || body != anthropic+" auth=Bearer real-token-1 key=" {
		t.Errorf("swap: %d %q", code, body)
	}
	os.WriteFile(secret, []byte("real-token-2"), 0o600)
	if _, body := get(t, c, anthropic, http.Header{"X-Api-Key": {ph}}); !strings.Contains(body, "key=real-token-2") {
		t.Errorf("rotation: %q", body)
	}
	// Another binding's host: refused, and the secret isn't sent.
	if code, body := get(t, c, google, http.Header{"Authorization": {"Bearer " + ph}}); code != 403 || strings.Contains(body, "real") {
		t.Errorf("claude's placeholder to google: %d %q", code, body)
	}
	if code, body := get(t, c, google, http.Header{"X-Api-Key": {gph}}); code != 200 || !strings.Contains(body, "key=real-token-2") {
		t.Errorf("google's own: %d %q", code, body)
	}
	// Any other host is spliced: the upstream's own certificate, nothing swapped.
	if code, body := get(t, c, other, http.Header{"Authorization": {"Bearer " + ph}}); code != 200 || !strings.Contains(body, "auth=Bearer "+ph) {
		t.Errorf("splice: %d %q", code, body)
	}
	// An upstream that echoes the secret: the agent gets its placeholder.
	os.WriteFile(secret, []byte("real-token-echoed"), 0o600)
	code, body, hdr := fetch(t, c, "https://"+anthropic+"/echo", http.Header{"Authorization": {"Bearer " + ph}})
	if code != 200 || strings.Contains(body+hdr.Get("X-Echo"), "real-token") || !strings.Contains(body, "auth=Bearer "+ph) || !strings.Contains(hdr.Get("X-Echo"), ph) {
		t.Errorf("echo scrubbed: %d %q %q", code, body, hdr.Get("X-Echo"))
	}
	// Without the session token the proxy refuses even to tunnel.
	u, _ := url.Parse(strings.Replace(p.URL(), "agentyard:"+p.token+"@", "", 1))
	bare := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u), TLSClientConfig: &tls.Config{RootCAs: roots}}}
	if _, err := bare.Get("https://" + other + "/"); err == nil || !strings.Contains(err.Error(), "Proxy Authentication Required") {
		t.Errorf("no session token: %v", err)
	}
	u.User = url.UserPassword("x", strings.Repeat("0", 64))
	if _, err := bare.Get("https://" + other + "/"); err == nil {
		t.Error("a wrong session token tunnelled")
	}

	// No secret: a clear error, not the placeholder upstream.
	os.Remove(secret)
	if code, body := get(t, c, anthropic, http.Header{"Authorization": {"Bearer " + ph}}); code != 502 || !strings.Contains(body, "isn't available") {
		t.Errorf("no secret: %d %q", code, body)
	}

	// A new daemon: the same port, CA and placeholders, so running
	// harnesses keep working.
	url1, ca1, _ := p.URL(), mustRead(t, p.CAFile()), 0
	cancel()
	time.Sleep(50 * time.Millisecond)
	p2 := start(t, context.Background(), dir, up, roots)
	if p2.URL() != url1 || mustRead(t, p2.CAFile()) != ca1 {
		t.Errorf("restart: %s vs %s, CA changed %v", p2.URL(), url1, mustRead(t, p2.CAFile()) != ca1)
	}
	os.WriteFile(secret, []byte("real-token-3"), 0o600)
	if _, body := get(t, client(t, p2, roots), anthropic, http.Header{"Authorization": {"Bearer " + ph}}); !strings.Contains(body, "real-token-3") {
		t.Errorf("after restart: %q", body)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "bindings.json")); testkit.UnixModes && fi.Mode().Perm() != 0o600 {
		t.Errorf("bindings.json is %v", fi.Mode())
	}
}

// The CA can't vouch for any host outside its constraint.
func TestCANameConstrained(t *testing.T) {
	cs, err := loadCA(t.TempDir(), []string{anthropic})
	if err != nil {
		t.Fatal(err)
	}
	c := cs.all[0]
	pool := x509.NewCertPool()
	pool.AddCert(c.cert)
	for host, ok := range map[string]bool{anthropic: true, other: false} {
		// Forge a leaf for the host directly with the CA key.
		leaf, err := c.leaf(host)
		if err != nil {
			t.Fatal(err)
		}
		cert, _ := x509.ParseCertificate(leaf.Certificate[0])
		_, err = cert.Verify(x509.VerifyOptions{DNSName: host, Roots: pool})
		if (err == nil) != ok {
			t.Errorf("%s verifies: %v (want %v)", host, err, ok)
		}
	}
}

// A host that's needed later gets a certificate of its own: what trusts the
// first goes on with it, and the next daemon has both.
func TestCAForMoreHosts(t *testing.T) {
	dir := t.TempDir()
	c, err := loadCA(dir, []string{anthropic})
	if err != nil {
		t.Fatal(err)
	}
	trusts := func(bundle, host string) error {
		t.Helper()
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(bundle)) {
			t.Fatal("no certificate in the bundle")
		}
		leaf, err := c.leaf(host)
		if err != nil {
			t.Fatal(err)
		}
		_, err = leaf.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool})
		return err
	}
	before := mustRead(t, filepath.Join(dir, "ca.pem"))
	if c.covers(other) {
		t.Fatal("it covers a host nobody asked for")
	}
	for range 2 { // the second time there's nothing to do
		if err := c.cover([]string{anthropic, other}); err != nil {
			t.Fatal(err)
		}
	}
	after := mustRead(t, filepath.Join(dir, "ca.pem"))
	if len(c.all) != 2 || !strings.HasPrefix(after, before) {
		t.Fatalf("%d certificates, or the first is another one", len(c.all))
	}
	if err := trusts(before, anthropic); err != nil {
		t.Errorf("what runs already: %v", err)
	}
	if trusts(before, other) == nil {
		t.Error("the first one vouches for the other host")
	}
	for _, h := range []string{anthropic, other} {
		if err := trusts(after, h); err != nil {
			t.Errorf("what starts now, %s: %v", h, err)
		}
	}
	if c, err = loadCA(dir, []string{other, anthropic}); err != nil || len(c.all) != 2 || mustRead(t, filepath.Join(dir, "ca.pem")) != after {
		t.Fatalf("the next daemon made others: %v", err)
	}
	for _, h := range []string{anthropic, other} {
		if err := trusts(after, h); err != nil {
			t.Errorf("after the next daemon's start, %s: %v", h, err)
		}
	}
	// One whose key is gone is of no use: all are made again.
	os.Remove(filepath.Join(dir, "ca-2.key"))
	if c, err = loadCA(dir, []string{other, anthropic}); err != nil || len(c.all) != 1 || !c.covers(other) || !c.covers(anthropic) {
		t.Fatalf("with a key gone: %v", err)
	}
}

func mustRead(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The scrub catches a secret split across reads, and holds back only what
// could still become one, so a stream isn't delayed otherwise.
func TestScrubber(t *testing.T) {
	pairs := [][2]string{{"SECRETTOKEN", "PH"}}
	r, w := io.Pipe()
	s := &scrubber{r: r, pairs: pairs}
	got := make(chan string, 8)
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := s.Read(buf)
			if n > 0 {
				got <- string(buf[:n])
			}
			if err != nil {
				close(got)
				return
			}
		}
	}()
	next := func() string {
		select {
		case g := <-got:
			return g
		case <-time.After(2 * time.Second):
			return "(nothing)"
		}
	}
	w.Write([]byte("data: hello\n\n"))
	if g := next(); g != "data: hello\n\n" {
		t.Errorf("an event that can't start a secret waits: %q", g)
	}
	w.Write([]byte("x SECRET"))
	if g := next(); g != "x " {
		t.Errorf("before a possible secret: %q", g)
	}
	w.Write([]byte("TOKEN y"))
	if g := next(); g != "PH y" {
		t.Errorf("a secret split across reads: %q", g)
	}
	w.Write([]byte(" SECRE"))
	w.Close()
	var rest string
	for g := range got {
		rest += g
	}
	if rest != " SECRE" {
		t.Errorf("a tail that never became a secret, at EOF: %q", rest)
	}
}

// A relayed connection (a dev container's) needs no session token, swaps
// as the loopback port does, and reaches only its allowlist.
func TestServeConnAllowlist(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte("real-relayed"), 0o600)
	up, roots := upstream(t)
	ctx := t.Context()
	p := start(t, ctx, t.TempDir(), up, roots)
	ph, err := p.Bind("claude-login", "sk-ant-oat01-", secret, []string{anthropic})
	if err != nil {
		t.Fatal(err)
	}
	pool := roots.Clone()
	pool.AppendCertsFromPEM([]byte(mustRead(t, p.CAFile())))
	via := func(allow []string) *http.Client {
		return &http.Client{Transport: &http.Transport{
			Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "relay"}),
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				a, b := net.Pipe()
				go p.ServeConn(b, allow)
				return a, nil
			},
			TLSClientConfig: &tls.Config{RootCAs: pool},
		}}
	}
	c := via([]string{anthropic, "*.github.com"})
	if code, body := get(t, c, anthropic, http.Header{"Authorization": {"Bearer " + ph}}); code != 200 || !strings.Contains(body, "real-relayed") {
		t.Errorf("swap through the relay: %d %q", code, body)
	}
	if _, err := c.Get("https://" + other + "/"); err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("github.com isn't *.github.com: %v", err)
	}
	if !Allowed([]string{"*.github.com"}, "api.github.com") || Allowed([]string{"*.github.com"}, "evilgithub.com") || !Allowed([]string{"PyPI.org"}, "pypi.org.") {
		t.Error("Allowed")
	}
	if _, err := via(nil).Get("https://" + anthropic + "/"); err == nil {
		t.Error("an empty allowlist let a connection out")
	}
}

// Each request's outcome is in the log (an error's at info), without its
// query or credential: how a user sees what the proxy refused, or passed
// back from upstream.
func TestLogsOutcome(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte("real-logged-secret"), 0o600)
	up, roots := upstream(t)
	logs := &logBuf{}
	p := startLog(t, t.Context(), t.TempDir(), up, roots, logs)
	ph, err := p.BindRoutes("login", "", secret, []Route{{Host: acctHost, Paths: []string{"/ok"}}, {Host: wsHost}})
	if err != nil {
		t.Fatal(err)
	}
	c := client(t, p, roots)
	for path, want := range map[string]int{"/ok?q=private": 200, "/elsewhere": 403} {
		req, _ := http.NewRequest("GET", "https://"+acctHost+path, nil)
		req.Header.Set("Authorization", "Bearer "+ph)
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, res.StatusCode, want)
		}
	}
	ws, _, err := dialWS(t, c, "wss://"+wsHost+"/ws", http.Header{"Authorization": {"Bearer " + ph}})
	if err != nil {
		t.Fatal(err)
	}
	ws.CloseNow()
	has := func(parts ...string) bool {
		for _, l := range strings.Split(logs.String(), "\n") {
			ok := strings.Contains(l, "swap proxy: request")
			for _, p := range parts {
				ok = ok && strings.Contains(l, p)
			}
			if ok {
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(5 * time.Second)
	for !has("path=/ws", "status=101") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond) // logged once the socket ends
	}
	if !has("path=/ok", "status=200", "level=DEBUG") || !has("path=/elsewhere", "status=403", "level=INFO") || !has("path=/ws", "status=101") {
		t.Errorf("log:\n%s", logs.String())
	}
	if l := logs.String(); strings.Contains(l, "real-logged") || strings.Contains(l, ph) || strings.Contains(l, "private") {
		t.Errorf("the log holds what it shouldn't:\n%s", l)
	}
}
