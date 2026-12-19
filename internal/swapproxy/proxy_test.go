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
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	anthropic = "api.anthropic.com"
	google    = "generativelanguage.googleapis.com"
	other     = "github.com"
)

// upstream is a TLS server for every host above that echoes the request's
// credential headers.
func upstream(t *testing.T) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "upstream"},
		DNSNames: []string{anthropic, google, other}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Host+" auth="+r.Header.Get("Authorization")+" key="+r.Header.Get("X-Api-Key"))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, pool
}

func start(t *testing.T, ctx context.Context, dir string, up *httptest.Server, roots *x509.CertPool) *Proxy {
	t.Helper()
	p, err := Start(ctx, Options{Dir: dir, Hosts: []string{anthropic, google}, RootCAs: roots,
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

func get(t *testing.T, c *http.Client, host string, h http.Header) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", "https://"+host+"/v1/messages", nil)
	req.Header = h
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", host, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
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
	if fi, _ := os.Stat(filepath.Join(dir, "bindings.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("bindings.json is %v", fi.Mode())
	}
}

// The CA can't vouch for any host outside its constraint.
func TestCANameConstrained(t *testing.T) {
	c, err := loadCA(t.TempDir(), []string{anthropic})
	if err != nil {
		t.Fatal(err)
	}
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

func mustRead(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
