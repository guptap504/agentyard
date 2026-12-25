package opencode

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

//go:embed plugin.js
var pluginJS string

// Plugin is agentyard's OpenCode plugin with exe (agentyard, as a shell
// word) as the command it runs for each event, login the login file it
// signs OpenCode in with (LoginRel) and db the agent's own database, both
// as OpenCode sees them.
func Plugin(exe, login, db, model, unopened string) (string, error) {
	argv := append(shellWords(exe), "guest", "hook", "--harness", Name)
	h, err := json.Marshal(argv)
	if err != nil {
		return "", err
	}
	lj, _ := json.Marshal(login)
	dj, _ := json.Marshal(db)
	return strings.NewReplacer("__HOOK__", string(h), "__LOGIN__", string(lj), "__DB__", string(dj),
		"__LABEL__", strconvQuote(LoginLabel), "__METHOD__", strconvQuote(loginMethod), "__MODEL__", strconvQuote(model),
		"__UNOPENED__", strconvQuote(unopened), "__UNOPENED_USER__", strconvQuote(harness.UnopenedUser), "__FREE__", strconvQuote(freeProvider), "__FREE_HOST__", strconvQuote(freeHost)).Replace(pluginJS), nil
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

// LoginLabel is the label of the login agentyard's plugin gives the
// agent's OpenCode (its credential row), and loginMethod the sign-in
// method it registers to store one exactly as the host's.
const (
	LoginLabel  = "agentyard"
	loginMethod = "agentyard-host-login"
)

// Render writes the agent's OpenCode home: agentyard's keys merged into
// opencode.json (the rest kept: OpenCode and the user may add their own),
// the plugin, and the instructions; and the data and state dirs the
// sandbox's links point at. With a reused login it checks the host's key
// is the planned provider's.
func (Adapter) Render(d harness.Dir, list []harness.File, in harness.RenderInput) error {
	files := map[string]*harness.File{}
	for i := range list {
		files[list[i].Rel] = &list[i]
	}
	for _, name := range []string{ConfigFile, PluginFile} {
		if files[name] == nil {
			return fmt.Errorf("the plan renders no OpenCode %s (harness %s)", name, Name)
		}
	}
	for _, dir := range []string{"config/plugins", "data/opencode", "state/opencode"} {
		if err := d.MkdirAll(dir); err != nil {
			return err
		}
	}
	ours, err := parseObject(files[ConfigFile].Content, ConfigFile)
	if err != nil {
		return err
	}
	cur := readObject(d, ConfigFile)
	for _, k := range owned {
		if v, ok := ours[k]; ok {
			cur[k] = v
		} else {
			delete(cur, k)
		}
	}
	if err := writeJSON(d, ConfigFile, cur); err != nil {
		return err
	}
	if err := d.Write(PluginFile, []byte(files[PluginFile].Content)); err != nil {
		return err
	}
	if f := files[InstructionsFile]; f != nil {
		if err := d.Write(InstructionsFile, []byte(f.Content)); err != nil {
			return err
		}
	} else if err := d.Remove(InstructionsFile); err != nil { // agentyard's own: gone with the spec's instructions
		return err
	}
	return writeLogin(d, in)
}

// agentLogin is the login agentyard's plugin gives the agent's OpenCode
// (LoginRel): OpenCode's own credential shape, with the placeholder for
// the token and nothing secret.
type agentLogin struct {
	IntegrationID string         `json:"integrationID"`
	Type          string         `json:"type"` // key or oauth
	Key           string         `json:"key,omitempty"`
	MethodID      string         `json:"methodID,omitempty"`
	Access        string         `json:"access,omitempty"`
	Refresh       *string        `json:"refresh,omitempty"`
	Expires       *int64         `json:"expires,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// writeLogin writes the agent's login (reuse, with a placeholder), or
// removes agentyard's (any other mode: the plugin then removes its
// credential too, and a login made in OpenCode's window stays).
func writeLogin(d harness.Dir, in harness.RenderInput) error {
	if in.AuthMode != harness.AuthReuse || in.Credentials == 0 || in.Placeholder == nil || in.Login == nil {
		return d.Remove(LoginRel)
	}
	ph, err := in.Placeholder()
	if err != nil {
		return err
	}
	if ph == "" {
		return d.Remove(LoginRel)
	}
	m, err := in.Login()
	if err != nil {
		return err
	}
	l, err := loginFor(m, ph, in.Now)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return d.Write(LoginRel, append(b, '\n'))
}

// loginFor is the agent's copy of the host login m with placeholder ph:
// a key, or the sign-in with the same method and kept metadata, an empty
// refresh token (the placeholder for a sign-in whose token OpenCode keeps
// there too) and an expiry far ahead (none, for a sign-in that has none).
func loginFor(m harness.LoginMeta, ph string, now time.Time) (agentLogin, error) {
	p, known := providerByID(m.AuthMethod)
	if !known {
		return agentLogin{}, fmt.Errorf("the projected OpenCode login is for %q, a provider agentyard doesn't know", m.AuthMethod)
	}
	if m.TokenType == "key" {
		return agentLogin{IntegrationID: p.ID, Type: "key", Key: ph}, nil
	}
	method, _ := m.Fields["method"].(string)
	s, ok := p.signIn(method)
	if !ok {
		return agentLogin{}, fmt.Errorf("the projected OpenCode login is a %s sign-in agentyard doesn't reuse (%s)", p.Label, method)
	}
	refresh, expires := "", int64(0)
	if s.TokenIsRefresh {
		refresh = ph
	}
	if m.ExpiresAt != 0 {
		expires = farFuture(now)
	}
	l := agentLogin{IntegrationID: p.ID, Type: "oauth", MethodID: method, Access: ph, Refresh: &refresh, Expires: &expires}
	if md, ok := m.Fields["metadata"].(map[string]any); ok && len(md) > 0 {
		l.Metadata = map[string]any{}
		for _, k := range s.Keep { // only what the sign-in keeps, whatever the meta file says
			if v, ok := md[k]; ok {
				l.Metadata[k] = v
			}
		}
	}
	return l, nil
}

func parseObject(content, name string) (map[string]any, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(content), &v); err != nil || v == nil {
		return nil, fmt.Errorf("planned %s isn't a JSON object: %v", name, err)
	}
	return v, nil
}

// readObject reads a JSON object, or {} if it's missing, not a regular
// file, or not plain JSON (a JSONC file with comments is replaced).
// Numbers stay json.Number.
func readObject(d harness.Dir, name string) map[string]any {
	b, ok, err := d.Read(name)
	if err != nil || !ok {
		return map[string]any{}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v map[string]any
	if dec.Decode(&v) != nil || v == nil {
		return map[string]any{}
	}
	return v
}

func writeJSON(d harness.Dir, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return d.Write(name, append(b, '\n'))
}
