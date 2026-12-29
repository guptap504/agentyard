//go:build !darwin && !windows

package browser

import "github.com/guptap504/agentyard/desktop/ui/app"

// New is nil: there's no engine for this system yet.
func New(Options) app.Engine { return nil }
