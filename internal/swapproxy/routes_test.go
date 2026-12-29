package swapproxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// do sends a request through c and returns the upstream's answer, which
// it un-reverses when it came from the upstream (200, not the proxy's).
func do(t *testing.T, c *http.Client, method, url string, h http.Header, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if h != nil {
		req.Header = h
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode == 200 && !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		return 200, reverse(string(b))
	}
	return res.StatusCode, string(b)
}

// A placeholder shaped like the real token (a fixed prefix) is swapped
// wherever it sits in a header value, as a whole: the secret goes out as
// it is in its file, with its own prefix, never doubled.
func TestPrefixedPlaceholder(t *testing.T) {
	dir := t.TempDir()
	const real = "ghu_RealSecretValue0123456789abcdefABCD"
	secret := filepath.Join(t.TempDir(), "gh")
	os.WriteFile(secret, []byte(real+"\n"), 0o600)
	other2 := filepath.Join(t.TempDir(), "k")
	os.WriteFile(other2, []byte("sk-real-second-key"), 0o600)
	up, roots := upstream(t)
	logs := &logBuf{}
	p := startLog(t, t.Context(), dir, up, roots, logs)
	ph, err := p.Bind("gh-login", "gho_", secret, []string{modelHost})
	if err != nil {
		t.Fatal(err)
	}
	ph2, err := p.Bind("key", "sk-", other2, []string{modelHost, anthropic})
	if err != nil {
		t.Fatal(err)
	}
	// What a harness that checks the shape sees: the prefix, then only
	// letters and digits, as a real token has.
	if !regexp.MustCompile(`^gho_[A-Za-z0-9]{30,}$`).MatchString(ph) || !strings.HasPrefix(ph2, "sk-smph") {
		t.Fatalf("placeholders %q %q", ph, ph2)
	}
	c := client(t, p, roots)
	url := "https://" + modelHost + "/v1/chat"

	for _, tc := range []struct{ name, in, want string }{
		{"token scheme", "token " + ph, "token " + real},
		{"bearer", "Bearer " + ph, "Bearer " + real},
		{"bare", ph, real},
		{"mid-value", "a=1; key=" + ph + "; b=2", "a=1; key=" + real + "; b=2"},
		{"twice", ph + "," + ph, real + "," + real},
		{"two bindings in one value", ph + " " + ph2, real + " sk-real-second-key"},
	} {
		code, body := do(t, c, "GET", url, http.Header{"Authorization": {tc.in}}, "")
		if code != 200 || body != modelHost+" auth="+tc.want+" key=" {
			t.Errorf("%s: %d %q", tc.name, code, body)
		}
	}
	// Only the whole placeholder is swapped: its rest without the prefix
	// (or with another) is sent as it is.
	rest := strings.TrimPrefix(ph, "gho_")
	for _, v := range []string{rest, "ghp_" + rest} {
		if code, body := do(t, c, "GET", url, http.Header{"Authorization": {"token " + v}}, ""); code != 200 || body != modelHost+" auth=token "+v+" key=" {
			t.Errorf("partial %q: %d %q", v, code, body)
		}
	}
	// Bodies aren't rewritten: a placeholder there reaches the upstream as
	// the placeholder (the headers' is still swapped).
	js := `{"token":"` + ph + `"}`
	code, body := do(t, c, "POST", "https://"+modelHost+"/body", http.Header{"Authorization": {"Bearer " + ph}, "Content-Type": {"application/x"}}, js)
	if code != 200 || body != modelHost+" auth=Bearer "+real+" key= body="+js {
		t.Errorf("body: %d %q", code, body)
	}
	// The upstream echoing the secret: the agent gets the placeholder back.
	code, body = do(t, c, "GET", "https://"+modelHost+"/echo", http.Header{"Authorization": {"token " + ph}}, "")
	if code != 200 || strings.Contains(body, "RealSecret") || !strings.Contains(reverse(body), "auth=token "+ph) {
		t.Errorf("echo: %d %q", code, body)
	}

	// Never to a host outside the binding: refused at a swap host...
	code, body = do(t, c, "GET", "https://"+anthropic+"/v1/messages", http.Header{"Authorization": {"token " + ph}}, "")
	if code != 403 || strings.Contains(body, "RealSecret") {
		t.Errorf("another swap host: %d %q", code, body)
	}
	// ...even beside a placeholder that is for that host.
	code, body = do(t, c, "GET", "https://"+anthropic+"/v1/messages", http.Header{"Authorization": {"token " + ph}, "X-Api-Key": {ph2}}, "")
	if code != 403 || strings.Contains(body, "real") {
		t.Errorf("beside a good one: %d %q", code, body)
	}
	// ...a placeholder in the body of a request to another swap host is
	// left as it is (bodies aren't looked at)...
	code, body = do(t, c, "POST", "https://"+anthropic+"/body", http.Header{"X-Api-Key": {ph2}}, js)
	if code != 200 || !strings.Contains(body, "body="+js) || strings.Contains(body, "RealSecret") {
		t.Errorf("body to another host: %d %q", code, body)
	}
	// ...and spliced untouched to any other.
	if code, body := do(t, c, "GET", "https://"+other+"/", http.Header{"Authorization": {"token " + ph}}, ""); code != 200 || body != other+" auth=token "+ph+" key=" {
		t.Errorf("spliced: %d %q", code, body)
	}

	// The same id with another prefix gets a new placeholder; whoever runs
	// with the old one goes on with it.
	ph3, err := p.Bind("gh-login", "github_pat_", secret, []string{modelHost})
	if err != nil || ph3 == ph || !strings.HasPrefix(ph3, "github_pat_smph") {
		t.Fatalf("new prefix: %q %v", ph3, err)
	}
	if _, body := do(t, c, "GET", url, http.Header{"Authorization": {"token " + ph3}}, ""); body != modelHost+" auth=token "+real+" key=" {
		t.Errorf("new prefix swap: %q", body)
	}
	if _, body := do(t, c, "GET", url, http.Header{"Authorization": {"token " + ph}}, ""); body != modelHost+" auth=token "+real+" key=" {
		t.Errorf("the placeholder from before: %q", body)
	}
	if again, _ := p.Bind("gh-login", "gho_", secret, []string{modelHost}); again != ph {
		t.Errorf("back to the first prefix: %q, not %q", again, ph)
	}
	if l := logs.String(); strings.Contains(l, "RealSecret") || strings.Contains(l, "sk-real") {
		t.Errorf("a secret in the log: %s", l)
	}
	if b := mustRead(t, filepath.Join(dir, "bindings.json")); strings.Contains(b, "RealSecret") {
		t.Errorf("a secret in bindings.json: %s", b)
	}
}

// A binding may limit its secret to some paths on a host; a request the
// proxy answers itself never leaves.
func TestRoutes(t *testing.T) {
	dir := t.TempDir()
	const real = "real-routed-secret-41"
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte(real), 0o600)
	up, roots := upstream(t)
	logs := &logBuf{}
	ctx, cancel := context.WithCancel(t.Context())
	p := startLog(t, ctx, dir, up, roots, logs)
	routes := []Route{{Host: modelHost}, {Host: acctHost, Paths: []string{"/internal/"}}}
	ph, err := p.BindRoutes("routed", "gho_", secret, routes)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := p.BindRoutes("routed", "gho_", secret, routes); again != ph {
		t.Error("the same routes changed the placeholder")
	}
	c := client(t, p, roots)
	auth := http.Header{"Authorization": {"token " + ph}}
	swapped := func(host, path string) bool {
		t.Helper()
		code, body := do(t, c, "GET", "https://"+host+path, auth.Clone(), "")
		if strings.Contains(body, real) != (code == 200) {
			t.Errorf("%s%s: %d %q", host, path, code, body)
		}
		if code != 200 && code != 403 {
			t.Errorf("%s%s: %d", host, path, code)
		}
		return code == 200
	}
	for path, want := range map[string]bool{
		"/anything/at/all": true, // modelHost: any path
	} {
		if swapped(modelHost, path) != want {
			t.Errorf("%s%s", modelHost, path)
		}
	}
	for path, want := range map[string]bool{
		"/internal":                 true,
		"/internal/":                true,
		"/internal/v2/token":        true,
		"/internal/v2/token?x=1":    true,
		"/internalx":                false,
		"/user":                     false,
		"/":                         false,
		"/INTERNAL/v2/token":        false,
		"/internal/../user":         false,
		"/internal/%2e%2e/user":     false,
		"/internal/..%2Fuser":       false,
		"//internal/v2":             false,
		"/internal/./v2":            false,
		"/other/internal/v2/token":  false,
		"/internal%2F..%2Fuser":     false,
		"/internal/v2//token":       false,
		"/internal/v2/token/../../": false,
	} {
		if swapped(acctHost, path) != want {
			t.Errorf("%s%s: want swapped %v", acctHost, path, want)
		}
	}
	// A request carrying no placeholder goes anywhere on the host, as it is.
	if code, body := do(t, c, "GET", "https://"+acctHost+"/user", http.Header{"Authorization": {"token mine"}}, ""); code != 200 || body != acctHost+" auth=token mine key=" {
		t.Errorf("no placeholder: %d %q", code, body)
	}

	// The proxy answers /internal/user itself: the handler sees the
	// placeholder, never the secret, and the upstream sees nothing.
	var seen []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+strings.Join(BindingsOf(r), ","))
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"login": "agent"})
	})
	if err := p.Serve(acctHost, "/internal/user", h); err != nil {
		t.Fatal(err)
	}
	code, body := do(t, c, "GET", "https://"+acctHost+"/internal/user", auth.Clone(), "")
	if code != 200 || strings.TrimSpace(body) != `{"login":"agent"}` || len(seen) != 1 || seen[0] != "GET /internal/user token "+ph+" routed" {
		t.Errorf("served here: %d %q %q", code, body, seen)
	}
	// Under the path too, and with no placeholder (BindingsOf empty).
	do(t, c, "GET", "https://"+acctHost+"/internal/user/x", http.Header{}, "")
	if len(seen) != 2 || seen[1] != "GET /internal/user/x  " {
		t.Errorf("under the path: %q", seen)
	}
	// A sibling path still goes upstream, swapped.
	if !swapped(acctHost, "/internal/users") {
		t.Error("a sibling of the served path")
	}
	// A path that only resolves to the served one isn't served: it's
	// refused, as the binding doesn't cover it.
	if swapped(acctHost, "/user/../internal/user") || len(seen) != 2 {
		t.Errorf("an unclean path was served: %q", seen)
	}
	// A host no binding names, only answered here: the proxy still
	// terminates TLS for it (no upstream has a certificate for it).
	if err := p.Serve(localHost, "/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `"local"`)
	})); err != nil {
		t.Fatal(err)
	}
	if code, body := do(t, c, "GET", "https://"+localHost+"/anything", nil, ""); code != 200 || body != `"local"` {
		t.Errorf("a host only answered here: %d %q", code, body)
	}
	// Removed: forwarded again (and swapped, the path being covered).
	p.Serve(acctHost, "/internal/user", nil)
	if !swapped(acctHost, "/internal/user") || len(seen) != 2 {
		t.Errorf("after removal: %q", seen)
	}

	// Refused at Bind and Serve: hosts outside the CA, unclean paths.
	for _, r := range [][]Route{
		{{Host: "evil.example"}},
		{{Host: acctHost, Paths: []string{"internal"}}},
		{{Host: acctHost, Paths: []string{"/a/../b"}}},
		{{Host: acctHost, Paths: []string{"//a"}}},
	} {
		if _, err := p.BindRoutes("bad", "", secret, r); err == nil {
			t.Errorf("bound %v", r)
		}
	}
	if p.Serve("evil.example", "/", h) == nil || p.Serve(acctHost, "x", h) == nil {
		t.Error("Serve took a host outside the CA, or a relative path")
	}

	// A host with paths in one route and none in another: any path.
	ph2, err := p.BindRoutes("merged", "", secret, []Route{{Host: acctHost, Paths: []string{"/a"}}, {Host: acctHost}})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := do(t, c, "GET", "https://"+acctHost+"/zzz", http.Header{"Authorization": {"Bearer " + ph2}}, ""); code != 200 || !strings.Contains(body, real) {
		t.Errorf("merged routes: %d %q", code, body)
	}

	// Saved: a new daemon keeps the placeholder and its paths.
	cancel()
	time.Sleep(50 * time.Millisecond)
	var saved []Binding
	json.Unmarshal([]byte(mustRead(t, filepath.Join(dir, "bindings.json"))), &saved)
	i := slices.IndexFunc(saved, func(b Binding) bool { return b.ID == "routed" })
	if i < 0 || !slices.Equal(saved[i].Paths[acctHost], []string{"/internal/"}) || saved[i].Paths[modelHost] != nil {
		t.Errorf("saved: %+v", saved)
	}
	p2 := startLog(t, t.Context(), dir, up, roots, logs)
	c = client(t, p2, roots)
	if again, _ := p2.BindRoutes("routed", "gho_", secret, routes); again != ph {
		t.Error("a restart changed the placeholder")
	}
	if code, _ := do(t, c, "GET", "https://"+acctHost+"/user", auth.Clone(), ""); code != 403 {
		t.Errorf("after restart, /user: %d", code)
	}
	if code, body := do(t, c, "GET", "https://"+acctHost+"/internal/x", auth.Clone(), ""); code != 200 || !strings.Contains(body, real) {
		t.Errorf("after restart, /internal/x: %d %q", code, body)
	}
	// Another login of the same account, for other paths: what runs with the
	// placeholder goes on, there and nowhere else.
	if ph3, _ := p2.BindRoutes("routed", "gho_", secret, []Route{{Host: acctHost, Paths: []string{"/other"}}}); ph3 != ph {
		t.Error("new paths took the placeholder from whoever runs with it")
	}
	if code, body := do(t, c, "GET", "https://"+acctHost+"/other", auth.Clone(), ""); code != 200 || !strings.Contains(body, real) {
		t.Errorf("the new path: %d %q", code, body)
	}
	for _, u := range []string{acctHost + "/internal/x", modelHost + "/v1"} { // refused, or passed on as it is
		if code, body := do(t, c, "GET", "https://"+u, auth.Clone(), ""); strings.Contains(body, real) {
			t.Errorf("%s, no longer its: %d %q", u, code, body)
		}
	}
	// Another file is another secret: nothing of before stands for it.
	if ph4, _ := p2.BindRoutes("routed", "gho_", filepath.Join(dir, "another"), routes); ph4 == ph {
		t.Error("another file kept the placeholder")
	}
	if l := logs.String(); strings.Contains(l, real) || !strings.Contains(l, "answered here") || !strings.Contains(l, "isn't for") {
		t.Errorf("log: %s", l)
	}
}

// Bind is BindRoutes with any path: nothing about paths is saved, so a
// bindings.json from before paths reads the same.
func TestBindHasNoPaths(t *testing.T) {
	dir := t.TempDir()
	up, roots := upstream(t)
	p := start(t, t.Context(), dir, up, roots)
	if _, err := p.Bind("plain", "", "/nonexistent", []string{anthropic}); err != nil {
		t.Fatal(err)
	}
	if b := mustRead(t, filepath.Join(dir, "bindings.json")); strings.Contains(b, "paths") {
		t.Errorf("bindings.json: %s", b)
	}
	b := Binding{Hosts: []string{anthropic}}
	if !b.allows(anthropic, "/x/../y") || b.allows(google, "/") {
		t.Error("allows without paths")
	}
}

// A placeholder that was replaced (another kind of login, with another
// prefix) stands for its account's login as it is now, in this daemon and the
// next: only where that one may go, and it's never in an answer.
func TestEarlierPlaceholder(t *testing.T) {
	dir := t.TempDir()
	const real = "real-second-login-77"
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte(real), 0o600)
	up, roots := upstream(t)
	ctx, cancel := context.WithCancel(t.Context())
	p := start(t, ctx, dir, up, roots)
	key, err := p.BindRoutes("acct", "sk-", secret, []Route{{Host: acctHost}, {Host: modelHost}})
	if err != nil {
		t.Fatal(err)
	}
	signIn, err := p.BindRoutes("acct", "", secret, []Route{{Host: acctHost, Paths: []string{"/api"}}})
	if err != nil || signIn == key {
		t.Fatalf("%q %v", signIn, err)
	}
	look := func(p *Proxy, when string) {
		t.Helper()
		c := client(t, p, roots)
		for _, ph := range []string{key, signIn} {
			h := http.Header{"Authorization": {"Bearer " + ph}}
			if code, body := do(t, c, "GET", "https://"+acctHost+"/api/x", h.Clone(), ""); code != 200 || !strings.Contains(body, real) {
				t.Errorf("%s: /api: %d %q", when, code, body)
			}
			for _, u := range []string{acctHost + "/token", modelHost + "/v1"} {
				if code, body := do(t, c, "GET", "https://"+u, h.Clone(), ""); strings.Contains(body, real) {
					t.Errorf("%s: %s: %d %q", when, u, code, body)
				}
			}
		}
	}
	look(p, "at once")
	cancel()
	time.Sleep(50 * time.Millisecond)
	look(start(t, t.Context(), dir, up, roots), "after a restart")
}
