package gitguard

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Warning is one project whose .git differs from what was accepted, as
// `agentyard status` shows it: the changes are named, their values cut.
type Warning struct {
	Agent       string    `json:"agent"`
	Path        string    `json:"path"`
	Since       time.Time `json:"since"`   // when the watch first saw it
	Summary     string    `json:"summary"` // "core.fsmonitor set; .git/hooks/pre-commit added"
	Changes     []Change  `json:"changes"` // values cut to TruncateAt
	Fingerprint string    `json:"fingerprint"`
}

// Review is `agentyard git review` and `agentyard git accept`: the changes
// with their values in full.
type Review struct {
	Agent string `json:"agent"`
	Path  string `json:"path"`
	// Baseline is when the accepted snapshot was taken; Accepted, whether a
	// person accepted it (false: taken when the agent first started).
	Baseline    time.Time `json:"baseline"`
	Accepted    bool      `json:"accepted"`
	Taken       time.Time `json:"taken"` // the snapshot reviewed now
	Fingerprint string    `json:"fingerprint"`
	Count       string    `json:"count"` // what the snapshot holds
	Changes     []Change  `json:"changes"`
	// Previews are the first lines of each added or changed hook, by
	// path (read, never run).
	Previews map[string]string `json:"previews,omitempty"`
	Notes    []string          `json:"notes,omitempty"`
}

// TruncateAt is how much of a value the audit log and status show.
const TruncateAt = 40

// Cut is the changes with their values cut to TruncateAt.
func Cut(cs []Change) []Change {
	out := make([]Change, len(cs))
	for i, c := range cs {
		out[i] = c.Truncated(TruncateAt)
	}
	return out
}

// Previews reads the first lines of each added or changed hook in s.
func Previews(s *State, cs []Change) map[string]string {
	out := map[string]string{}
	for _, c := range cs {
		if c.Kind != "hook" || c.Op == "removed" {
			continue
		}
		p := c.Name
		if !filepath.IsAbs(p) && !strings.HasPrefix(p, "~/") {
			p = filepath.Join(s.Dir, p)
		}
		if strings.HasPrefix(p, "~/") {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, p[2:])
		}
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		raw, err := readSmall(p)
		if err != nil {
			continue
		}
		out[c.Name] = preview(raw, 20)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// preview is up to n lines of text, with control characters shown as
// escapes so a hook can't write to the terminal.
func preview(raw []byte, n int) string {
	text := strings.TrimSuffix(string(raw), "\n")
	lines := strings.Split(text, "\n")
	more := 0
	if len(lines) > n {
		more = len(lines) - n
		lines = lines[:n]
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(Printable(strings.ReplaceAll(l, "\t", "    ")))
		b.WriteByte('\n')
	}
	if more > 0 {
		fmt.Fprintf(&b, "… %d more line(s)\n", more)
	}
	return b.String()
}

// Undo is a command that takes one change back, or "" if there's no
// simple one. Run in the project folder, git config only edits the file.
func (c Change) Undo() string {
	switch {
	case c.Kind == "config" && c.Op == "added" && c.Name != "(unreadable)":
		return fmt.Sprintf("git config --file %s --unset-all %s", shellQuote(c.File), shellQuote(c.Name))
	case c.Kind == "hook" && c.Op == "added":
		return "rm " + shellQuote(c.Name)
	case c.Kind == "layout" && c.Name == ".git/commondir" && c.Op == "added":
		return "rm .git/commondir"
	}
	return ""
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '/' || r == '.' || r == '-' || r == '_' || r == ':' || r == '~' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Text is the warning as status and the progress event say it, with ~ for
// home in the folder's path.
func (w Warning) Text(home string) string {
	return WarningText(w.Agent, w.Path, w.Summary, home)
}

// WarningText is the one-line warning about a project's .git.
func WarningText(agent, path, summary, home string) string {
	if h := strings.TrimSuffix(home, "/"); h != "" {
		if rest, ok := strings.CutPrefix(path, h+"/"); ok {
			path = "~/" + rest
		}
	}
	return fmt.Sprintf("%s changed .git (%s): don't run git in %s until you look. agentyard git review %s, then agentyard git accept %s if you asked for it",
		agent, Printable(summary), path, agent, agent)
}
