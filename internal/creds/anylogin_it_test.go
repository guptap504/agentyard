package creds_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/guest"
	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/swapproxy"
)

// TestITAnyLogin finds each harness's host login live, as the daemon
// does, from fake host stores in a throwaway HOME: its files, keys the
// user's real login shell exports (read through `agentyard guest
// login-env-dump`), and helper commands run by the real shell. Each login
// is projected, planned for a microVM and unisolated, and (unisolated)
// bound on the real swap proxy; a request carrying only the placeholder
// reaches a TLS mock of the provider's API with the fake secret swapped
// in. Nothing an agent gets (its files, env, launch) holds a secret.
//
// AGENTYARD_IT_ANYLOGIN_EXE names an agentyard binary for this OS; HOME
// must be a throwaway dir under /tmp (the test writes startup files and
// harness stores there). Never run it with a real login.
func TestITAnyLogin(t *testing.T) {
	exe := os.Getenv("AGENTYARD_IT_ANYLOGIN_EXE")
	home := os.Getenv("HOME")
	if exe == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_ANYLOGIN_EXE names no agentyard binary (or Windows: no login shell)")
	}
	if !strings.HasPrefix(home, "/tmp/") {
		t.Fatalf("HOME is %s: run it with a throwaway HOME under /tmp", home)
	}
	shell := guest.LoginShell()
	far := time.Now().Add(6 * time.Hour).UnixMilli()

	fr := newFront(t)
	ay := t.TempDir()
	px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(ay, "swap"), Hosts: spec.SwapHosts(), RootCAs: fr.pool,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, fr.addr)
		}})
	if err != nil {
		t.Fatal(err)
	}

	type store struct{ path, content string }
	cases := []struct {
		name, harness string
		profile       string // exported by the login shell's startup file
		files         []store
		token, kind   string
		from          string
		model         string
		host          string // where the swapped secret goes
	}{
		{name: "claude env api key", harness: "claude", profile: "export ANTHROPIC_API_KEY=sk-ant-api03-FAKEenvKEY", token: "sk-ant-api03-FAKEenvKEY", kind: harness.KindAPIKey, from: "ANTHROPIC_API_KEY", host: "api.anthropic.com"},
		{name: "claude bearer", harness: "claude", profile: "export ANTHROPIC_AUTH_TOKEN=FAKEbearerTOKEN", token: "FAKEbearerTOKEN", kind: harness.KindBearer, from: "ANTHROPIC_AUTH_TOKEN", host: "api.anthropic.com"},
		{name: "claude apiKeyHelper", harness: "claude", files: []store{{".claude/settings.json", `{"apiKeyHelper":"printf %s sk-ant-api03-FAKEhelper"}`}}, token: "sk-ant-api03-FAKEhelper", kind: harness.KindAPIKey, from: "apiKeyHelper", host: "api.anthropic.com"},
		{name: "claude console key", harness: "claude", files: []store{{".claude.json", `{"primaryApiKey":"sk-ant-api03-FAKEconsole"}`}}, token: "sk-ant-api03-FAKEconsole", kind: harness.KindAPIKey, from: ".claude.json", host: "api.anthropic.com"},
		{name: "claude sign-in", harness: "claude", files: []store{{".claude/.credentials.json", fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"sk-ant-oat01-FAKEsignin","refreshToken":"sk-ant-ort01-FAKE-REFRESH","expiresAt":%d,"scopes":["user:inference"]}}`, far)}}, token: "sk-ant-oat01-FAKEsignin", kind: harness.KindOAuth, from: ".credentials.json", host: "api.anthropic.com"},
		{name: "codex api key", harness: "codex", files: []store{{".codex/auth.json", `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-proj-FAKEcodex"}`}}, token: "sk-proj-FAKEcodex", kind: harness.KindAPIKey, from: "auth.json", host: "api.openai.com"},
		{name: "copilot env token", harness: "copilot", profile: "export GH_TOKEN=github_pat_FAKEfinegrained", token: "github_pat_FAKEfinegrained", kind: harness.KindOAuth, from: "GH_TOKEN"},
		{name: "copilot config token", harness: "copilot", files: []store{{".copilot/config.json", `{"lastLoggedInUser":{"host":"https://github.com","login":"octo"},"copilotTokens":{"https://github.com:octo":"gho_FAKEconfig"}}`}}, token: "gho_FAKEconfig", kind: harness.KindOAuth, from: "config.json"},
		{name: "agy gemini key", harness: "agy", profile: "export GEMINI_API_KEY=AIzaFAKEgemini", files: []store{{".gemini/antigravity-cli/settings.json", `{"modelProvider":"gemini"}`}}, token: "AIzaFAKEgemini", kind: harness.KindAPIKey, from: "GEMINI_API_KEY", host: "generativelanguage.googleapis.com"},
		{name: "agy sign-in file", harness: "agy", files: []store{{".gemini/antigravity-cli/antigravity-oauth-token", `{"token":{"access_token":"ya29.FAKEagy","refresh_token":"1//FAKE-REFRESH","expiry":"2099-01-01T00:00:00Z"}}`}}, token: "ya29.FAKEagy", kind: harness.KindOAuth, from: "antigravity-oauth-token"},
		{name: "pi command key", harness: "pi", files: []store{{".pi/agent/auth.json", `{"groq":{"type":"api_key","key":"!printf %s gsk_FAKEcommand"}}`}}, token: "gsk_FAKEcommand", kind: harness.KindAPIKey, from: "groq entry", model: "groq/llama", host: "api.groq.com"},
		{name: "pi env key", harness: "pi", profile: "export XAI_API_KEY=xai-FAKEenv", token: "xai-FAKEenv", kind: harness.KindAPIKey, from: "XAI_API_KEY", model: "xai/grok", host: "api.x.ai"},
		{name: "pi sign-in", harness: "pi", files: []store{{".pi/agent/auth.json", fmt.Sprintf(`{"anthropic":{"type":"oauth","access":"sk-ant-oat01-FAKEpi","refresh":"sk-ant-ort01-FAKE-REFRESH","expires":%d}}`, far)}}, token: "FAKEpi", kind: harness.KindOAuth, from: "anthropic entry", host: "api.anthropic.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, d := range []string{".claude", ".claude.json", ".codex", ".copilot", ".gemini", ".pi", ".bash_profile", ".profile", ".zprofile", ".config"} {
				os.RemoveAll(filepath.Join(home, d))
			}
			os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(tc.profile+"\n"), 0o600)
			os.WriteFile(filepath.Join(home, ".zprofile"), []byte(tc.profile+"\n"), 0o600)
			os.WriteFile(filepath.Join(home, ".profile"), []byte(tc.profile+"\n"), 0o600)
			for _, f := range tc.files {
				p := filepath.Join(home, f.path)
				os.MkdirAll(filepath.Dir(p), 0o700)
				if err := os.WriteFile(p, []byte(f.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			a, ok := harness.Get(tc.harness)
			if !ok {
				t.Fatalf("no harness %s", tc.harness)
			}
			// The daemon's environment has none of these keys: only the
			// login shell exports them.
			base := func(string) string { return "" }
			env := creds.LoginShellEnv(func(ctx context.Context) (map[string]string, error) {
				le, err := guest.ReadLoginEnv(ctx, shell, home, exe, os.Environ(), 30*time.Second)
				if err != nil {
					return nil, err
				}
				return le.Env, nil
			}, time.Minute)
			host := &creds.Host{OS: runtime.GOOS, HomeDir: home, Env: env}
			src := creds.OwnOn(a.Auth().Host, base, creds.HostRunner, host)
			st := creds.StoreOf(ay, a)
			meta, err := creds.ProjectTo(t.Context(), src, st)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(st.Token)
			if strings.TrimSpace(string(b)) != tc.token || meta.Kind != tc.kind || !strings.Contains(meta.From, tc.from) {
				t.Fatalf("projected %d bytes (want %s), kind %q, from %q", len(b), tc.token, meta.Kind, meta.From)
			}
			t.Logf("found: %s (%s)", harness.KindText(meta.Kind), meta.From)
			if mb, _ := os.ReadFile(st.Meta); strings.Contains(string(mb), "REFRESH") || strings.Contains(string(mb), tc.token) {
				t.Errorf("the meta file holds a secret: %s", mb)
			}
			for _, iso := range []string{harness.IsolationVM, harness.IsolationNone} {
				in := harness.Input{Name: "a", Home: ay, StateDir: filepath.Join(ay, "agents", tc.harness+"-"+iso), GuestState: "/state",
					Isolation: iso, Workdir: home, Model: tc.model, UserHome: home,
					Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}},
					Auth:      harness.AuthInput{Mode: harness.AuthReuse, HostMeta: func() (harness.LoginMeta, bool) { return meta, true }}}
				c, err := a.Configure(in)
				if err != nil {
					t.Fatalf("%s: %v", iso, err)
				}
				planned := fmt.Sprint(c.Env, c.Launch)
				for _, f := range c.Files {
					planned += f.Content
				}
				if strings.Contains(planned, strings.TrimPrefix(tc.token, "sk-ant-oat01-")) || strings.Contains(planned, "REFRESH") {
					t.Errorf("%s: the plan holds the secret", iso)
				}
				var cred *harness.Credential
				for i := range c.Credentials {
					if c.Credentials[i].HostLogin {
						cred = &c.Credentials[i]
					}
				}
				if cred == nil {
					if iso == harness.IsolationNone {
						t.Logf("%s: no swapped credential (the harness uses its own login unisolated)", iso)
						continue
					}
					t.Fatalf("%s: no host-login credential in %+v", iso, c.Credentials)
				}
				if tc.host != "" && (len(cred.Hosts) != 1 || cred.Hosts[0] != tc.host) {
					t.Errorf("%s: bound for %v, want %s", iso, cred.Hosts, tc.host)
				}
				if iso == harness.IsolationVM {
					continue // smolvm's --credential swaps it
				}
				ph, err := px.BindRoutes(tc.name, cred.Prefix, st.Token, swapproxy.RoutesOf(cred.Hosts, cred.Paths))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(ph, tc.token) {
					t.Fatal("the placeholder is the secret")
				}
				target := "https://" + cred.Hosts[0] + "/v1/messages"
				if ps := cred.Paths[cred.Hosts[0]]; len(ps) > 0 {
					target = "https://" + cred.Hosts[0] + strings.TrimSuffix(strings.TrimSuffix(ps[0], "*"), "/") + "/x"
				}
				got := fr.do(t, px, target, "Bearer "+ph)
				if got != "Bearer "+tc.token {
					t.Errorf("the mock model got %q, want the swapped fake secret", got)
				}
				// Sent anywhere else, the placeholder goes out as it is (or
				// is refused): never the secret.
				if _, other := hostOther(tc.host); other != "" {
					fr.mu.Lock()
					fr.last = ""
					fr.mu.Unlock()
					fr.code(t, px, "https://"+other+"/v1/messages", "Bearer "+ph)
					fr.mu.Lock()
					if strings.Contains(fr.last, tc.token) {
						t.Errorf("the secret reached %s", other)
					}
					fr.mu.Unlock()
				}
			}
		})
	}
}

// hostOther is a swap host the binding isn't for.
func hostOther(h string) (string, string) {
	for _, o := range spec.SwapHosts() {
		if o != h && h != "" && o != "api.githubcopilot.com" && !strings.Contains(o, "github") {
			return h, o
		}
	}
	return h, ""
}

// front is the providers' APIs: a TLS server for every swap host that
// records the credential it was sent.
type front struct {
	addr string
	pool *x509.CertPool
	mu   sync.Mutex
	last string
}

func newFront(t *testing.T) *front {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mock model"},
		DNSNames: spec.SwapHosts(), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	f := &front{pool: x509.NewCertPool()}
	f.pool.AddCert(cert)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.last = r.Header.Get("Authorization")
		f.mu.Unlock()
		io.WriteString(w, `{"ok":true}`)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	f.addr = srv.Listener.Addr().String()
	return f
}

func (f *front) client(t *testing.T, px *swapproxy.Proxy) *http.Client {
	pool := f.pool.Clone()
	b, err := os.ReadFile(px.CAFile())
	if err != nil {
		t.Fatal(err)
	}
	pool.AppendCertsFromPEM(b)
	u, _ := url.Parse(px.URL())
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u), TLSClientConfig: &tls.Config{RootCAs: pool}}}
}

func (f *front) code(t *testing.T, px *swapproxy.Proxy, target, auth string) int {
	req, _ := http.NewRequest("POST", target, strings.NewReader("{}"))
	req.Header.Set("Authorization", auth)
	res, err := f.client(t, px).Do(req)
	if err != nil {
		t.Fatalf("%s: %v", target, err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.StatusCode
}

func (f *front) do(t *testing.T, px *swapproxy.Proxy, target, auth string) string {
	f.mu.Lock()
	f.last = ""
	f.mu.Unlock()
	if code := f.code(t, px, target, auth); code != 200 {
		t.Errorf("%s: %d", target, code)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}
