package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/wire"
)

// logPrinter renders audit entries as sentences for a person at a
// terminal: "00:15:14  frontend → backend  t-1  task created (826 bytes,
// waits)". Piped output and --json keep the raw columns.
type logPrinter struct {
	w       io.Writer
	loc     *time.Location
	color   bool
	now     time.Time
	day     string               // the date of the last entry printed
	created map[string]time.Time // task → when it was created, for "replied in 30 s"
	who     int                  // width of the who column so far
}

func newLogPrinter(w io.Writer, loc *time.Location, color bool, now time.Time) *logPrinter {
	return &logPrinter{w: w, loc: loc, color: color, now: now, created: map[string]time.Time{}, who: 8}
}

// see records what later sentences need (task creation times) without
// printing: entries before -n's cut still count.
func (p *logPrinter) see(e audit.Entry) {
	if e.Kind == "task_created" && e.Task != "" {
		p.created[e.Task] = e.At
	}
	p.who = max(p.who, utf8.RuneCountInString(p.whoOf(e)))
}

// whoOf is the entry's who column: the agent, or "from → to" for a new task.
func (p *logPrinter) whoOf(e audit.Entry) string {
	if e.Kind == "task_created" {
		if to := detailStr(e.Detail, "to"); to != "" {
			return e.Agent + " → " + to
		}
	}
	if e.Agent == "" {
		return "agentyard"
	}
	return e.Agent
}

func (p *logPrinter) paint(code, s string) string {
	if !p.color || code == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p *logPrinter) print(e audit.Entry) {
	p.see(e)
	at := e.At.In(p.loc)
	if day := at.Format("Mon Jan 2"); day != p.day {
		if p.day != "" || day != p.now.In(p.loc).Format("Mon Jan 2") {
			fmt.Fprintln(p.w, p.paint("1", day))
		}
		p.day = day
	}
	who := p.whoOf(e)
	task := e.Task
	if task == "" {
		task = "-"
	}
	text, code := p.sentence(e)
	fmt.Fprintf(p.w, "%s  %s%s  %-5s  %s\n", p.paint("2", at.Format("15:04:05")), who, strings.Repeat(" ", p.who-utf8.RuneCountInString(who)), task, p.paint(code, text))
}

// sentence is one entry kind as words, and its colour (SGR code).
func (p *logPrinter) sentence(e audit.Entry) (string, string) {
	d := e.Detail
	what := deliveryWhat(detailStr(d, "kind"))
	switch e.Kind {
	case "task_created":
		var parts []string
		if n, ok := detailNum(d, "bytes"); ok {
			parts = append(parts, fmt.Sprintf("%d bytes", int(n)))
		}
		if w, ok := d["wait"].(bool); ok {
			parts = append(parts, map[bool]string{true: "waits", false: "doesn't wait"}[w])
		}
		if h, ok := detailNum(d, "hop"); ok && h > 1 {
			parts = append(parts, fmt.Sprintf("hop %d", int(h)))
		}
		return "task created" + paren(parts), "1"
	case "queued":
		s := "queued " + what
		if n, ok := detailNum(d, "bytes"); ok {
			s += fmt.Sprintf(" (%d bytes)", int(n))
		}
		if b, _ := d["redeliver"].(bool); b {
			s += ", to deliver again"
		}
		return s, ""
	case "typed":
		s := "typed " + what + " into its pane"
		if n, ok := detailNum(d, "attempt"); ok && n > 1 {
			s += fmt.Sprintf(" (attempt %d)", int(n))
		}
		return s, ""
	case "delivered":
		s := "delivered " + what
		if ms, ok := detailNum(d, "latency_ms"); ok {
			s += " in " + seconds(time.Duration(ms)*time.Millisecond)
		}
		if n, ok := detailNum(d, "attempts"); ok && n > 1 {
			s += fmt.Sprintf(" (%d attempts)", int(n))
		}
		return s, "32"
	case "unconfirmed":
		return "the typed text wasn't confirmed; trying again", "33"
	case "undeliverable":
		return "couldn't deliver " + what, "31"
	case "dropped":
		return "dropped " + what + reason(d, "why"), "33"
	case "checkpoint":
		if err := detailStr(d, "error"); err != "" {
			return "checkpoint failed: " + err, "31"
		}
		return "checkpoint " + sha7(detailStr(d, "sha")) + " (agentyard rollback " + e.Agent + " " + e.Task + " goes back to it)", "2"
	case "replied":
		s := "replied"
		if t, ok := p.created[e.Task]; ok {
			s += " in " + seconds(e.At.Sub(t))
		}
		var flags []string
		if b, _ := d["breaking"].(bool); b {
			flags = append(flags, "breaking")
		}
		if b, _ := d["deviations"].(bool); b {
			flags = append(flags, "deviations")
		}
		if c := detailStr(d, "commit"); c != "" {
			s += ", commit " + sha7(c)
		}
		return s + paren(flags), "32"
	case "reply_returned":
		s := "got the reply as its tool result"
		if st := detailStr(d, "status"); st != "" {
			s = "got " + st + " as its tool result"
		}
		if n, ok := detailNum(d, "elapsed_s"); ok {
			s += " after " + seconds(time.Duration(n*float64(time.Second)))
		}
		return s, "32"
	case "reply_seen":
		return "read the reply", ""
	case "waiter_gone":
		return "stopped waiting for the reply: it will be typed in", "33"
	case "wait_capped":
		s := "stopped waiting"
		if n, ok := detailNum(d, "after_s"); ok {
			s += " after " + seconds(time.Duration(n*float64(time.Second)))
		}
		return s + ": the reply will be typed in", ""
	case "task_failed":
		return "task failed" + reason(d, "why"), "31"
	case "task_canceled":
		s := "canceled the task"
		if b, _ := d["killed"].(bool); b {
			s = "killed the task (agentyard kill)"
		}
		if b, _ := d["delivered"].(bool); b {
			s += " (after it was delivered)"
		}
		return s, "33"
	case "accepted":
		return "accepted (agentyard accept)", ""
	case "deferred":
		return "deferred (agentyard defer): typed in once nobody is at the pane", ""
	case "paused", "resumed":
		what := "all delivery"
		if e.Trace != "" {
			what = "trace " + e.Trace
		}
		verb := map[string]string{"paused": "paused ", "resumed": "resumed "}[e.Kind]
		return verb + what + " (agentyard " + strings.TrimSuffix(e.Kind, "d") + ")" + listDetail(d, "open", "open: "), "33"
	case "killed":
		what := "every trace"
		if e.Trace != "" {
			what = "trace " + e.Trace
		}
		return "killed " + what + " (agentyard kill)" + listDetail(d, "tasks", "cancelled: "), "31"
	case "touched":
		s := "a person " + map[string]string{"focused": "focused it", "typed": "typed into it", "open": "opened it"}[detailStr(d, "how")]
		if config.SubOf(e.Agent) == "" {
			s += ": idle_timeout no longer applies"
		}
		return s, "2"
	case "room_made":
		return "stopping it, with nothing to do, to make room for " + or(detailStr(d, "for"), "another subagent"), "33"
	case "idle_stopped":
		s := "idle_timeout: stopping it"
		if n, ok := detailNum(d, "idle_timeout_s"); ok {
			if int(n)%60 == 0 {
				s += fmt.Sprintf(" after %d min idle", int(n)/60)
			} else {
				s += " after " + seconds(time.Duration(n*float64(time.Second))) + " idle"
			}
		}
		return s, "33"
	case "idle_stop_failed":
		return "idle_timeout: couldn't stop it" + reason(d, "error"), "31"
	case "approved":
		return "approved (agentyard approve)", "32"
	case "denied":
		return "denied (agentyard deny)", "33"
	case "guardrail":
		s := "stopped by guardrail " + or(detailStr(d, "limit"), "?")
		if detailStr(d, "limit") == "killed" {
			s = "send refused: you killed this trace (agentyard kill)"
		}
		if to := detailStr(d, "to"); to != "" {
			s += " (sending to " + to + ")"
		}
		return s, "31"
	case "hook":
		s := "hook " + or(detailStr(d, "event"), "?")
		var parts []string
		for _, k := range []string{"source", "reason"} {
			if v := detailStr(d, k); v != "" {
				parts = append(parts, v)
			}
		}
		if b, _ := d["replayed"].(bool); b {
			parts = append(parts, "replayed")
		}
		return s + paren(parts), "2"
	case "spawned":
		var parts []string
		if t := detailStr(d, "template"); t != "" {
			parts = append(parts, "template "+t)
		}
		if b, _ := d["built"].(bool); b {
			parts = append(parts, "built it")
		}
		if b, _ := d["created"].(bool); b {
			parts = append(parts, "new VM")
		}
		if b, _ := d["continue"].(bool); b {
			parts = append(parts, "continuing its conversation")
		}
		if t := detailStr(d, "task"); t != "" {
			parts = append(parts, "for "+t)
		}
		return "started" + paren(parts), "34"
	case "spawn_failed":
		return "start failed" + reason(d, "error"), "31"
	case "agent_exited":
		s := "the agent exited"
		if w := detailStr(d, "window"); w != "" {
			s = "the agent exited at launch: " + w
		}
		if b, _ := d["redeliver"].(bool); b {
			s += "; its message will be delivered again"
		}
		return s, "33"
	case "restarted":
		return "restarted (agentyard restart)", "34"
	case "stopped":
		s := "stopped"
		if by := detailStr(d, "by"); by != "" {
			s += " by " + by
		}
		switch f := d["failed"].(type) {
		case []any:
			if len(f) > 0 {
				names := make([]string, len(f))
				for i, v := range f {
					names[i] = fmt.Sprint(v)
				}
				s += "; failed back " + strings.Join(names, ", ")
			}
		case float64:
			if f > 0 {
				s += fmt.Sprintf("; %d tasks failed back", int(f))
			}
		}
		return s, "2"
	case "notice":
		return "notice: " + detailStr(d, "msg"), "33"
	case "rex_close_failed":
		return "couldn't close Rex block " + detailStr(d, "block") + reason(d, "error"), "31"
	case "rex_watch_failed":
		return "couldn't watch Rex session " + detailStr(d, "session") + reason(d, "error"), "31"
	case "reconciled":
		s := "after a daemon restart, its window was " + or(detailStr(d, "as"), "?")
		if b, _ := d["sweep"].(bool); b {
			s += "; stopping its VM"
		}
		return s, "2"
	case "hook_ignored":
		return "ignored hook " + or(detailStr(d, "event"), "?") + reason(d, "why"), "2"
	case "vm_stop_failed":
		return "couldn't stop VM " + detailStr(d, "vm") + reason(d, "error"), "31"
	case "session_destroyed":
		return "removed its empty Rex session " + or(detailStr(d, "label"), detailStr(d, "session")), "2"
	case "reset":
		return "state wiped (agentyard reset)" + counts(d, "failed", "cancelled", "dropped"), "33"
	case "agent_added":
		return "added to the mesh (mesh.yaml reloaded)", "34"
	case "agent_readded":
		return "back in the mesh (mesh.yaml reloaded)", "34"
	case "agent_removed":
		return "removed from the mesh (mesh.yaml reloaded)", "33"
	case "orchestrator_action":
		s := detailStr(d, "did")
		if r := detailStr(d, "reason"); r != "" {
			s += " (" + r + ")"
		}
		if t := detailStr(d, "approved_task"); t != "" {
			s += ", approved by you as " + t
		}
		return s, "34"
	case "browser":
		s := "opened " + detailStr(d, "url") + " in its browser"
		switch do := detailStr(d, "do"); {
		case do != "":
			s = "used a page in its browser (" + strings.ReplaceAll(do, "_", " ") + ")"
		case detailStr(d, "tool") == wire.MethodBrowserRead:
			s = "read a page in its browser"
		case detailStr(d, "tool") == wire.MethodBrowserRun:
			s = "ran JavaScript on a page in its browser"
		}
		return s + reason(d, "error"), "2"
	case "result_published":
		return detailStr(d, "did"), "2"
	case "prompt_answered":
		return "you answered its prompt from a chat", "2"
	case "connector_used":
		return "used " + detailStr(d, "connector") + ": " + detailStr(d, "tool") + reason(d, "error"), "2"
	case "tool_failed":
		return "its " + gitguard.Printable(detailStr(d, "tool")) + " failed" + reason(d, "error"), "33"
	case "canvas_write":
		return detailStr(d, "did"), "2"
	case "port_opened", "port_closed", "forward_opened", "forward_closed":
		// A program in the agent's tab or sandbox listened on a port, or
		// this machine's forward to one (the daemon's ports.go words it).
		return gitguard.Printable(detailStr(d, "msg")), "2"
	case "orchestrator_refused":
		return "couldn't " + strings.ReplaceAll(detailStr(d, "action"), "_", " ") + " " + detailStr(d, "target") + reason(d, "error"), "33"
	case "peer_added":
		return "may now send tasks to " + detailStr(d, "peer"), "34"
	case "peer_removed":
		return "may no longer send tasks to " + detailStr(d, "peer"), "33"
	case "settings_changed":
		var ch []string
		if l, ok := d["changes"].([]any); ok {
			for _, x := range l {
				ch = append(ch, fmt.Sprint(x))
			}
		} else if l, ok := d["changes"].([]string); ok {
			ch = l
		}
		return "settings changed: " + strings.Join(ch, "; "), "34"
	case "agent_forgotten":
		return "forgotten: no longer in mesh.yaml", "2"
	case "listen_failed":
		return "couldn't open its agent socket" + reason(d, "error"), "31"
	case "git_config_changed":
		return "changed .git in a way that can run a command on the host: " + gitguard.Printable(detailStr(d, "summary")) + " (agentyard git review " + e.Agent + ")", "33"
	case "git_config_accepted":
		return "its .git accepted as it is (agentyard git accept): " + gitguard.Printable(detailStr(d, "summary")), "34"
	case "git_config_restored":
		return "its .git is back to the accepted state", "2"
	}
	// A kind this version doesn't know: its name and its details.
	s := strings.ReplaceAll(e.Kind, "_", " ")
	if len(d) > 0 {
		keys := make([]string, 0, len(d))
		for k := range d {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			b, _ := json.Marshal(d[k])
			parts = append(parts, k+"="+string(b))
		}
		s += " (" + strings.Join(parts, ", ") + ")"
	}
	return s, ""
}

// listDetail is ", prefix a, b" for a list detail, or "" when it's empty.
func listDetail(d map[string]any, k, prefix string) string {
	l, _ := d[k].([]any)
	if len(l) == 0 {
		return ""
	}
	names := make([]string, len(l))
	for i, v := range l {
		names[i] = fmt.Sprint(v)
	}
	return "; " + prefix + strings.Join(names, ", ")
}

func detailStr(d map[string]any, k string) string {
	switch v := d[k].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func detailNum(d map[string]any, k string) (float64, bool) {
	switch v := d[k].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

func paren(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func reason(d map[string]any, k string) string {
	if v := detailStr(d, k); v != "" {
		return ": " + v
	}
	return ""
}

// seconds is "0.3 s", "30 s", "2 min 22 s".
func seconds(d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return fmt.Sprintf("%.1f s", d.Seconds())
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Round(time.Second).Seconds()))
	default:
		d = d.Round(time.Second)
		return fmt.Sprintf("%d min %d s", int(d.Minutes()), int(d.Seconds())%60)
	}
}

func sha7(sha string) string { return sha[:min(len(sha), 7)] }

// deliveryWhat names a delivery by its kind (the envelope header).
func deliveryWhat(kind string) string {
	switch kind {
	case "a2a", "task":
		return "the task"
	case "a2a reply", "reply":
		return "the reply"
	case "a2a cancel", "cancel":
		return "the cancel notice"
	case "a2a reminder":
		return "the reminder"
	case "agentyard brief", "brief":
		return "the brief"
	case "":
		return "a message"
	}
	return "a " + kind
}

// counts is " (2 failed, 1 dropped)" for the non-zero counts or lists.
func counts(d map[string]any, keys ...string) string {
	var parts []string
	for _, k := range keys {
		n := 0
		switch v := d[k].(type) {
		case float64:
			n = int(v)
		case []any:
			n = len(v)
		}
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	return paren(parts)
}

// writeTaskFooter ends `agentyard log --task T` on a terminal with the
// task's git trail: the checkpoint taken before it, the commit its reply
// named, and how to undo it.
func writeTaskFooter(w io.Writer, task string, entries []audit.Entry) {
	var cp, commit, agent string
	for _, e := range entries {
		switch e.Kind {
		case "checkpoint":
			if sha := detailStr(e.Detail, "sha"); sha != "" {
				cp, agent = sha, e.Agent
			}
		case "replied":
			if c := detailStr(e.Detail, "commit"); c != "" {
				commit = c
			}
			if agent == "" {
				agent = e.Agent
			}
		}
	}
	if cp == "" && commit == "" {
		return
	}
	var parts []string
	if cp != "" {
		parts = append(parts, "checkpoint "+sha7(cp)+" before it ("+"refs/agentyard/checkpoints/"+task+")")
	} else {
		parts = append(parts, "no checkpoint")
	}
	if commit != "" {
		parts = append(parts, "reply commit "+sha7(commit))
	} else {
		parts = append(parts, "no commit in its reply")
	}
	fmt.Fprintf(w, "\n%s: %s.", task, strings.Join(parts, "; "))
	if cp != "" && agent != "" {
		fmt.Fprintf(w, " agentyard rollback %s %s shows what undoing it removes.", agent, task)
	}
	fmt.Fprintln(w)
}
