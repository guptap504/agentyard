package codex_test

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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/codex"
	"github.com/guptap504/agentyard/internal/swapproxy"
)

// The reused ChatGPT login goes, through the daemon's swap proxy (every
// isolation but a VM), only to Codex's own paths on chatgpt.com: a
// request carrying its placeholder anywhere else there is refused, and
// the host behind (a TLS echo standing in for chatgpt.com) never sees the
// token. A request without the placeholder still goes through, as it is.
func TestReusedLoginOnlyOnCodexPaths(t *testing.T) {
	const real = "eyJREAL.chatgpt.access-token"
	var mu sync.Mutex
	var seen []string // path + " " + Authorization, at the echo
	echo := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.EscapedPath()+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		// The proxy scrubs the token out of answers: say whether it came.
		if a := r.Header.Get("Authorization"); a == "Bearer "+real {
			io.WriteString(w, "the token")
		} else {
			io.WriteString(w, "as sent: "+a)
		}
	}))
	cert, roots := selfSigned(t, codex.ChatGPTHost)
	echo.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	echo.StartTLS()
	t.Cleanup(echo.Close)

	for _, iso := range []string{harness.IsolationNone, harness.IsolationContainer, harness.IsolationGVisor} {
		t.Run(iso, func(t *testing.T) {
			mu.Lock()
			seen = nil
			mu.Unlock()
			home := t.TempDir()
			in := harness.Input{Name: "cx", Home: home, StateDir: filepath.Join(home, "state", "cx"), GuestState: "/state", Workdir: "/workspace",
				Isolation: iso, Sandbox: "a sandbox", OS: "linux", Version: codex.Version, Session: "resume",
				Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, HookExe: "agentyard",
				Auth: harness.AuthInput{Mode: harness.AuthReuse}}
			cfg, err := codex.Adapter{}.Configure(in)
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.Credentials) != 1 {
				t.Fatalf("credentials %+v", cfg.Credentials)
			}
			cr := cfg.Credentials[0]
			if !slices.Equal(cr.Paths[codex.ChatGPTHost], codex.ChatGPTPaths) {
				t.Fatalf("paths %v", cr.Paths)
			}
			os.MkdirAll(filepath.Dir(cr.File), 0o700)
			os.WriteFile(cr.File, []byte(real+"\n"), 0o600)
			px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(home, "swap"), Hosts: []string{codex.ChatGPTHost}, RootCAs: roots,
				Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, network, echo.Listener.Addr().String())
				}})
			if err != nil {
				t.Fatal(err)
			}
			ph, err := px.BindRoutes(filepath.Base(cr.File), cr.Prefix, cr.File, swapproxy.RoutesOf(cr.Hosts, cr.Paths))
			if err != nil {
				t.Fatal(err)
			}
			ca, _ := os.ReadFile(px.CAFile())
			pool := x509.NewCertPool()
			pool.AppendCertsFromPEM(ca)
			pu, _ := url.Parse(px.URL())
			c := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{RootCAs: pool}}}
			get := func(path, auth string) (int, string) {
				t.Helper()
				req, _ := http.NewRequest("GET", "https://"+codex.ChatGPTHost+path, nil)
				req.URL.Opaque = "//" + codex.ChatGPTHost + path // as written: no client-side cleaning
				if auth != "" {
					req.Header.Set("Authorization", auth)
				}
				res, err := c.Do(req)
				if err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				defer res.Body.Close()
				b, _ := io.ReadAll(res.Body)
				return res.StatusCode, string(b)
			}
			for _, p := range []string{"/backend-api/codex/responses", "/backend-api/codex/models", "/backend-api/wham/accounts/check", "/backend-api/wham/usage", "/backend-api/codex"} {
				if code, body := get(p, "Bearer "+ph); code != 200 || body != "the token" {
					t.Errorf("%s: %d %q, want the token swapped in", p, code, body)
				}
			}
			for _, p := range []string{"/backend-api/conversations", "/backend-api/conversation", "/backend-api/files", "/backend-api/me",
				"/backend-api/ps/mcp", "/backend-api/codexx", "/backend-api/wham2/x", "/backend-api/codex/../conversations",
				"/backend-api//conversations", "/backend-api/codex/./x", "/", "/api/codex/usage"} {
				if code, body := get(p, "Bearer "+ph); code != http.StatusForbidden || strings.Contains(body, "the token") {
					t.Errorf("%s: %d %q, want refused", p, code, body)
				}
			}
			// No placeholder: nothing to swap, so the request goes on as it is.
			if code, body := get("/backend-api/conversations", "Bearer other"); code != 200 || body != "as sent: Bearer other" {
				t.Errorf("no placeholder: %d %q", code, body)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, s := range seen {
				p, auth, _ := strings.Cut(s, " ")
				if strings.Contains(auth, real) && !slices.ContainsFunc(codex.ChatGPTPaths, func(c string) bool { return p == c || strings.HasPrefix(p, c+"/") }) {
					t.Errorf("the token reached %s", p)
				}
			}
		})
	}
}

// selfSigned is a certificate for host, and a pool trusting it.
func selfSigned(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(c)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}
