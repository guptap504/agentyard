package harness

import (
	"encoding/json"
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
