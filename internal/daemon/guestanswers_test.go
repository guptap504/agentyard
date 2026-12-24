package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// A VM gets a tunnel nothing opens to its harness's unopened hosts, and to
// nothing else; one whose harness has none is given no answer at all.
func TestGuestTunnel(t *testing.T) {
	const host = "example.com" // httptest's certificate
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "service") }))
	t.Cleanup(up.Close)
	g := NewGuestAnswers(t.Context(), slog.New(slog.DiscardHandler), nil, func(string) (string, string, bool) { return "", "", false })
	g.Unopened = func(vm string) []string {
		if vm == "one" {
			return []string{host}
		}
		return nil
	}
	g.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
	}
	if !g.Wanted("one") || g.Wanted("two") {
		t.Errorf("wanted: one %v, two %v", g.Wanted("one"), g.Wanted("two"))
	}
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	get := func(vm, u string) (string, error) {
		c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "relay"}),
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				a, b := net.Pipe()
				go g.Serve(vm, b)
				return a, nil
			}, TLSClientConfig: &tls.Config{RootCAs: roots}}}
		r, err := c.Get(u)
		if err != nil {
			return "", err
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		return string(b), err
	}
	if b, err := get("one", "https://"+host+"/"); err != nil || b != "service" {
		t.Errorf("%q %v", b, err)
	}
	for _, c := range [][2]string{{"two", "https://" + host + "/"}, {"one", "https://www." + host + "/"}, {"one", "https://" + host + ":8443/"}, {"one", "https://127.0.0.1/"}} {
		if b, err := get(c[0], c[1]); err == nil {
			t.Errorf("%s reached %s: %q", c[0], c[1], b)
		}
	}
}
