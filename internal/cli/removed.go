package cli

import (
	"context"
	"os"
	"path/filepath"

	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/store"
	"github.com/guptap504/agentyard/internal/sys"
)

// stopOnceRemoved is the daemon's, where it runs from a Microsoft Store
// package's copy: once the user has uninstalled that package, which tells
// nobody, it has everything here stop as the setup's uninstaller does.
// agentyard's data stays, as nobody was there to ask. With the setup's
// agentyard installed too, agents are that one's to run on.
func stopOnceRemoved(ctx context.Context, env Env) {
	exe, err := selfExe()
	if err != nil {
		return
	}
	p, ok := store.CopyOf(exe)
	if !ok {
		return
	}
	for storeLook.WaitRemoved(ctx, p) {
		if _, err := os.Stat(filepath.Join(env.Getenv("LOCALAPPDATA"), "Programs", "agentyard", "app", "agentyard.exe")); err == nil {
			continue
		}
		// Another process, since the daemon is one of those it stops.
		cmd := sys.Command(exe, "guest", "uninstall")
		if log, err := os.OpenFile(daemon.LogFile(env.dir()), os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			defer log.Close()
			cmd.Stdout, cmd.Stderr = log, log
		}
		if started, err := startDetached(cmd); err == nil {
			_ = started.Wait()
		}
	}
}

var storeLook = store.Look // the tests' is faster
