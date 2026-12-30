package uitest

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/report"
)

const reportLog = `{"time":"2026-12-30T08:00:09Z","level":"WARN","msg":"start failed: exit status 7 in /Users/jane.doe/src/billing","agent":"billing","op":"open","step":"vm","status":"fail"}` + "\n"

func (r *Rig) issue() url.Values {
	r.T.Helper()
	all := r.Sys.Opened()
	if len(all) != 1 {
		r.T.Fatalf("opened %q", all)
	}
	u, err := url.Parse(all[0])
	if err != nil || !strings.HasPrefix(all[0], report.New+"?") {
		r.T.Fatalf("opened %q", all[0])
	}
	return u.Query()
}

func TestReportProblem(t *testing.T) {
	r := New(t, Options{Before: func(r *Rig) { r.Daemon.DaemonLog = reportLog }})
	r.Go("billing")
	r.App.ReportProblem(nil)
	r.Settle()
	r.Has("Report a problem", "Steps to repeat it")
	if !r.Off("Open on GitHub") {
		t.Error("an empty report can be sent")
	}
	r.Fill("What happened?", "billing doesn't start")
	r.Settle()
	r.Shots("report")
	r.App.Report.Set(nil) // closed by mistake
	r.Settle()
	r.Hasnt("Open on GitHub")
	r.App.ReportProblem(nil)
	r.Settle()
	r.Click("Open on GitHub")
	r.Settle()
	q := r.issue()
	if q.Get("title") != "agent-4 doesn't start" && !strings.HasSuffix(q.Get("title"), " doesn't start") || strings.Contains(q.Get("title"), "billing") {
		t.Errorf("title %q", q.Get("title"))
	}
	for _, want := range []string{"### What happened\n\nagent-", `exit status 7 in ~/[path]`, "```json agentyard-report", `"from": "app"`} {
		if !strings.Contains(q.Get("body"), want) {
			t.Errorf("no %q in\n%s", want, q.Get("body"))
		}
	}
	if strings.Contains(q.Get("body"), "billing") || strings.Contains(q.Get("body"), "jane") {
		t.Errorf("a name is in\n%s", q.Get("body"))
	}
	r.Hasnt("Open on GitHub")
	r.App.ReportProblem(nil)
	r.Settle()
	if !r.Off("Open on GitHub") {
		t.Error("the sent report's words are still there")
	}
}

func TestReportOfAFailure(t *testing.T) {
	dir := t.TempDir()
	r := New(t)
	r.App.Fail("Stopping web", os.ErrDeadlineExceeded)
	r.Settle()
	r.Click("Report…")
	r.Settle()
	r.Has("The error")
	if r.Off("Open on GitHub") {
		t.Error("an error alone can't be sent")
	}
	r.Shots("report-error")
	r.Click("Copy")
	r.Settle()
	if s := r.Clipboard(); !strings.Contains(s, "### Error\n\nStopping web:\n\n```text\ni/o timeout") || !strings.Contains(s, `"fingerprint": "ay-`) {
		t.Errorf("copied %q", s)
	}
	r.Sys.Save = filepath.Join(dir, "r.md")
	r.Click("Save…")
	r.Until("the file", func() bool { b, _ := os.ReadFile(r.Sys.Save); return strings.Contains(string(b), "i/o timeout") })
	r.Click("The error")
	r.Settle()
	if !r.Off("Open on GitHub") {
		t.Error("with nothing said and the error left out it can be sent")
	}
	if len(r.Sys.Opened()) > 0 {
		t.Errorf("opened %q", r.Sys.Opened())
	}
}
