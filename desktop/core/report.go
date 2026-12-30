package core

import (
	"os"
	"runtime"

	"github.com/guptap504/agentyard/internal/report"
)

// Report is what agentyard knows for a report of a problem. It reads the
// daemon's log, and always has something.
func (c *Core) Report() *report.Facts { return c.b.Report(c.ctx, "app") }

// FileReport opens GitHub's form for a new issue in the user's browser, with
// the report in it. What of it didn't fit is for the clipboard.
func (c *Core) FileReport(r *report.Report) (report.Fit, error) {
	url, fit := r.URL(runtime.GOOS)
	return fit, c.OpenURL(url)
}

// SaveReport writes it to a file.
func (c *Core) SaveReport(path string, r *report.Report) error {
	return os.WriteFile(path, []byte(r.Issue()), 0o600)
}
