package cli

import (
	"context"
	"runtime"

	"github.com/guptap504/agentyard/internal/macperm"
)

// macPermser is a daemon connection that asks macOS about permissions.
type macPermser interface {
	MacPerms(ctx context.Context) (*macperm.Status, error)
}

// MacPermissions asks the daemon: macOS judges agents by the app that
// started it (agents, the Rex server and the daemon all inherit that
// app), so its answer is theirs. With no daemon, or an older one, it's
// this process's app, unchecked: the app that will start the daemon.
func (b *uiBackend) MacPermissions(ctx context.Context) (*macperm.Status, error) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	if src, err := b.src(ctx); err == nil {
		if mp, ok := src.(macPermser); ok {
			if st, err := mp.MacPerms(ctx); err == nil && st != nil {
				if st.App == "" { // it didn't find its app: most likely this one, which starts it
					a := macperm.About(ctx, macperm.App())
					st.App, st.Name, st.AdHoc = a.App, a.Name, a.AdHoc
				}
				return st, nil
			}
		}
	}
	st := macperm.About(ctx, macperm.App())
	return &st, nil
}
