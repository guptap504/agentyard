package opencode

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

//go:embed plugin.js
var pluginJS string

// Plugin is agentyard's OpenCode plugin with exe (agentyard, as a shell
// word) as the command it runs for each event.
func Plugin(exe string) (string, error) {
	argv := append(shellWords(exe), "guest", "hook", "--harness", Name)
	h, err := json.Marshal(argv)
	if err != nil {
		return "", err
	}
	sess, _ := json.Marshal(SessionID)
	return strings.NewReplacer("__HOOK__", string(h), "__SESSION__", string(sess)).Replace(pluginJS), nil
}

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
	if in.AuthMode == harness.AuthReuse {
		if err := sameProvider(ours, in); err != nil {
			return err
		}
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
		return d.Write(InstructionsFile, []byte(f.Content))
	}
	return d.Remove(InstructionsFile) // agentyard's own: gone with the spec's instructions
}

// sameProvider checks the reused host key is for the planned model's
// provider: agentyard projects one OpenCode key per machine (the first of
// Providers the host has).
func sameProvider(cfg map[string]any, in harness.RenderInput) error {
	if in.Login == nil {
		return nil
	}
	m, err := in.Login()
	if err != nil || m.AuthMethod == "" {
		return err
	}
	model, _ := cfg["model"].(string)
	p, _ := ProviderOf(model)
	if m.AuthMethod != p.ID {
		return errors.New(OtherProvider(m.AuthMethod, p.ID, model))
	}
	return nil
}

// OtherProvider says what to do when the one OpenCode key agentyard
// reuses on this machine (have's provider) isn't for the agent's model
// (want's): its own api_key for that provider, a sign-in inside the
// agent, or a model of have's.
func OtherProvider(have, want, model string) string {
	if model == "" {
		model = "OpenCode's default"
	}
	return fmt.Sprintf("this agent's model (%s) is %s's, but the OpenCode key agentyard reuses on this machine is %s's (it reuses one provider's key per machine): "+
		"give the agent its own %s API key with auth: { %s: { api_key: keychain:<service> } } in mesh.yaml (API key, in the app's agent settings), "+
		"or set auth: { %s: { mode: login } } and sign in inside the agent (/connect in its window), or pick one of %s's models",
		model, labelOf(want), labelOf(have), labelOf(want), Name, Name, labelOf(have))
}

// labelOf is a provider's name in a sentence.
func labelOf(id string) string {
	for _, p := range Providers {
		if p.ID == id {
			return p.Label
		}
	}
	return id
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
