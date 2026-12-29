//go:build darwin || windows

package browser

import "github.com/guptap504/agentyard/desktop/browser/wire"

// Chromium has the user's clipboard itself here.
type clip struct{}

func (p *page) gives()                {}
func (p *page) copied(*wire.Clipping) {}

func (e *engine) starts() (args, env []string) { return nil, nil }
