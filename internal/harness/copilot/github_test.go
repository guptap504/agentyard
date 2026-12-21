package copilot_test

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
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/copilot"
	"github.com/guptap504/agentyard/internal/swapproxy"
)

// While a Copilot agent is bound, the daemon's swap proxy leaves
// api.github.com alone: a client trusting only the real roots (gh, a Go
// program ignoring SSL_CERT_FILE on macOS) gets GitHub's own certificate
// through it. Copilot asks its own GitHub host (COPILOT_GH_HOST) for
// copilot_internal, which the proxy answers by asking GitHub on the host
// with the real token; anything else carrying the placeholder there is
// refused, and api.github.com never sees the token from the agent.
func TestProxyLeavesGitHubAlone(t *testing.T) {
	const real = "gho_REALhostLOGINtoken0123456789"
	var mu sync.Mutex
	var seen []string // host path auth, at GitHub's stand-in
	gh := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Host+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"login":"fakeuser","copilot_plan":"individual","endpoints":{"api":"https://`+copilot.APIIndividual+`"}}`)
	}))
	cert, ghRoots := ghCert(t, copilot.GitHubAPI)
	gh.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	gh.StartTLS()
	t.Cleanup(gh.Close)
	toGH := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, gh.Listener.Addr().String())
	}
	ghClient := &http.Client{Transport: &http.Transport{DialContext: toGH, TLSClientConfig: &tls.Config{RootCAs: ghRoots}}}

	home := t.TempDir()
	px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(home, "swap"), Hosts: copilot.Adapter{}.Auth().SwapHosts, RootCAs: ghRoots, Dial: toGH})
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.ServeAnswers(px, home, ghClient); err != nil {
		t.Fatal(err)
	}
	in := harness.Input{Name: "cp", Home: home, StateDir: filepath.Join(home, "state", "cp"), GuestState: filepath.Join(home, "state", "cp"),
		Workdir: "/w", Isolation: harness.IsolationNone, OS: "linux", Version: copilot.Version,
		Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, HookExe: "agentyard",
		Auth: harness.AuthInput{Mode: harness.AuthReuse}}
	c, err := copilot.Adapter{}.Configure(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(c.Env, " "), copilot.GHHostEnv+"="+copilot.GHHost) || len(c.Credentials) != 1 {
		t.Fatalf("env %v credentials %+v", c.Env, c.Credentials)
	}
	cr := c.Credentials[0]
	os.MkdirAll(filepath.Dir(cr.File), 0o700)
	os.WriteFile(cr.File, []byte(real+"\n"), 0o600)
	ph, err := px.BindRoutes(filepath.Base(cr.File), cr.Prefix, cr.File, swapproxy.RoutesOf(cr.Hosts, cr.Paths))
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(px.URL())
	via := func(roots *x509.CertPool) *http.Client {
		return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{RootCAs: roots}}}
	}
	get := func(c *http.Client, u, auth string) (int, string, error) {
		req, _ := http.NewRequest("GET", u, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := c.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b), nil
	}

	// gh's own request, with its own login, trusting only GitHub's roots:
	// spliced through, never intercepted.
	if code, _, err := get(via(ghRoots), "https://"+copilot.GitHubAPI+"/user", "token gho_theUsersOwnGhLogin"); err != nil || code != 200 {
		t.Fatalf("gh through the proxy: %d %v", code, err)
	}
	// Even a placeholder sent there goes as it is (nothing is swapped on
	// api.github.com), so GitHub would refuse it.
	if code, _, err := get(via(ghRoots), "https://"+copilot.GitHubAPI+"/user", "Bearer "+ph); err != nil || code != 200 {
		t.Fatalf("placeholder to GitHub: %d %v", code, err)
	}

	// Copilot, trusting the proxy's CA, on its own GitHub host.
	ca, _ := os.ReadFile(px.CAFile())
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	cp := via(pool)
	code, body, err := get(cp, "https://"+copilot.AnswerHost+"/copilot_internal/user", "Bearer "+ph)
	if err != nil || code != 200 || !strings.Contains(body, copilot.APIIndividual) || strings.Contains(body, real) {
		t.Fatalf("copilot_internal: %d %q %v", code, body, err)
	}
	for _, p := range []string{"/user", "/repos/o/r", "/copilot_internalx"} {
		if code, _, err := get(cp, "https://"+copilot.AnswerHost+p, "Bearer "+ph); err != nil || code != http.StatusForbidden {
			t.Errorf("%s on Copilot's GitHub host: %d %v, want refused", p, code, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	answered := false
	for _, s := range seen {
		f := strings.SplitN(s, " ", 3)
		switch {
		case f[1] == "/copilot_internal/user" && f[2] == "Bearer "+real:
			answered = true
		case strings.Contains(f[2], real):
			t.Errorf("the token reached %s %s", f[0], f[1])
		}
	}
	if !answered {
		t.Errorf("GitHub was never asked with the token: %v", seen)
	}
}

func ghCert(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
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
