package copilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// Render writes the agent's Copilot home in a sandbox (unisolated, the
// host's writer writes the plan's files, joining settings and config by
// their top-level keys). Copilot must not be running.
func (Adapter) Render(d harness.Dir, list []harness.File, in harness.RenderInput) error {
	files := map[string]*harness.File{}
	for i := range list {
		files[list[i].Rel] = &list[i]
	}
	for _, name := range []string{Settings, ConfigJSON, HooksFile, MCPFile} {
		if files[name] == nil {
			return fmt.Errorf("the plan renders no Copilot %s (harness %s)", name, Name)
		}
	}
	if err := d.MkdirAll("hooks"); err != nil {
		return err
	}
	if err := mergeSettings(d, files[Settings], in); err != nil {
		return err
	}
	if err := mergeConfig(d, files[ConfigJSON]); err != nil {
		return err
	}
	if err := d.Write(HooksFile, []byte(files[HooksFile].Content)); err != nil {
		return err
	}
	if err := mergeMCP(d, files[MCPFile]); err != nil {
		return err
	}
	if f := files[InstructionsFile]; f != nil && f.Content != "" {
		return d.Write(InstructionsFile, []byte(f.Content))
	}
	// No instructions in the spec: remove ours, keep the user's own.
	if b, ok, err := d.Read(InstructionsFile); err == nil && ok && bytes.HasPrefix(b, []byte(InstructionsHeader)) {
		return d.Remove(InstructionsFile)
	}
	return nil
}

// mergeSettings sets agentyard's keys in settings.json and keeps the rest
// (Copilot writes its own settings there). ide is merged a key deep;
// copilotUrl is agentyard's to set or remove: in a VM it's the account's
// API endpoint, the host's lookup of the login, else the plan's default.
func mergeSettings(d harness.Dir, f *harness.File, in harness.RenderInput) error {
	ours, err := parseObject(f.Content, Settings)
	if err != nil {
		return err
	}
	cur := readObject(d, Settings)
	for k, v := range ours {
		if k == "ide" {
			ide, _ := cur["ide"].(map[string]any)
			if ide == nil {
				ide = map[string]any{}
			}
			for ik, iv := range v.(map[string]any) {
				ide[ik] = iv
			}
			cur["ide"] = ide
			continue
		}
		cur[k] = v
	}
	if _, ok := ours["model"]; !ok {
		delete(cur, "model") // the spec names none: Copilot's own default
	}
	if u, ok := ours["copilotUrl"]; ok {
		// The plan's default is the host login's lookup's to replace; a
		// configured one (auth.copilot.endpoint) stays.
		if in.AuthMode == harness.AuthReuse && in.Login != nil && u == DefaultEndpoint {
			if m, err := in.Login(); err == nil && APIEndpoint(m.API) {
				cur["copilotUrl"] = m.API
			}
		}
	} else {
		delete(cur, "copilotUrl")
	}
	return writeJSON(d, Settings, cur)
}

// APIEndpoint reports whether u is a Copilot API endpoint agentyard lets
// Copilot use: https on one of APIHosts (the swap is bound to those).
func APIEndpoint(u string) bool {
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "https" && slices.Contains(APIHosts, p.Host) && (p.Path == "" || p.Path == "/") &&
		p.User == nil && p.RawQuery == "" && p.Fragment == "" && p.Port() == ""
}

// DefaultEndpoint is an individual plan's Copilot API, a VM's copilotUrl
// when nothing names another.
const DefaultEndpoint = "https://" + APIIndividual

// checkEndpoint checks auth.copilot.endpoint: a GitHub.com plan's Copilot
// API (the hosts the token may go to).
func checkEndpoint(u string) error {
	if !APIEndpoint(u) {
		var hs []string
		for _, h := range APIHosts {
			hs = append(hs, "https://"+h)
		}
		return fmt.Errorf("%q isn't a Copilot API endpoint agentyard knows; use one of %s", u, strings.Join(hs, ", "))
	}
	return nil
}

// mergeConfig trusts the workdir in config.json (a union) and keeps the
// rest: Copilot's own state, and in login mode its login.
func mergeConfig(d harness.Dir, f *harness.File) error {
	ours, err := parseObject(f.Content, ConfigJSON)
	if err != nil {
		return err
	}
	cur := readObject(d, ConfigJSON)
	trusted, _ := cur["trustedFolders"].([]any)
	for _, w := range ours["trustedFolders"].([]any) {
		if !slices.Contains(trusted, w) {
			trusted = append(trusted, w)
		}
	}
	cur["trustedFolders"] = trusted
	return writeJSON(d, ConfigJSON, cur)
}

// mergeMCP writes the spec's mcpServers, keeping any other top-level keys.
func mergeMCP(d harness.Dir, f *harness.File) error {
	ours, err := parseObject(f.Content, MCPFile)
	if err != nil {
		return err
	}
	cur := readObject(d, MCPFile)
	cur["mcpServers"] = ours["mcpServers"]
	return writeJSON(d, MCPFile, cur)
}

// ownLogin reports whether the agent's Copilot home holds a login of its
// own (made in its pane: agentyard never writes one there).
func ownLogin(stateDir string) bool {
	f := filepath.Join(ConfigDir(stateDir), ConfigJSON)
	fi, err := os.Lstat(f)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return false
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return false
	}
	defer clear(b)
	var v struct {
		AuthTokens map[string]json.RawMessage `json:"authTokens"`
		Users      []json.RawMessage          `json:"loggedInUsers"`
	}
	return json.Unmarshal(stripComments(b), &v) == nil && (len(v.AuthTokens) > 0 || len(v.Users) > 0)
}

func parseObject(content, name string) (map[string]any, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(content), &v); err != nil || v == nil {
		return nil, fmt.Errorf("planned %s isn't a JSON object: %v", name, err)
	}
	return v, nil
}

// readObject reads a JSON object (Copilot writes a // comment header), or
// {} if it's missing, not a regular file, or not an object. Numbers stay
// json.Number.
func readObject(d harness.Dir, name string) map[string]any {
	b, ok, err := d.Read(name)
	if err != nil || !ok {
		return map[string]any{}
	}
	defer clear(b)
	dec := json.NewDecoder(bytes.NewReader(stripComments(b)))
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
