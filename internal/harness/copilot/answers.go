package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// GitHubURL is where the copilot_internal endpoints are (a test's mock
// replaces it).
var GitHubURL = "https://" + GitHubAPI

// hopHeaders belong to one connection, not the request: a pass-through
// never forwards them (RFC 9110 §7.6.1), nor the agent's proxy login.
var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection",
	"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Host"}

// Paths are GitHub's Copilot paths: the only part of api.github.com a
// Copilot agent's requests reach with the real token (Answers).
var Paths = []string{"/copilot_internal", "/copilot"}

// GuestPaths are the paths of api.github.com Copilot reads about the
// account and its policies (1.0.129), each a GET. A VM's agent reaches
// these and no others with the real token: copilot_internal also has
// paths that change the account (a sign-up) or answer with a credential.
var GuestPaths = []string{
	"/copilot_internal/user",
	"/copilot_internal/managed_settings",
	"/copilot_internal/team_customizations",
	"/copilot_internal/content_exclusion",
	"/copilot/mcp_registry",
}

func guestAnswers() []harness.Answer {
	var out []harness.Answer
	for _, p := range GuestPaths {
		out = append(out, harness.Answer{Host: GitHubAPI, Path: p, Serve: serveGuest})
	}
	return out
}

// serveGuest is ServeGitHub for reads alone.
func serveGuest(w http.ResponseWriter, r *http.Request, secret []byte, client *http.Client) {
	if r.Method != http.MethodGet {
		http.Error(w, "agentyard: only GET here", http.StatusMethodNotAllowed)
		return
	}
	ServeGitHub(w, r, secret, client)
}

// ServeGitHub passes a request the agent's Copilot made, with its
// placeholder, to AnswerHost under one of Paths on to api.github.com, as
// it is (any method, its headers and body) but with the real token, and
// passes GitHub's answer back as it is. The daemon makes it, on the
// host: the token never reaches the agent, and it reaches GitHub only
// for Copilot's paths (the proxy routes nothing else here), so it can't
// push, read a repository or change the account. Which endpoints those
// paths hold is GitHub's business: agentyard keeps no list of them.
func ServeGitHub(w http.ResponseWriter, r *http.Request, secret []byte, client *http.Client) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, GitHubURL+r.URL.EscapedPath()+query(r), r.Body)
	if err != nil {
		http.Error(w, "agentyard: bad request", http.StatusBadRequest)
		return
	}
	req.ContentLength = r.ContentLength
	req.Header = r.Header.Clone()
	for _, h := range hopHeaders {
		req.Header.Del(h)
	}
	scheme := "Bearer"
	if s, _, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(s, "token") {
		scheme = "token"
	}
	req.Header.Set("Authorization", scheme+" "+string(secret))
	res, err := client.Do(req)
	if err != nil {
		http.Error(w, "agentyard: GitHub couldn't be reached from the host", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	for k, v := range res.Header {
		if !slices.ContainsFunc(hopHeaders, func(h string) bool { return strings.EqualFold(h, k) }) {
			w.Header()[k] = v
		}
	}
	w.WriteHeader(res.StatusCode)
	// Streamed, so a long answer (an event stream) flows as GitHub sends it.
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}

func query(r *http.Request) string {
	if r.URL.RawQuery == "" {
		return ""
	}
	return "?" + r.URL.RawQuery
}

// LookupClient is how Lookup reaches GitHub (a test's mock replaces it).
var LookupClient = &http.Client{Timeout: 15 * time.Second}

// Lookup asks GitHub, on the host with the real token, for the account's
// Copilot endpoints and plan: a VM's Copilot can't (api.github.com is
// closed there), so it's told its API endpoint instead (copilotUrl).
func Lookup(ctx context.Context, token string) (harness.LoginMeta, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, GitHubURL+"/copilot_internal/user", nil)
	if err != nil {
		return harness.LoginMeta{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	res, err := LookupClient.Do(req)
	if err != nil {
		return harness.LoginMeta{}, errors.New("copilot: GitHub couldn't be reached for the account's endpoints")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return harness.LoginMeta{}, fmt.Errorf("copilot: GitHub answered %d for the account's endpoints", res.StatusCode)
	}
	var v struct {
		Plan      string `json:"copilot_plan"`
		Endpoints struct {
			API string `json:"api"`
		} `json:"endpoints"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v); err != nil {
		return harness.LoginMeta{}, fmt.Errorf("copilot: the account's endpoints aren't the expected JSON: %v", err)
	}
	m := harness.LoginMeta{SubscriptionType: v.Plan}
	if api := strings.TrimSuffix(v.Endpoints.API, "/"); APIEndpoint(api) {
		m.API = api
	}
	return m, nil
}
