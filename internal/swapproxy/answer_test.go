package swapproxy

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ServeAnswer answers a request that carries a placeholder of a binding it
// takes with that binding's secret, never sending the request on; one
// with no placeholder goes upstream as it is, and one with another
// binding's is refused.
func TestServeAnswer(t *testing.T) {
	dir := t.TempDir()
	const real = "gho_RealAnswerSecret0123456789"
	secret := filepath.Join(t.TempDir(), "acct-token")
	os.WriteFile(secret, []byte(real+"\n"), 0o600)
	otherFile := filepath.Join(t.TempDir(), "k")
	os.WriteFile(otherFile, []byte("sk-other-real"), 0o600)
	up, roots := upstream(t)
	logs := &logBuf{}
	p := startLog(t, t.Context(), dir, up, roots, logs)
	ph, err := p.Bind("acct-token", "gho_", secret, []string{modelHost})
	if err != nil {
		t.Fatal(err)
	}
	ph2, err := p.Bind("other", "sk-", otherFile, []string{anthropic})
	if err != nil {
		t.Fatal(err)
	}
	var gotSecret, gotAuth string
	// No binding it takes yet: its host isn't intercepted for it.
	p2 := start(t, t.Context(), t.TempDir(), up, roots)
	p2.ServeAnswer(acctHost, "/internal", func(id string) bool { return id == "acct-token" }, func(http.ResponseWriter, *http.Request, []byte) {})
	if p2.swaps(acctHost) {
		t.Error("intercepted with no binding the answer takes")
	}
	if _, err := p2.Bind("acct-token", "gho_", secret, []string{modelHost}); err != nil || !p2.swaps(acctHost) {
		t.Errorf("not intercepted with its binding: %v", err)
	}
	err = p.ServeAnswer(acctHost, "/internal", func(id string) bool { return id == "acct-token" }, func(w http.ResponseWriter, r *http.Request, s []byte) {
		gotSecret, gotAuth = string(s), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"answered":true}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	c := client(t, p, roots)
	code, body := do(t, c, "GET", "https://"+acctHost+"/internal/user", http.Header{"Authorization": {"Bearer " + ph}}, "")
	if code != 200 || body != `{"answered":true}` || gotSecret != real || gotAuth != "Bearer "+ph {
		t.Errorf("answered: %d %q secret %q auth %q", code, body, gotSecret, gotAuth)
	}
	// No placeholder: the upstream answers, untouched.
	gotSecret = ""
	code, body = do(t, c, "GET", "https://"+acctHost+"/internal/user", http.Header{"Authorization": {"Bearer own-token"}}, "")
	if code != 200 || body != acctHost+" auth=Bearer own-token key=" || gotSecret != "" {
		t.Errorf("pass-through: %d %q", code, body)
	}
	// Another binding's placeholder: refused, and never answered with.
	code, body = do(t, c, "GET", "https://"+acctHost+"/internal/user", http.Header{"Authorization": {"Bearer " + ph2}}, "")
	if code != 403 || gotSecret != "" || strings.Contains(body, "real") {
		t.Errorf("another binding's: %d %q", code, body)
	}
	// Elsewhere on that host the placeholder isn't for it: refused.
	code, _ = do(t, c, "GET", "https://"+acctHost+"/user", http.Header{"Authorization": {"Bearer " + ph}}, "")
	if code != 403 {
		t.Errorf("outside the answer: %d", code)
	}
	if l := logs.String(); strings.Contains(l, "RealAnswer") || strings.Contains(l, "sk-other-real") {
		t.Errorf("a secret in the log: %s", l)
	}
}
