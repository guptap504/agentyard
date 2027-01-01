package front

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
)

// "ask-web@far" asks web@far, though it has "ask-web" in it, in whichever
// order the peers were given.
func TestTheLongerPeerIsAsked(t *testing.T) {
	for _, peers := range [][]string{{"web", "web@far", "api"}, {"web@far", "api", "web"}} {
		for _, p := range peers {
			said := "please ask-" + p + " now"
			for _, turn := range script(harness.Check{}, peers).Turns {
				if turn.Match != "" && strings.Contains(said, turn.Match) {
					if turn.Match != "ask-"+p {
						t.Errorf("peers %q: %q is answered by the turn for %q", peers, said, turn.Match)
					}
					break
				}
			}
		}
	}
}

// Each harness says what its service answers besides a model's words, at its
// own hosts only, and a request with no good login gets none of it.
func TestWhatServicesSay(t *testing.T) {
	f := &Front{Dir: t.TempDir(), Keys: map[string]string{"good": "codex.vm"}}
	if err := f.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.out.Close() }) // Windows removes no open file
	for _, c := range []struct {
		at, key string
		status  int
		has     string
	}{
		{"https://api.anthropic.com/api/hello", "", 200, `"hello"`},
		{"https://api.anthropic.com/api/event_logging/batch", "good", 200, "{}"},
		{"https://api.anthropic.com/api/event_logging/batch", "", 401, "not a login's key"},
		{"https://api.github.com/copilot_internal/user", "good", 200, `"quota_snapshots"`},
		{"https://api.github.com/copilot_internal/user", "bad", 401, ""},
		{"https://api.github.com/user", "good", 200, `"fakeuser"`},
		{"https://api.github.com/else", "good", 404, "Not Found"},
		{"https://api.individual.githubcopilot.com/models", "good", 200, `"claude-haiku-4.5"`},
		{"https://api.individual.githubcopilot.com/meta", "good", 200, `"models"`},
		{"https://api.individual.githubcopilot.com/x/enabled", "good", 200, `"enabled":false`},
		{"https://chatgpt.com/backend-api/wham/accounts/check", "good", 200, `"default_account_id":"acct-1"`},
		{"https://api.openai.com/v1/models", "good", 200, `"gpt-5.5"`},
		{"https://api.openai.com/v1/models", "bad", 401, "not a login's key"},
	} {
		r := httptest.NewRequest("GET", c.at, nil)
		r.Header.Set("Chatgpt-Account-Id", "acct-1")
		if c.key != "" {
			r.Header.Set("Authorization", "Bearer "+c.key)
		}
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		if b := w.Body.String(); w.Code != c.status || !strings.Contains(strings.ReplaceAll(b, ": ", ":"), c.has) || !json.Valid([]byte(b)) {
			t.Errorf("%s with %q: %d %s", c.at, c.key, w.Code, b)
		}
		if r.Host == "api.github.com" && w.Header().Get("X-GitHub-Request-Id") == "" {
			t.Errorf("%s: no request id", c.at)
		}
	}
	for host, want := range map[string]bool{
		"api.anthropic.com": true, "API.OpenAI.com.": true, "telemetry.individual.githubcopilot.com": true, "api.groq.com": true, "openrouter.ai": true,
		"generativelanguage.googleapis.com": true, "platform.claude.com": true, "auth.openai.com": true, "oauth2.googleapis.com": true,
		"githubcopilot.com": false, "example.com": false, "github.com": false, "": false,
	} {
		if f.Played(host) != want {
			t.Errorf("%q played: %v", host, !want)
		}
	}
	if checkOf("agy.vm").Args["toolSummary"] == "" || len(checkOf("claude").Args)+len(checkOf("nobody").Args) != 0 {
		t.Error("a harness's arguments aren't its own")
	}
}

// A login never goes to a script, nor what may be one.
func TestAnswerGetsNoLogin(t *testing.T) {
	var got harness.CheckRequest
	f := &Front{services: []service{{Answer: func(q harness.CheckRequest) *harness.CheckAnswer { got = q; return nil }, hosts: []string{"a.example"}}}}
	r := httptest.NewRequest("GET", "https://a.example/x?key=secret-1", nil)
	for _, h := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key", "Cookie", "X-Auth-Token", "Proxy-Authorization"} {
		r.Header.Set(h, "secret-1")
	}
	r.Header.Set("Accept", "x")
	f.answer(r, true)
	b, _ := json.Marshal(got)
	if got.Path != "/x" || got.Headers["accept"] != "x" || strings.Contains(string(b), "secret-1") || got.Method != http.MethodGet {
		t.Errorf("it was told %s", b)
	}
}
