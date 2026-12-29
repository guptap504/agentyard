package opencode

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

//go:embed plugin.js
var pluginJS string

// PluginInput is what the plugin is rendered from. Its paths are as OpenCode
// sees them.
type PluginInput struct {
	Exe       string // agentyard, as a shell word: it's told each event
	Logins    string // what it signs OpenCode in with (LoginsRel)
	ModelFile string // where it keeps the model it was last started with
	DB        string // the agent's own database
	Model     string // the agent's ("": not set)
	Unopened  string // harness.Input.UnopenedProxy
}

// Plugin is agentyard's OpenCode plugin.
func Plugin(in PluginInput) (string, error) {
	h, err := json.Marshal(append(shellWords(in.Exe), "guest", "hook", "--harness", Name))
	if err != nil {
		return "", err
	}
	return strings.NewReplacer("__HOOK__", string(h), "__LOGINS__", strconvQuote(in.Logins), "__MODEL_FILE__", strconvQuote(in.ModelFile), "__DB__", strconvQuote(in.DB),
		"__LABEL__", strconvQuote(LoginLabel), "__METHOD__", strconvQuote(loginMethod), "__MODEL__", strconvQuote(in.Model),
		"__UNOPENED__", strconvQuote(in.Unopened), "__UNOPENED_USER__", strconvQuote(harness.UnopenedUser), "__FREE__", strconvQuote(freeProvider), "__FREE_HOST__", strconvQuote(freeHost)).Replace(pluginJS), nil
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
// sandbox's links point at.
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
	ours, err := harness.ParseObject(files[ConfigFile].Content, ConfigFile)
	if err != nil {
		return err
	}
	cur := harness.ReadObject(d, ConfigFile)
	for _, k := range owned {
		if v, ok := ours[k]; ok {
			cur[k] = v
		} else {
			delete(cur, k)
		}
	}
	if err := harness.WriteJSON(d, ConfigFile, cur); err != nil {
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
	if err := d.Remove(oldLoginRel); err != nil {
		return err
	}
	return writeLogins(d, in)
}

// agentLogins is LoginsRel.
type agentLogins struct {
	Logins []agentLogin `json:"logins"`
}

// agentLogin is a login agentyard's plugin gives the agent's OpenCode:
// OpenCode's own credential shape, with the placeholder for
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

// writeLogins writes the agent's copy of the logins it reuses
// (HostLogin.Relogin too: the plugin of an OpenCode that runs takes them up),
// or with none removes them: the plugin then removes its credentials, and a
// login made in OpenCode's window stays.
func writeLogins(d harness.Dir, in harness.RenderInput) error {
	var ls []harness.ReusedLogin
	if in.Logins != nil {
		var err error
		if ls, err = in.Logins(); err != nil {
			return err
		}
	}
	if len(ls) == 0 {
		return d.Remove(LoginsRel)
	}
	var f agentLogins
	for _, r := range ls {
		l, err := loginFor(r.Meta, r.Placeholder, in.Now)
		if err != nil {
			return err
		}
		f.Logins = append(f.Logins, l)
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return d.Write(LoginsRel, append(b, '\n'))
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
