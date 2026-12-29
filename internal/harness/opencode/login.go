package opencode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// Where the host's OpenCode keeps its logins, by version. Its data dir is
// $XDG_DATA_HOME/opencode, else ~/.local/share/opencode, on every OS,
// Windows included (2.x's own XDG roots and 1.x's xdg-basedir both read
// the variables and fall back to the home folder; neither uses
// %APPDATA%):
//
//   - 2.0 and later (2.2.6 and 2.6.6 among them): opencode.db, a SQLite
//     database, its credential table: one row per login (integration_id,
//     value as JSON, active, time_created). A value is {type: key, key,
//     metadata} (before 2.1 the key's form answers were "configuration"),
//     {type: oauth, methodID, access, refresh, expires, metadata}, or
//     {type: external, methodID} (kept by another tool).
//   - 1.x: auth.json beside it, {<provider>: {type: api, key} | {type:
//     oauth, access, refresh, expires, accountId, enterpriseUrl} |
//     {type: wellknown, key, token}}. 2.x imports it once, when it makes
//     its database.
//
// The database is read when it's there (2.x keeps its logins nowhere
// else), else auth.json. Either is opened read-only and closed at once:
// a running OpenCode isn't blocked or changed (a WAL reader, with a busy
// timeout). Only a login's access token or key and its non-secret fields
// are kept; the refresh token is never decoded into anything kept.
const (
	dataRel    = ".local/share/opencode"
	dbName     = "opencode.db"
	legacyName = "auth.json"
)

// HostLogins are what OpenCode reads its logins from on the host, under
// its data dir: the database (2.x), then auth.json (1.x).
var HostLogins = []string{dbName, legacyName}

// hostCred is one login the host's OpenCode keeps, as far as agentyard
// reads it: never its refresh token.
type hostCred struct {
	Integration string
	Type        string // key, oauth, external, api (1.x), wellknown (1.x)
	Method      string
	Expires     int64 // ms; 0: none
	Metadata    map[string]any
	Store       string // the file it's in, for messages
	ID          string // its row's, which another login in its place doesn't have
	token       string // the access token or key: kept only while it's projected
}

// credValue is a credential's value JSON without a refresh field: the
// refresh token is never decoded.
type credValue struct {
	Type          string         `json:"type"`
	MethodID      string         `json:"methodID"`
	Access        string         `json:"access"`
	Key           string         `json:"key"`
	Token         string         `json:"token"` // 1.x wellknown
	Expires       int64          `json:"expires"`
	Metadata      map[string]any `json:"metadata"`
	Configuration map[string]any `json:"configuration"` // before 2.1
	AccountID     string         `json:"accountId"`     // 1.x
	EnterpriseURL string         `json:"enterpriseUrl"` // 1.x
}

// dataDir is the host OpenCode's data dir for path: path itself (a data
// dir, the store under it, or a store elsewhere: a dev file), with
// $XDG_DATA_HOME's in place of the default one when it's set.
func dataDir(path string) string {
	if x := os.Getenv("XDG_DATA_HOME"); x != "" && strings.HasSuffix(filepath.ToSlash(path), dataRel) {
		return filepath.Join(x, "opencode")
	}
	return path
}

// readStore reads every login at path: OpenCode's data dir (its database,
// else auth.json), or one of those files itself. A store that's missing
// is ErrNoLogin; one that's locked or unreadable says so.
func readStore(path string) ([]hostCred, string, error) {
	path = dataDir(path)
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, path, harness.Nowhere(fmt.Errorf("%w: no %s (add a login with opencode auth login on this machine)", harness.ErrNoLogin, path), harness.FilePlace(path))
	}
	if err != nil {
		return nil, path, fmt.Errorf("reading the host's OpenCode logins: %v", err)
	}
	if !fi.IsDir() {
		if filepath.Base(path) == legacyName || strings.HasSuffix(path, ".json") {
			c, err := readLegacy(path)
			return c, path, err
		}
		c, err := readDB(path)
		return c, path, err
	}
	db := filepath.Join(path, dbName)
	if _, err := os.Stat(db); err == nil {
		c, err := readDB(db)
		if !errors.Is(err, errNoTable) {
			return c, db, err
		}
	}
	legacy := filepath.Join(path, legacyName)
	if _, err := os.Stat(legacy); err == nil {
		c, err := readLegacy(legacy)
		return c, legacy, err
	}
	return nil, path, harness.Nowhere(fmt.Errorf("%w: the host's OpenCode keeps no logins in %s (neither %s nor %s): add one with opencode auth login", harness.ErrNoLogin, path, dbName, legacyName),
		harness.FilePlace(db), harness.FilePlace(legacy))
}

var errNoTable = errors.New("no credential table")

// readDB reads OpenCode 2.x's credential table, each integration's logins
// in the order OpenCode picks its active one (active, then the newest).
func readDB(path string) ([]hostCred, error) {
	rows, err := sqliteQuery(path, sqliteOptions{},
		"SELECT integration_id, value, id FROM credential WHERE integration_id IS NOT NULL ORDER BY integration_id, COALESCE(active, 0) DESC, time_created DESC, id DESC")
	if err != nil {
		switch {
		case errors.Is(err, errSQLiteBusy):
			return nil, fmt.Errorf("the host's OpenCode database (%s) is busy: OpenCode is writing to it, and it stayed locked past agentyard's wait; it's tried again at the next start or refresh: %w", path, err)
		case strings.Contains(err.Error(), "no such table"):
			return nil, errNoTable
		}
		return nil, fmt.Errorf("reading the host's OpenCode database (%s): %v", path, err)
	}
	var out []hostCred
	for _, r := range rows {
		c, err := decodeCred(r[0], []byte(r[1]), path)
		r[1] = ""
		if err != nil {
			continue // a value OpenCode itself wouldn't read
		}
		c.ID = r[2]
		out = append(out, c)
	}
	return out, nil
}

// readLegacy reads OpenCode 1.x's auth.json.
func readLegacy(path string) ([]hostCred, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the host's OpenCode logins (%s): %v", path, err)
	}
	defer clear(b)
	var m map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(b), &m); err != nil {
		// json's errors quote at most a character, never the input.
		return nil, fmt.Errorf("the host's OpenCode %s isn't the expected JSON: %v", path, err)
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []hostCred
	for _, id := range ids {
		c, err := decodeCred(strings.TrimRight(id, "/"), m[id], path)
		if err != nil {
			continue
		}
		if c.Type == "oauth" && c.Method == "" {
			c.Method = legacyMethod(c.Integration)
		}
		out = append(out, c)
	}
	return out, nil
}

// legacyMethod is the method 2.x gives a 1.x sign-in it imports.
func legacyMethod(id string) string {
	switch id {
	case "openai":
		return "chatgpt-browser"
	case "github-copilot", "opencode", "xai":
		return "device"
	}
	return "oauth"
}

func decodeCred(id string, b []byte, store string) (hostCred, error) {
	var v credValue
	if err := json.Unmarshal(b, &v); err != nil {
		return hostCred{}, err
	}
	c := hostCred{Integration: id, Type: v.Type, Method: v.MethodID, Metadata: v.Metadata, Store: store}
	switch v.Type {
	case "key", "api":
		c.Type, c.token = "key", v.Key
		if c.Metadata == nil && v.Configuration != nil {
			c.Metadata = v.Configuration
		}
	case "wellknown":
		c.Type, c.token = "key", v.Token
	case "oauth":
		c.token, c.Expires = v.Access, v.Expires
		if v.AccountID != "" || v.EnterpriseURL != "" { // 1.x
			if c.Metadata == nil {
				c.Metadata = map[string]any{}
			}
			if v.AccountID != "" {
				c.Metadata["accountID"] = v.AccountID
			}
			if v.EnterpriseURL != "" {
				c.Metadata["enterpriseUrl"] = v.EnterpriseURL
			}
		}
		c.legacyCopilot(store)
	}
	return c, nil
}

// legacyCopilot marks a 1.x GitHub Copilot sign-in: 1.x keeps its GitHub
// token as the refresh token (the access token is a short-lived Copilot
// one), and agentyard never reads a refresh token.
func (c *hostCred) legacyCopilot(store string) {
	if c.Integration == "github-copilot" && filepath.Base(store) == legacyName {
		c.Method = "legacy-copilot"
	}
}

// kindText is how a login is named in sentences ("API key", "ChatGPT
// sign-in").
func (c hostCred) kindText() string {
	p, _ := providerByID(c.Integration)
	switch c.Type {
	case "key":
		return p.Label + " API key"
	case "oauth":
		if s, ok := p.signIn(c.Method); ok {
			return s.Label
		}
		return p.Label + " sign-in"
	case "external":
		return p.Label + " login kept by another tool"
	}
	return p.Label + " login"
}

// usable says why the agent can't use c ("": it can).
func (c hostCred) usable() string {
	p, known := providerByID(c.Integration)
	switch {
	case c.Type == "external":
		return "it's kept by another tool (" + c.Method + "), not in OpenCode's own store"
	case c.Method == "legacy-copilot":
		return "this older OpenCode keeps a Copilot sign-in's GitHub token as its refresh token, which agentyard never reads: update OpenCode on the host (2.x keeps it as the access token too) and sign in again, or sign in inside the agent"
	case !known:
		return "agentyard doesn't know where OpenCode sends the " + p.Label + " provider's " + map[string]string{"key": "key", "oauth": "token"}[c.Type]
	case c.Type == "key" && !p.keyReused():
		return p.NoKey
	case c.Type == "key" && c.token == "":
		return "its key is empty"
	case c.Type == "key":
		return ""
	case c.Type != "oauth":
		return "it's a " + c.Type + " login, which agentyard doesn't know"
	}
	s, ok := p.signIn(c.Method)
	if !ok {
		if p.NoSignIn != "" {
			return p.NoSignIn
		}
		return "agentyard doesn't know where its " + c.Method + " sign-in's token goes"
	}
	if c.token == "" {
		return "it has no access token (sign in again with opencode on the host)"
	}
	if s.Check != nil {
		if err := s.Check(c.Metadata); err != nil {
			return err.Error()
		}
	}
	return ""
}

// meta is c's non-secret part: its provider (AuthMethod, the account),
// kind, expiry, and the fields the agent's copy needs (Fields: method,
// kept metadata), plus why it can't be used.
func (c hostCred) meta() harness.LoginMeta {
	m := harness.LoginMeta{AuthMethod: c.Integration, TokenType: c.Type, Fields: map[string]any{"store": filepath.Base(c.Store)}}
	if c.Type == "oauth" {
		m.ExpiresAt = c.Expires
		m.Fields["method"] = c.Method
		p, _ := providerByID(c.Integration)
		if s, ok := p.signIn(c.Method); ok {
			kept := map[string]any{}
			for _, k := range s.Keep {
				if v, ok := c.Metadata[k]; ok {
					kept[k] = v
				}
			}
			if len(kept) > 0 {
				m.Fields["metadata"] = kept
			}
			if e, _ := kept["email"].(string); e != "" {
				m.Email = e
			}
		}
	}
	if c.ID != "" {
		m.Fields["id"] = c.ID
	}
	if why := c.usable(); why != "" {
		m.SetUnusable(why)
	}
	return m
}

// Accounts lists the host's OpenCode logins at path (HostLogin.Accounts),
// each integration's active one: non-secret fields only.
func Accounts(path string) ([]harness.LoginMeta, error) {
	cs, _, err := readStore(path)
	if err != nil {
		return nil, err
	}
	var out []harness.LoginMeta
	seen := map[string]bool{}
	for _, c := range cs {
		if seen[c.Integration] {
			continue
		}
		seen[c.Integration] = true
		out = append(out, c.meta())
	}
	return out, nil
}

// ReadAccount reads the host OpenCode's login of one provider (its active
// one) at path (HostLogin.ReadAccount): its access token or key, and its
// non-secret fields. A login the agent can't use is ErrNoLogin saying why;
// so is none, with what the host has instead.
func ReadAccount(path, account string) (harness.Login, error) {
	cs, store, err := readStore(path)
	if err != nil {
		return harness.Login{}, err
	}
	for _, c := range cs {
		if c.Integration != account {
			continue
		}
		if why := c.usable(); why != "" {
			return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: the host's OpenCode has a %s, which the agent can't use: %s", harness.ErrNoLogin, c.kindText(), why),
				harness.Place{Kind: harness.PlaceFile, Name: store, Note: "it has a " + c.kindText() + ", which agents can't use: " + why})
		}
		return harness.Login{AccessToken: c.token, LoginMeta: c.meta()}, nil
	}
	p, _ := providerByID(account)
	note := ""
	if len(cs) > 0 {
		note = "no " + p.Label + " login; " + haveText(cs)
	}
	return harness.Login{}, harness.Nowhere(fmt.Errorf("%w: the host's OpenCode (%s) has no %s login; %s", harness.ErrNoLogin, store, p.Label, haveText(cs)),
		harness.Place{Kind: harness.PlaceFile, Name: store, Note: note})
}

// haveText says what logins the host has, for a message ("it has a
// GitHub Copilot sign-in and a Groq API key").
func haveText(cs []hostCred) string {
	var have []string
	seen := map[string]bool{}
	for _, c := range cs {
		if !seen[c.Integration] {
			seen[c.Integration] = true
			have = append(have, c.kindText())
		}
	}
	if len(have) == 0 {
		return "it has none (add one with opencode auth login on this machine)"
	}
	return "it has: " + strings.Join(have, ", ")
}

// haveMeta is haveText for the host's list (non-secret metas).
func haveMeta(ms []harness.LoginMeta) string {
	cs := make([]hostCred, 0, len(ms))
	for _, m := range ms {
		c := hostCred{Integration: m.AuthMethod, Type: m.TokenType}
		c.Method, _ = m.Fields["method"].(string)
		cs = append(cs, c)
	}
	return haveText(cs)
}

// kindOf names the login m in sentences.
func kindOf(m harness.LoginMeta) string {
	c := hostCred{Integration: m.AuthMethod, Type: m.TokenType}
	c.Method, _ = m.Fields["method"].(string)
	return c.kindText()
}

// notReused says which of the host's logins agents can't use, and why ("":
// none). One of a provider that has another they can is no matter.
func notReused(logins []harness.LoginMeta) string {
	const most = 5
	var out []string
	seen := map[string]bool{}
	for _, m := range logins {
		if seen[m.AuthMethod] {
			continue
		}
		seen[m.AuthMethod] = true
		if best, _ := loginOf(logins, m.AuthMethod); best.Unusable() != "" {
			out = append(out, kindOf(best)+" ("+best.Unusable()+")")
		}
	}
	if len(out) == 0 {
		return ""
	}
	more := ""
	if n := len(out) - most; n > 0 {
		out, more = out[:most], fmt.Sprintf("; and %d more", n)
	}
	return "not reused: " + strings.Join(out, "; ") + more
}

// Describe says which host login an agent reuses (HostLogin.Describe).
func Describe(m harness.LoginMeta) string {
	what := kindOf(m)
	if m.Email != "" {
		what += " (" + m.Email + ")"
	}
	return "reusing the host OpenCode's " + what
}

// loginOf is the login of provider id among logins (AuthInput.HostLogins):
// the first agents can use, else the first.
func loginOf(logins []harness.LoginMeta, id string) (m harness.LoginMeta, ok bool) {
	for _, l := range logins {
		if l.AuthMethod == id && (!ok || m.Unusable() != "" && l.Unusable() == "") {
			m, ok = l, true
		}
	}
	return m, ok
}

// reusable are the logins agents can reuse, one of each provider, in
// Providers' order.
func reusable(logins []harness.LoginMeta) []harness.LoginMeta {
	var out []harness.LoginMeta
	for _, p := range Providers {
		if m, ok := loginOf(logins, p.ID); ok && m.Unusable() == "" {
			out = append(out, m)
		}
	}
	return out
}

// first is the login, of those reusable gives, that an agent whose model
// isn't set must have: one of this machine's own before a forwarded one,
// and one that has ended only when all have.
func first(logins []harness.LoginMeta, now time.Time) (harness.LoginMeta, bool) {
	for _, lasts := range []bool{true, false} {
		for _, own := range []bool{true, false} {
			for _, m := range logins {
				if (m.Via == "") == own && (m.ExpiresAt == 0 || m.Expires().After(now)) == lasts {
					return m, true
				}
			}
		}
	}
	return harness.LoginMeta{}, false
}

// revOf tells the host's login m from another in its place, or the same
// renewed. It says nothing of the token.
func revOf(m harness.LoginMeta) string {
	b, err := json.Marshal([]any{m.TokenType, m.Via, m.ExpiresAt, m.Fields["id"], m.Fields["method"], m.Fields["metadata"]})
	if err != nil {
		return m.TokenType
	}
	return string(b)
}

// hostLogins is in's HostLogins; known is false when the plan has none.
func hostLogins(in harness.Input) (list []harness.LoginMeta, known bool, err error) {
	if in.Auth.HostLogins == nil {
		return nil, false, nil
	}
	list, err = in.Auth.HostLogins()
	return list, true, err
}

// farFuture is the expiry of the agent's copy of a sign-in: so far ahead
// that its OpenCode never refreshes it (OpenCode refreshes 5 minutes
// before expiry, and an expiry of 0 means none). The host's token's own
// life is the host's business: the swap reads the projected token at
// every request.
func farFuture(now time.Time) int64 { return now.Add(10 * 365 * 24 * time.Hour).UnixMilli() }
