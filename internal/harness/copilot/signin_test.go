package copilot_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/copilot"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
)

// signInChecked is the Copilot TestITCopilotSignIn last passed with.
const signInChecked = "1.0.129"

// In a VM Copilot signs in only because it reads an environment variable
// it doesn't document (copilot.APIURLEnv), so a new pin is checked first.
func TestSignInCheckedWithThePin(t *testing.T) {
	if copilot.Version != signInChecked {
		t.Errorf("the pin is Copilot %s, and its sign-in in a VM was last checked with %s: run TestITCopilotSignIn with the new one (AGENTYARD_IT_COPILOT_BIN), then set signInChecked", copilot.Version, signInChecked)
	}
}

// vmConfig is Copilot's config in a VM, with the host's login reused.
func vmConfig(t *testing.T, home, mode string) harness.Config {
	t.Helper()
	c, err := copilot.Adapter{}.Configure(harness.Input{Name: "cp", Home: home, StateDir: filepath.Join(home, "state", "cp"), GuestState: "/state",
		Workdir: "/workspace", Isolation: harness.IsolationVM, OS: "linux", Version: copilot.Version, Model: itModel,
		Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"/opt/agentyard/agentyard", "guest", "mcp"}}, HookExe: "/opt/agentyard/agentyard",
		Auth: harness.AuthInput{Mode: mode, APIKey: "env:X"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestITCopilotSignIn runs the real Copilot CLI (AGENTYARD_IT_COPILOT_BIN)
// with the environment it has in a VM, the daemon's answers on the guest's
// loopback address (here, this machine's), a fake GitHub behind them and
// the mock model as the Copilot API: it signs in with nothing but its fake
// token, and a prompt is answered. It fails on a Copilot that doesn't read
// copilot.APIURLEnv any more. No real login: it needs none.
func TestITCopilotSignIn(t *testing.T) {
	bin := os.Getenv("AGENTYARD_IT_COPILOT_BIN")
	if bin == "" {
		t.Skip("AGENTYARD_IT_COPILOT_BIN names no copilot binary")
	}
	home := t.TempDir()
	mm := mockmodel.New(mockmodel.Script{Turns: []mockmodel.Turn{mockmodel.Say("pong one").On("ping-one")}, Default: mockmodel.Say("mock reply")})
	t.Cleanup(mm.Close)
	api := httpServer(t, copilotAPI(mm.URL()))
	fr := newFront(t, mm.URL())

	c := vmConfig(t, home, harness.AuthReuse)
	secret := c.Credentials[0].File
	os.MkdirAll(filepath.Dir(secret), 0o700)
	os.WriteFile(secret, []byte(fakeReal+"\n"), 0o600)
	answers := daemon.NewGuestAnswers(t.Context(), slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug})), fr.client,
		func(string) (string, string, bool) { return copilot.Name, secret, true })
	ln, err := net.Listen("tcp", harness.GuestAnswerAddr)
	if err != nil {
		t.Skipf("%s is taken here: %v", harness.GuestAnswerAddr, err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go answers.Serve("vm", conn)
		}
	}()

	cp := filepath.Join(home, "copilot")
	os.MkdirAll(cp, 0o700)
	i := slices.IndexFunc(c.Files, func(f harness.File) bool { return strings.HasSuffix(f.Rel, copilot.Settings) })
	settings := strings.Replace(c.Files[i].Content, copilot.DefaultEndpoint, api, 1)
	os.WriteFile(filepath.Join(cp, copilot.Settings), []byte(settings), 0o600)

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--no-auto-update", "--disable-client-telemetry", "--disable-builtin-mcps", "--model", itModel, "-p", "ping-one")
	cmd.Dir = t.TempDir()
	// Nothing of this account's: not even its HOME.
	cmd.Env = append(slices.Clone(c.Env), "HOME="+home, "PATH=/usr/bin:/bin", copilot.CacheEnv+"="+filepath.Join(home, "cache"), copilot.ConfigEnv+"="+cp)
	out, err := cmd.CombinedOutput()
	t.Logf("copilot -p: %v\n%s\nfake GitHub:\n%s", err, out, fr.log())
	if !fr.saw(copilot.GitHubAPI, "/copilot_internal/user") {
		t.Errorf("Copilot never asked the daemon about the account: does it still read %s?", copilot.APIURLEnv)
	}
	if err != nil || !strings.Contains(string(out), "pong one") {
		t.Error("a prompt wasn't answered")
	}
	if strings.Contains(string(out), fakeReal) {
		t.Error("Copilot saw the token")
	}
}

func httpServer(t *testing.T, h http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

// What an agent in a VM gets out of the daemon's answers: the account
// paths Copilot reads, with the token put in on the host, and nothing
// else, however it asks; an agent with no Copilot credential gets nothing.
func TestGuestAnswers(t *testing.T) {
	type req struct{ method, path, auth string }
	var seen []req
	gh := httpServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, req{r.Method, r.URL.RequestURI(), r.Header.Get("Authorization")})
		io.WriteString(w, `{"login":"fakeuser"}`)
	}))
	old := copilot.GitHubURL
	copilot.GitHubURL = gh
	t.Cleanup(func() { copilot.GitHubURL = old })
	// The daemon's answers come from the registry, whose script asks GitHub itself.
	reg, _ := harness.Get(copilot.Name)
	harness.Replace(copilot.Name, copilot.Adapter{})
	t.Cleanup(func() { harness.Replace(copilot.Name, reg) })

	home := t.TempDir()
	c := vmConfig(t, home, harness.AuthReuse)
	if env := strings.Join(c.Env, " "); !strings.Contains(env, copilot.APIURLEnv+"="+harness.GuestAnswerURL) || !c.Credentials[0].Answered {
		t.Fatalf("env %s, credentials %+v", env, c.Credentials)
	}
	if !vmConfig(t, home, harness.AuthAPIKey).Credentials[0].Answered {
		t.Error("an API key isn't answered with")
	}
	if l := vmConfig(t, home, harness.AuthLogin); len(l.Credentials) != 0 || strings.Contains(strings.Join(l.Env, " "), copilot.APIURLEnv) {
		t.Errorf("login mode is answered for: %v %+v", l.Env, l.Credentials)
	}
	secret := c.Credentials[0].File
	os.MkdirAll(filepath.Dir(secret), 0o700)
	os.WriteFile(secret, []byte(fakeReal+"\n"), 0o600)
	var log strings.Builder
	g := daemon.NewGuestAnswers(t.Context(), slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})), &http.Client{},
		func(vm string) (string, string, bool) { return copilot.Name, secret, vm == "cp-vm" })
	ask := func(vm, raw string) string {
		a, b := net.Pipe()
		go g.Serve(vm, b)
		a.SetDeadline(time.Now().Add(10 * time.Second))
		go io.WriteString(a, raw)
		out, _ := io.ReadAll(a)
		return string(out)
	}
	http1 := func(method, target string, headers ...string) string {
		return method + " " + target + " HTTP/1.1\r\nHost: 127.0.0.1:47392\r\nConnection: close\r\nAuthorization: Bearer " + copilot.VMToken + "\r\n" + strings.Join(headers, "") + "\r\n"
	}

	if out := ask("cp-vm", http1("GET", "/copilot_internal/user")); !strings.HasPrefix(out, "HTTP/1.1 200") || !strings.Contains(out, "fakeuser") || strings.Contains(out, fakeReal) {
		t.Errorf("the account: %s", out)
	}
	if len(seen) != 1 || seen[0] != (req{"GET", "/copilot_internal/user", "Bearer " + fakeReal}) {
		t.Fatalf("GitHub saw %+v", seen)
	}
	seen = nil
	for _, r := range []string{
		http1("GET", "/user"), http1("GET", "/user/repos"), http1("GET", "/repos/o/r/contents/x"), http1("POST", "/graphql"), http1("GET", "/"),
		http1("GET", "/copilot_internal/v2/token"), http1("POST", "/copilot_internal/subscribe_limited_user"), http1("GET", "/copilot_internal"),
		http1("POST", "/copilot_internal/user"), http1("DELETE", "/copilot_internal/user"), http1("GET", "/copilot_internal/users"),
		http1("GET", "/copilot_internal/user/../../user/repos"), http1("GET", "/copilot_internal/user/%2e%2e/%2e%2e/user/repos"),
		http1("GET", "/copilot_internal/user/..%2f..%2fuser"), http1("GET", "//copilot_internal/user"),
		http1("GET", "https://api.github.com/user/repos"), http1("CONNECT", "api.github.com:443"),
		http1("GET", "/user", "X-Original-URL: /copilot_internal/user\r\n", "X-HTTP-Method-Override: GET\r\n"),
		"GET /copilot_internal/user HTTP/1.1\r\nHost: x\r\nContent-Length: 5\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\nGET /user HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n",
		"nonsense\r\n\r\n",
	} {
		out := ask("cp-vm", r)
		if strings.Contains(out, fakeReal) {
			t.Errorf("%q got the token", r)
		}
		for _, s := range seen {
			if s.path != "/copilot_internal/user" || s.method != "GET" {
				t.Errorf("%q reached GitHub as %+v", r, s)
			}
		}
		if len(seen) > 0 && !strings.Contains(r, "Transfer-Encoding") {
			t.Errorf("%q reached GitHub: %+v", r, seen)
		}
		seen = nil
	}
	// Another agent's VM: closed, whatever it asks.
	if out := ask("other-vm", http1("GET", "/copilot_internal/user", "X-Vm: cp-vm\r\n")); out != "" || len(seen) != 0 {
		t.Errorf("another VM got %q (%+v)", out, seen)
	}
	os.Remove(secret)
	if out := ask("cp-vm", http1("GET", "/copilot_internal/user")); !strings.HasPrefix(out, "HTTP/1.1 502") {
		t.Errorf("with no login: %s", out)
	}
	if l := log.String(); strings.Contains(l, fakeReal) || strings.Contains(l, copilot.VMToken) || !strings.Contains(l, "path=/copilot_internal/v2/token status=404") {
		t.Errorf("log:\n%s", l)
	}
}
