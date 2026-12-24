package swapproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Traffic that must not be opened gets through as it is, though another
// binding has the same host opened; only to a declared host, on 443, with
// the proxy's token or an allowlist that names it, and only as TLS for that
// host. Nothing is swapped in it: a placeholder in it stays one.
func TestUnopened(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte("real-unopened"), 0o600)
	up, roots := upstream(t)
	p, err := Start(t.Context(), Options{Dir: t.TempDir(), Hosts: swapHosts, RootCAs: roots, UnopenedUser: "as-is", Unopened: []string{anthropic},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
		}})
	if err != nil {
		t.Fatal(err)
	}
	ph, err := p.Bind("claude-login", "sk-ant-oat01-", secret, []string{anthropic})
	if err != nil {
		t.Fatal(err)
	}
	both := roots.Clone()
	both.AppendCertsFromPEM([]byte(mustRead(t, p.CAFile())))
	via := func(user, pass string, allow []string, pool *x509.CertPool, sni string) *http.Client {
		tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: p.ln.Addr().String(), User: url.UserPassword(user, pass)}),
			TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: sni}}
		if allow != nil {
			tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
				a, b := net.Pipe()
				go p.ServeConn(b, allow)
				return a, nil
			}
		}
		return &http.Client{Transport: tr, Timeout: 10 * time.Second}
	}
	h := http.Header{"Authorization": {"Bearer " + ph}}

	// Only the service's own certificate is trusted: opened, it would fail.
	code, body := get(t, via("as-is", p.token, nil, roots, ""), anthropic, h)
	if code != 200 || strings.Contains(body, "real-unopened") || !strings.Contains(body, ph) {
		t.Errorf("unopened: %d %q", code, body)
	}
	if code, body = get(t, via("as-is", "x", []string{anthropic}, roots, ""), anthropic, h); code != 200 || !strings.Contains(body, ph) {
		t.Errorf("unopened, through a relay: %d %q", code, body)
	}
	if _, err := via("agentyard", p.token, nil, roots, "").Get("https://" + anthropic + "/"); err == nil {
		t.Error("the usual user's TLS wasn't opened")
	}
	if code, body = get(t, via("agentyard", p.token, nil, both, ""), anthropic, h); code != 200 || !strings.Contains(body, "real-unopened") {
		t.Errorf("the usual way: %d %q", code, body)
	}
	for name, c := range map[string]struct {
		c   *http.Client
		url string
	}{
		"another host":              {via("as-is", p.token, nil, roots, ""), "https://" + other + "/"},
		"another port":              {via("as-is", p.token, nil, roots, ""), "https://" + anthropic + ":8443/"},
		"no token":                  {via("as-is", "wrong", nil, roots, ""), "https://" + anthropic + "/"},
		"a relay's allowlist":       {via("as-is", "x", []string{other}, roots, ""), "https://" + anthropic + "/"},
		"TLS that asks for another": {via("as-is", p.token, nil, roots, other), "https://" + anthropic + "/"},
	} {
		if r, err := c.c.Get(c.url); err == nil {
			r.Body.Close()
			t.Errorf("%s: got through (%s)", name, r.Status)
		}
	}

	// What isn't TLS never reaches the service.
	c, err := net.Dial("tcp", p.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\nProxy-Authorization: Basic %s\r\n\r\nGET / HTTP/1.1\r\nHost: x\r\n\r\n", anthropic, anthropic,
		base64.StdEncoding.EncodeToString([]byte("as-is:"+p.token)))
	if b, _ := io.ReadAll(c); strings.Count(string(b), "HTTP/1.") != 1 {
		t.Errorf("plain text got through the tunnel: %q", b)
	}
}

// The service closing first ends the tunnel, though the client says no more.
func TestTunnelEnds(t *testing.T) {
	c, client := net.Pipe()
	far, up := net.Pipe()
	done := make(chan struct{})
	go func() {
		Tunnel(c, anthropic, "443", []string{anthropic}, func(context.Context, string, string) (net.Conn, error) { return up, nil }, slog.New(slog.DiscardHandler))
		close(done)
	}()
	b := make([]byte, 4096)
	client.Read(b)
	go tls.Client(client, &tls.Config{ServerName: anthropic}).Handshake()
	if n, err := far.Read(b); err != nil || n == 0 || b[0] != 0x16 {
		t.Fatalf("the hello didn't get there: %d %v", n, err)
	}
	far.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the tunnel outlived the service")
	}
}
