package pi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/guptap504/agentyard/internal/harness"
)

// Render writes the agent's pi agent dir in a sandbox (unisolated, the
// host writes the planned files as they are). pi must not be running.
// Nothing secret is written: auth.json's key is a template of the
// environment's placeholder.
func (Adapter) Render(d harness.Dir, list []harness.File, in harness.RenderInput) error {
	files := map[string]*harness.File{}
	for i := range list {
		files[list[i].Rel] = &list[i]
	}
	for _, name := range []string{Settings, MCPFile, Extension} {
		if files[name] == nil {
			return fmt.Errorf("the plan renders no pi %s (harness %s)", name, Name)
		}
	}
	if err := d.MkdirAll("extensions"); err != nil {
		return err
	}
	if err := mergeKeys(d, files[Settings]); err != nil {
		return err
	}
	if err := mergeMCP(d, files[MCPFile]); err != nil {
		return err
	}
	if err := d.Write(Extension, []byte(files[Extension].Content)); err != nil {
		return err
	}
	if err := writeInstructions(d, files[Instructions]); err != nil {
		return err
	}
	return mergeAuth(d, files[AuthFile])
}

// mergeKeys sets agentyard's keys in a JSON object file and keeps the rest
// (pi saves the model you pick, and its other settings, there).
func mergeKeys(d harness.Dir, f *harness.File) error {
	ours, err := parseObject(f.Content, f.Rel)
	if err != nil {
		return err
	}
	cur := readObject(d, f.Rel)
	maps.Copy(cur, ours)
	return writeJSON(d, f.Rel, cur)
}

// mergeMCP writes the spec's mcpServers (agentyard owns them), keeping any
// other top-level keys.
func mergeMCP(d harness.Dir, f *harness.File) error {
	ours, err := parseObject(f.Content, MCPFile)
	if err != nil {
		return err
	}
	if _, ok := ours["mcpServers"].(map[string]any); !ok {
		return fmt.Errorf("planned %s has no mcpServers object", MCPFile)
	}
	cur := readObject(d, MCPFile)
	cur["mcpServers"] = ours["mcpServers"]
	return writeJSON(d, MCPFile, cur)
}

func writeInstructions(d harness.Dir, f *harness.File) error {
	if f != nil && f.Content != "" {
		return d.Write(Instructions, []byte(f.Content))
	}
	b, ok, err := d.Read(Instructions)
	if err != nil || !ok || !bytes.HasPrefix(b, []byte(InstructionsHeader)) {
		return err // not ours: leave it
	}
	return d.Remove(Instructions)
}

// mergeAuth puts agentyard's entry (f; nil in login mode) into auth.json,
// taking out any other entry of agentyard's (from an earlier mode) and
// keeping every login made in the pane. A login of the same provider is
// replaced: a stored login would beat the placeholder.
func mergeAuth(d harness.Dir, f *harness.File) error {
	b, ok, err := d.Read(AuthFile)
	if err != nil {
		return err
	}
	defer clear(b)
	cur := map[string]json.RawMessage{}
	if ok {
		if json.Unmarshal(b, &cur) != nil || cur == nil {
			cur = map[string]json.RawMessage{} // pi rewrites a broken file anyway
		}
	}
	changed := false
	for id, raw := range cur {
		var e struct {
			Type string `json:"type"`
			Key  string `json:"key"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Type == "api_key" && ourKey(e.Key) {
			delete(cur, id)
			changed = true
		}
	}
	if f != nil {
		var ours map[string]json.RawMessage
		if err := json.Unmarshal([]byte(f.Content), &ours); err != nil {
			return fmt.Errorf("planned %s isn't a JSON object: %v", AuthFile, err)
		}
		// A login made in the pane for the same provider is moved aside,
		// not lost, when an explicit mode replaces it.
		saved := map[string]json.RawMessage{}
		for id := range ours {
			if raw, ok := cur[id]; ok {
				saved[id] = raw
			}
		}
		if len(saved) > 0 {
			if err := backup(d, saved); err != nil {
				return err
			}
		}
		maps.Copy(cur, ours)
		changed = true
	}
	if !changed {
		return nil
	}
	out, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}
	defer clear(out)
	return d.Write(AuthFile, append(out, '\n'))
}

// LoginBackup is where a login made in the pane goes when agentyard's
// entry for the same provider replaces it (auth.json's format), so
// switching modes never silently loses it.
const LoginBackup = AuthFile + ".agentyard-login-backup"

func backup(d harness.Dir, saved map[string]json.RawMessage) error {
	b, ok, err := d.Read(LoginBackup)
	if err != nil {
		return err
	}
	defer clear(b)
	all := map[string]json.RawMessage{}
	if ok {
		_ = json.Unmarshal(b, &all) // a broken backup is replaced
	}
	maps.Copy(all, saved)
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	defer clear(out)
	if err := d.Write(LoginBackup, append(out, '\n')); err != nil {
		return fmt.Errorf("moving the agent's own pi login aside: %w", err)
	}
	return nil
}

func parseObject(content, name string) (map[string]any, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(content), &v); err != nil || v == nil {
		return nil, fmt.Errorf("planned %s isn't a JSON object: %v", name, err)
	}
	return v, nil
}

// readObject reads a JSON object, or {} if it's missing, not a regular
// file, or not an object. Numbers stay json.Number.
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
