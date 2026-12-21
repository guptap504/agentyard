package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// GitHubURL is where the copilot_internal endpoints are (a test's mock
// replaces it).
var GitHubURL = "https://" + GitHubAPI

// forwardHeaders are the request headers an answer passes on to GitHub.
var forwardHeaders = []string{"Accept", "User-Agent", "X-Github-Api-Version", "Copilot-Integration-Id", "Editor-Version",
	"Editor-Plugin-Version", "If-None-Match", "X-Request-Id"}

// answerHeaders are the response headers it passes back.
var answerHeaders = []string{"Content-Type", "Etag", "Cache-Control", "X-Github-Request-Id", "Retry-After", "X-Ratelimit-Remaining", "X-Ratelimit-Reset"}

// maxAnswer bounds an answer's body (they're small JSON documents).
const maxAnswer = 4 << 20

// ServeInternal answers a request for copilot_internal/… (the account,
// its plan's endpoints, its managed settings) that the agent's Copilot
// made with its placeholder, to AnswerHost: the daemon makes the same
// request to api.github.com with the real token, on the host, and
// answers with GitHub's answer. The token never leaves the host but to GitHub, and the
// agent can ask GitHub nothing else with it: only reads under
// copilot_internal.
func ServeInternal(w http.ResponseWriter, r *http.Request, secret []byte, client *http.Client) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "agentyard: only reads of copilot_internal are answered", http.StatusForbidden)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, GitHubURL+r.URL.EscapedPath()+query(r), nil)
	if err != nil {
		http.Error(w, "agentyard: bad request", http.StatusBadRequest)
		return
	}
	for _, h := range forwardHeaders {
		if v := r.Header.Values(h); len(v) > 0 {
			req.Header[http.CanonicalHeaderKey(h)] = v
		}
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
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		http.Error(w, "agentyard: GitHub's answer was cut short", http.StatusBadGateway)
		return
	}
	// GitHub never echoes the token, but if it did, it stays here.
	body = bytes.ReplaceAll(body, secret, []byte("[redacted]"))
	for _, h := range answerHeaders {
		if v := res.Header.Values(h); len(v) > 0 {
			w.Header()[http.CanonicalHeaderKey(h)] = v
		}
	}
	w.WriteHeader(res.StatusCode)
	w.Write(body)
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
