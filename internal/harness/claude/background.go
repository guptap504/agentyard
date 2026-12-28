package claude

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// Claude Code can move a conversation to its background (← in its window): a
// new session, in a process that outlives the window, goes on with it. While
// that one runs:
//
//   - claude --continue exits ("Your most recent conversation is running in
//     the background"), or, after a /clear there, opens an older one;
//   - claude --resume <id> with any flag exits too;
//   - claude attach <id> takes no flags: the conversation would keep the
//     model and permissions it was started with, and get no first message.
//
// So a launch ends the background session first and then resumes it by its
// id, in the window. claude stop keeps the conversation, and works after a
// reboot too, with nothing left running (all checked with 2.1.358).

// background reports whether a hook's session is one in the background, its
// short name, and the session it was moved from. Claude has that last in the
// job's state until the first turn there; a copy made with /fork never has.
func background(getenv func(string) string) (job, movedFrom string, ok bool) {
	dir := getenv("CLAUDE_JOB_DIR")
	if dir == "" {
		return "", "", false
	}
	var st struct {
		MovedFrom string `json:"movedFromSessionId"`
	}
	if f, err := os.Open(filepath.Join(dir, "state.json")); err == nil {
		b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
		f.Close()
		_ = json.Unmarshal(b, &st)
	}
	return filepath.Base(dir), st.MovedFrom, true
}

var (
	sessionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	jobID     = regexp.MustCompile(`^[0-9a-f]{8}$`)
)

// reopen is Launch.Reopen for the Claude exe with its config in cfg.
func reopen(exe, cfg string) func(harness.Conversation) (first, args []string) {
	return func(c harness.Conversation) (first, args []string) {
		switch {
		case jobID.MatchString(c.Job):
			first = []string{exe, "stop", c.Job}
		case sessionID.MatchString(c.Moved):
			first = []string{exe, "stop", c.Moved}
		}
		// Until its first turn there, a moved conversation is only in the
		// session it came from.
		for _, id := range []string{c.Moved, c.Session} {
			if sessionID.MatchString(id) && hasTranscript(cfg, id) {
				return first, []string{"--resume", id}
			}
		}
		return first, nil
	}
}

// hasTranscript reports whether Claude (config dir cfg) keeps session id, of
// any folder: it names a folder's by the path as it resolved it.
func hasTranscript(cfg, id string) bool {
	dir := filepath.Join(cfg, "projects")
	folders, _ := os.ReadDir(dir)
	for _, f := range folders {
		if fi, err := os.Lstat(filepath.Join(dir, f.Name(), id+".jsonl")); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// inBackground is Claude's refusal to continue or resume a session that runs
// in the background, with all space taken out: a window wraps it anywhere.
var inBackground = regexp.MustCompile(`runninginthebackground\((?:session)?([0-9a-f]{8}(?:(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})?)\)`)

// stillOpen is Status.StillOpen.
func stillOpen(window string) string {
	m := inBackground.FindStringSubmatch(strings.Join(strings.Fields(window), ""))
	if m == nil {
		return ""
	}
	return "its last conversation is still open in Claude's background, so it wasn't started with an empty one. In another tab, claude attach " + m[1] +
		" opens it; after claude stop " + m[1] + " (which keeps the conversation) the agent continues it when it's started"
}
