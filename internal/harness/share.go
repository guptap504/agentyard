package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// What every adapter needs and would otherwise write out again: small, and
// about no harness in particular.

// IndentJSON is v as indented JSON with a line end, the way a config file
// is written.
func IndentJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b) + "\n", err
}

// ShellQuote is s as one word of a POSIX shell command: as it is when it
// has only characters no shell reads, in single quotes otherwise.
func ShellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ParseObject reads a planned file's content, which must be a JSON object;
// name is the file's, for the error.
func ParseObject(content, name string) (map[string]any, error) {
	var v map[string]any
	if err := json.Unmarshal([]byte(content), &v); err != nil || v == nil {
		return nil, fmt.Errorf("planned %s isn't a JSON object: %v", name, err)
	}
	return v, nil
}

// ReadObject reads a JSON object from a config home, or {} if it's missing,
// not a regular file, or not a plain JSON object (the harness rewrites a
// broken file anyway, and a file with comments is replaced). Numbers stay
// json.Number, so a harness's timestamps and counters are written back
// exact.
func ReadObject(d Dir, name string) map[string]any {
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

// WriteJSON writes v into a config home as indented JSON with a line end.
func WriteJSON(d Dir, name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return d.Write(name, append(b, '\n'))
}

// HostKey reports whether the host login agentyard last read for the
// harness is an API key (not a sign-in).
func (a AuthInput) HostKey() bool {
	if a.HostMeta == nil {
		return false
	}
	m, ok := a.HostMeta()
	return ok && m.Kind == KindAPIKey
}

// StoreName is what a system's own store of secrets is called.
func StoreName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS Keychain"
	case "windows":
		return "Credential Manager"
	}
	return "Secret Service"
}

// ReplaceSpan is s with the text from the first from up to the next until
// after it (which stays) replaced by repl. Without both, s is as it was.
// Adapters reword the parts of a tool's description that speak of another
// harness with it.
func ReplaceSpan(s, from, until, repl string) string {
	a := strings.Index(s, from)
	if a < 0 {
		return s
	}
	e := strings.Index(s[a:], until)
	if e < 0 {
		return s
	}
	return s[:a] + repl + s[a+e:]
}
