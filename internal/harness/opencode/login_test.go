package opencode

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// Every secret the fake stores hold has this in it: nothing agentyard
// writes, keeps or says may.
const refreshMark = "REFRESHSECRET"

// v2Store is a fake OpenCode 2.x data dir: its database's credential
// table (2.2.6's and 2.6.6's shape), each row {integration, value, active}.
func v2Store(t *testing.T, rows ...[3]any) string {
	t.Helper()
	d := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(d, dbName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE credential (id text PRIMARY KEY, integration_id text, label text NOT NULL, value text NOT NULL, connector_id text, method_id text, active integer, time_created integer NOT NULL, time_updated integer NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if _, err := db.Exec("INSERT INTO credential VALUES (?, ?, 'x', ?, NULL, NULL, ?, ?, ?)", fmt.Sprint(i), r[0], r[1], r[2], i, i); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func v1Store(t *testing.T, auth string) string {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, legacyName), []byte(auth), 0o600); err != nil {
		t.Fatal(err)
	}
	return d
}

func oauth(method, access string, expires int64, meta string) string {
	if meta == "" {
		meta = "{}"
	}
	return fmt.Sprintf(`{"type":"oauth","methodID":%q,"refresh":"%s-%s","access":%q,"expires":%d,"metadata":%s}`, method, refreshMark, access, access, expires, meta)
}

// Each credential shape and provider, in a 2.x database: a key, sign-ins
// with and without expiry and their kept metadata, the active one of a
// provider's several, and why the rest can't be used.
func TestReadAccountV2(t *testing.T) {
	exp := time.Now().Add(time.Hour).UnixMilli()
	d := v2Store(t,
		[3]any{"anthropic", `{"type":"key","key":"sk-ant-old"}`, 0},
		[3]any{"anthropic", `{"type":"key","key":"sk-ant-active"}`, 1},
		[3]any{"openai", oauth("chatgpt-token-sharing", "eyJchatgpt", exp, `{"clientID":"cl-1","scopes":["openid"],"email":"me@example.com","models":[{"id":"gpt"}]}`), 1},
		[3]any{"github-copilot", oauth("device", "gho_copilot", 0, `{"apiEndpoint":"https://api.individual.githubcopilot.com"}`), 1},
		[3]any{"opencode", oauth("device", "zen-access", exp, `{"orgID":"org_1","server":"https://opencode.ai/console"}`), 1},
		[3]any{"google-ai-plan", oauth("google", "ya29.access", exp, `{"email":"me@example.com","sub":"1","dpopKey":{"d":"PRIVATE"}}`), 1},
		[3]any{"groq", `{"type":"key","key":"gsk_legacy","configuration":{"x":"y"}}`, 1},
		[3]any{"amazon-bedrock", `{"type":"key","key":"AKIA"}`, 1},
		[3]any{"azure", `{"type":"external","methodID":"azure-cli"}`, 1},
		[3]any{"custom-llm", `{"type":"key","key":"ck-1"}`, 1},
		[3]any{"gitlab", oauth("pkce", "glpat", exp, ""), 1},
	)
	for _, c := range []struct {
		account, token, kind, method string
		expires                      int64
		meta                         map[string]any
	}{
		{"anthropic", "sk-ant-active", "key", "", 0, nil},
		{"openai", "eyJchatgpt", "oauth", "chatgpt-token-sharing", exp, map[string]any{"clientID": "cl-1", "scopes": []any{"openid"}, "email": "me@example.com"}},
		{"github-copilot", "gho_copilot", "oauth", "device", 0, map[string]any{"apiEndpoint": "https://api.individual.githubcopilot.com"}},
		{"opencode", "zen-access", "oauth", "device", exp, map[string]any{"orgID": "org_1"}},
		{"google-ai-plan", "ya29.access", "oauth", "google", exp, map[string]any{"email": "me@example.com", "sub": "1"}},
		{"groq", "gsk_legacy", "key", "", 0, nil},
	} {
		l, err := ReadAccount(d, c.account)
		if err != nil {
			t.Errorf("%s: %v", c.account, err)
			continue
		}
		if l.AccessToken != c.token || l.AuthMethod != c.account || l.TokenType != c.kind || l.ExpiresAt != c.expires {
			t.Errorf("%s: %v %+v", c.account, l, l.LoginMeta)
		}
		if m, _ := l.Fields["method"].(string); m != c.method {
			t.Errorf("%s: method %q", c.account, m)
		}
		got, _ := json.Marshal(l.Fields["metadata"])
		want, _ := json.Marshal(c.meta)
		if c.meta == nil {
			want = []byte("null")
		}
		if string(got) != string(want) {
			t.Errorf("%s: kept metadata %s, want %s", c.account, got, want)
		}
		b, _ := json.Marshal(l.LoginMeta)
		if strings.Contains(string(b), refreshMark) || strings.Contains(string(b), "PRIVATE") || strings.Contains(fmt.Sprintf("%v %#v", l, l), c.token) {
			t.Errorf("%s: a secret in the meta or the printed login: %s", c.account, b)
		}
	}
	for account, why := range map[string]string{
		"amazon-bedrock": "SigV4",
		"azure":          "kept by another tool",
		"custom-llm":     "doesn't know where OpenCode sends",
		"gitlab":         "GitLab instance",
		"xai":            "has no xAI login; it has: Amazon Bedrock API key, Anthropic API key",
	} {
		_, err := ReadAccount(d, account)
		if !errors.Is(err, harness.ErrNoLogin) || !strings.Contains(err.Error(), why) || strings.Contains(err.Error(), refreshMark) {
			t.Errorf("%s: %v", account, err)
		}
	}
	list, err := Accounts(d)
	if err != nil || len(list) != 10 {
		t.Fatalf("accounts %d %v", len(list), err)
	}
	b, _ := json.Marshal(list)
	if strings.Contains(string(b), refreshMark) || strings.Contains(string(b), "sk-ant") || strings.Contains(string(b), "gho_copilot") {
		t.Errorf("a secret in the list: %s", b)
	}
	if m, ok := first(reusable(list), time.Now()); !ok || m.AuthMethod != "anthropic" {
		t.Errorf("default pick %+v", m)
	}
	for _, m := range reusable(list) {
		if m.Unusable() != "" {
			t.Errorf("reusable: %+v", m)
		}
	}
}

// Sign-ins whose token would go elsewhere aren't reused: a GitHub
// Enterprise one, another Console's, an unknown Copilot endpoint, one
// with no access token, a Claude Pro/Max one (no such sign-in in 2.6.6).
func TestUnusableSignIns(t *testing.T) {
	for name, c := range map[string]struct{ id, value, why string }{
		"enterprise": {"github-copilot", oauth("device", "gho_x", 0, `{"enterpriseUrl":"company.ghe.com"}`), "GitHub Enterprise"},
		"endpoint":   {"github-copilot", oauth("device", "gho_x", 0, `{"apiEndpoint":"https://evil.example"}`), "isn't one agentyard swaps"},
		"console":    {"opencode", oauth("device", "z", 1, `{"server":"https://console.example"}`), "another OpenCode Console"},
		"no access":  {"xai", oauth("device", "", 1, ""), "no access token"},
		"claude pro": {"anthropic", oauth("oauth", "sk-ant-oat01-x", 1, ""), "no Claude Pro/Max sign-in"},
		"method":     {"openai", oauth("chatgpt-new", "x", 1, ""), "chatgpt-new sign-in"},
	} {
		_, err := ReadAccount(v2Store(t, [3]any{c.id, c.value, 1}), c.id)
		if !errors.Is(err, harness.ErrNoLogin) || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// OpenCode 1.x's auth.json: keys and sign-ins (their methods as 2.x
// imports them), and its Copilot sign-in, whose GitHub token is the
// refresh token, refused.
func TestReadAccountV1(t *testing.T) {
	d := v1Store(t, `{
  "anthropic": {"type": "api", "key": "sk-ant-v1"},
  "openai": {"type": "oauth", "refresh": "`+refreshMark+`", "access": "eyJv1", "expires": 99, "accountId": "acc-1"},
  "github-copilot": {"type": "oauth", "refresh": "gho_`+refreshMark+`", "access": "tid=copilot", "expires": 99},
  "https://wellknown.example/": {"type": "wellknown", "key": "K", "token": "t"}
}`)
	l, err := ReadAccount(d, "anthropic")
	if err != nil || l.AccessToken != "sk-ant-v1" || l.TokenType != "key" || l.Fields["store"] != legacyName {
		t.Errorf("key: %v %+v", err, l.LoginMeta)
	}
	l, err = ReadAccount(d, "openai")
	if err != nil || l.AccessToken != "eyJv1" || l.Fields["method"] != "chatgpt-browser" || l.ExpiresAt != 99 {
		t.Errorf("chatgpt: %v %+v", err, l.LoginMeta)
	}
	if md, _ := l.Fields["metadata"].(map[string]any); md["accountID"] != "acc-1" {
		t.Errorf("chatgpt account: %+v", l.Fields)
	}
	if _, err := ReadAccount(d, "github-copilot"); !errors.Is(err, harness.ErrNoLogin) || !strings.Contains(err.Error(), "refresh token") {
		t.Errorf("copilot 1.x: %v", err)
	}
	// A 2.x database next to it wins: 2.x imported auth.json once.
	v2 := v2Store(t, [3]any{"anthropic", `{"type":"key","key":"sk-ant-v2"}`, 1})
	os.WriteFile(filepath.Join(v2, legacyName), []byte(`{"anthropic":{"type":"api","key":"sk-ant-v1"}}`), 0o600)
	if l, err := ReadAccount(v2, "anthropic"); err != nil || l.AccessToken != "sk-ant-v2" {
		t.Errorf("both: %v %v", err, l)
	}
	// A 1.x database (no credential table) beside auth.json: auth.json.
	db, _ := sql.Open("sqlite", "file:"+filepath.Join(d, dbName))
	db.Exec("CREATE TABLE session (id text)")
	db.Close()
	if l, err := ReadAccount(d, "anthropic"); err != nil || l.AccessToken != "sk-ant-v1" {
		t.Errorf("1.x with a database: %v %v", err, l)
	}
}

// Where the store is: the data dir (2.x or 1.x), a store file itself (a
// dev file), $XDG_DATA_HOME's in place of the default; none is ErrNoLogin.
func TestStoreLocations(t *testing.T) {
	v2 := v2Store(t, [3]any{"groq", `{"type":"key","key":"gsk_1"}`, 1})
	if l, err := ReadAccount(filepath.Join(v2, dbName), "groq"); err != nil || l.AccessToken != "gsk_1" {
		t.Errorf("the db itself: %v", err)
	}
	v1 := v1Store(t, `{"groq":{"type":"api","key":"gsk_2"}}`)
	if l, err := ReadAccount(filepath.Join(v1, legacyName), "groq"); err != nil || l.AccessToken != "gsk_2" {
		t.Errorf("auth.json itself: %v", err)
	}
	home := t.TempDir()
	xdg := filepath.Join(t.TempDir(), "xdg")
	os.MkdirAll(filepath.Join(xdg, "opencode"), 0o700)
	os.WriteFile(filepath.Join(xdg, "opencode", legacyName), []byte(`{"groq":{"type":"api","key":"gsk_xdg"}}`), 0o600)
	t.Setenv("XDG_DATA_HOME", xdg)
	if l, err := ReadAccount(filepath.Join(home, filepath.FromSlash(LoginFile)), "groq"); err != nil || l.AccessToken != "gsk_xdg" {
		t.Errorf("XDG_DATA_HOME: %v", err)
	}
	t.Setenv("XDG_DATA_HOME", "")
	if _, err := ReadAccount(filepath.Join(home, filepath.FromSlash(LoginFile)), "groq"); !errors.Is(err, harness.ErrNoLogin) {
		t.Errorf("none: %v", err)
	}
	empty := t.TempDir()
	if _, err := Accounts(empty); !errors.Is(err, harness.ErrNoLogin) || !strings.Contains(err.Error(), "keeps no logins") {
		t.Errorf("an empty data dir: %v", err)
	}
}

// A database another program holds a write lock on is busy, said as
// such: not "no login".
func TestLockedStore(t *testing.T) {
	d := v2Store(t, [3]any{"groq", `{"type":"key","key":"gsk_1"}`, 1})
	db, err := sql.Open("sqlite", "file:"+filepath.Join(d, dbName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), "PRAGMA journal_mode=DELETE"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(t.Context(), "ROLLBACK")
	_, err = ReadAccount(d, "groq")
	if err == nil || errors.Is(err, harness.ErrNoLogin) || !strings.Contains(err.Error(), "is busy") || !errors.Is(err, errSQLiteBusy) && !strings.Contains(err.Error(), "locked") {
		t.Errorf("locked: %v", err)
	}
}

// The agent's copy of each login: the pinned version's credential shape,
// the placeholder for the token, no refresh token (but the placeholder for
// Copilot's, which OpenCode sends), an expiry far ahead (none when the
// host's has none), only the kept metadata.
func TestLoginFor(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	d := v2Store(t,
		[3]any{"openai", oauth("chatgpt-token-sharing", "eyJreal", 5, `{"clientID":"cl-1","secret":"no"}`), 1},
		[3]any{"github-copilot", oauth("device", "gho_real", 0, ""), 1},
		[3]any{"groq", `{"type":"key","key":"gsk_real"}`, 1},
	)
	meta := func(account string) harness.LoginMeta {
		l, err := ReadAccount(d, account)
		if err != nil {
			t.Fatal(err)
		}
		// Through the meta file creds writes (JSON), as Render reads it.
		b, _ := json.Marshal(l.LoginMeta)
		var m harness.LoginMeta
		json.Unmarshal(b, &m)
		return m
	}
	l, err := loginFor(meta("openai"), "PH", now)
	if err != nil || l.Type != "oauth" || l.MethodID != "chatgpt-token-sharing" || l.Access != "PH" || *l.Refresh != "" || *l.Expires != farFuture(now) ||
		l.Metadata["clientID"] != "cl-1" || l.Metadata["secret"] != nil {
		t.Errorf("chatgpt: %v %+v", err, l)
	}
	l, _ = loginFor(meta("github-copilot"), "gho_PH", now)
	if l.Access != "gho_PH" || *l.Refresh != "gho_PH" || *l.Expires != 0 {
		t.Errorf("copilot: %+v", l)
	}
	l, _ = loginFor(meta("groq"), "gsk_PH", now)
	b, _ := json.Marshal(l)
	if string(b) != `{"integrationID":"groq","type":"key","key":"gsk_PH"}` {
		t.Errorf("key: %s", b)
	}
	if _, err := loginFor(harness.LoginMeta{AuthMethod: "nobody", TokenType: "key"}, "x", now); err == nil {
		t.Error("an unknown provider")
	}
}

// Render writes the logins the plugin signs in with (reuse, a placeholder
// each), and removes them in any other mode, and the file with the one login
// that agents had up to 0.9.7; the refresh token is in nothing it writes.
func TestRenderLogin(t *testing.T) {
	store := v2Store(t, [3]any{"github-copilot", oauth("device", "gho_real", 0, ""), 1}, [3]any{"openrouter", `{"type":"key","key":"sk-or-real"}`, 1},
		[3]any{"custom-llm", `{"type":"key","key":"sk-custom-real"}`, 1})
	in := input(t, harness.IsolationVM)
	in.Model = "github-copilot/gpt-5"
	in.Auth.HostLogins = func() ([]harness.LoginMeta, error) { return Accounts(store) }
	c, err := Adapter{}.Configure(in)
	if err != nil {
		t.Fatal(err)
	}
	d := openDir(t, c.Home.Host)
	d.Write(oldLoginRel, []byte(`{"key":"SMOL_PLACEHOLDER_0"}`))
	var ls []harness.ReusedLogin
	for i, cr := range c.Credentials {
		l, err := ReadAccount(store, cr.Account)
		if err != nil {
			t.Fatal(err)
		}
		ls = append(ls, harness.ReusedLogin{Account: cr.Account, Placeholder: fmt.Sprintf("SMOL_PLACEHOLDER_%d", i+1), Meta: l.LoginMeta})
	}
	ri := harness.RenderInput{AuthMode: c.AuthMode, Credentials: len(c.Credentials), Now: time.Now(), Logins: func() ([]harness.ReusedLogin, error) { return ls, nil }}
	if err := (Adapter{}).Render(d, c.Files, ri); err != nil {
		t.Fatal(err)
	}
	b, _, _ := d.Read(LoginsRel)
	var got agentLogins
	if err := json.Unmarshal(b, &got); err != nil || len(got.Logins) != 2 {
		t.Fatalf("logins %s: %v", b, err)
	}
	for _, l := range got.Logins {
		switch l.IntegrationID {
		case "github-copilot":
			if l.MethodID != "device" || !strings.HasPrefix(l.Access, "SMOL_PLACEHOLDER_") || l.Key != "" {
				t.Errorf("sign-in %+v", l)
			}
		case "openrouter":
			if l.Type != "key" || !strings.HasPrefix(l.Key, "SMOL_PLACEHOLDER_") || l.Access != "" {
				t.Errorf("key %+v", l)
			}
		default:
			t.Errorf("a login of %s", l.IntegrationID)
		}
	}
	if _, ok, _ := d.Read(oldLoginRel); ok {
		t.Error("the one login from before is there still")
	}
	scanForSecrets(t, c.Home.Host, "gho_real", "sk-or-real", "sk-custom-real", refreshMark)

	// While it runs: one gone, then all.
	ls = ls[1:]
	if err := (Adapter{}).Auth().Host.Relogin(d, ri); err != nil {
		t.Fatal(err)
	}
	if b, _, _ = d.Read(LoginsRel); strings.Count(string(b), "integrationID") != 1 {
		t.Errorf("one gone: %s", b)
	}
	// One that can't be read leaves what's there.
	if err := (Adapter{}).Auth().Host.Relogin(d, harness.RenderInput{Logins: func() ([]harness.ReusedLogin, error) { return nil, errors.New("no") }}); err == nil {
		t.Error("no error")
	}
	if now, _, _ := d.Read(LoginsRel); string(now) != string(b) {
		t.Errorf("after an error: %s", now)
	}
	ls = nil
	ri.AuthMode = harness.AuthLogin
	if err := (Adapter{}).Render(d, c.Files, ri); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := d.Read(LoginsRel); ok {
		t.Error("login mode kept agentyard's logins")
	}
}

// scanForSecrets fails if any file under root holds one of secrets.
func scanForSecrets(t *testing.T, root string, secrets ...string) {
	t.Helper()
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, s := range secrets {
			if strings.Contains(string(b), s) {
				t.Errorf("%s holds a secret (%s…)", p, s[:3])
			}
		}
		return nil
	})
}

// Each reused sign-in's routes: only its provider's hosts (paths where the
// host also serves its token endpoint), never a token endpoint's host.
func TestSignInRoutes(t *testing.T) {
	for _, p := range Providers {
		for _, s := range p.SignIns {
			for _, h := range s.Hosts {
				if s.Refresh != "" && strings.Contains(s.Refresh, "://"+h+"/") && len(s.Paths[h]) == 0 {
					t.Errorf("%s %s: its token endpoint's host %s isn't path-limited", p.ID, s.Method, h)
				}
				for _, ps := range s.Paths[h] {
					if s.Refresh != "" && strings.Contains(s.Refresh, "://"+h+ps) {
						t.Errorf("%s %s: its token endpoint is under %s%s", p.ID, s.Method, h, ps)
					}
				}
			}
			if strings.HasSuffix(s.Refresh, "/") {
				t.Errorf("%s: refresh %s", p.ID, s.Refresh)
			}
		}
	}
	all := allHosts()
	for _, bad := range []string{"auth.openai.com", "oauth2.googleapis.com", "auth.x.ai", "github.com"} {
		for _, h := range all {
			if h == bad {
				t.Errorf("swap hosts hold %s", bad)
			}
		}
	}
}
