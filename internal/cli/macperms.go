package cli

import (
	"cmp"
	"context"
	"errors"
	"runtime"

	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/sshagent"
)

// macPermser is a daemon connection that asks macOS about permissions.
type macPermser interface {
	MacPerms(ctx context.Context) (*macperm.Status, error)
}

// MacPermissions asks the daemon, which asks from inside its Rex server:
// macOS judges agents by the app that started that server (through the
// daemon that started it), so its answer is theirs. With no daemon, or an
// older one, it's this process's app, unchecked: the app that will start
// the daemon.
func (b *uiBackend) MacPermissions(ctx context.Context) (*macperm.Status, error) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	if src, err := b.src(ctx); err == nil {
		if mp, ok := src.(macPermser); ok {
			if st, err := mp.MacPerms(ctx); err == nil && st != nil {
				if st.App == "" && !st.Rex { // an older daemon didn't find its app: most likely this one, which starts it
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

// sshStatuser is a daemon connection that reports a machine's SSH agent.
type sshStatuser interface {
	SSH(ctx context.Context, host string, hosts []string) (*sshagent.Status, error)
}

// SSHStatus asks host's daemon (through this one): the SSH agent that
// counts is the daemon's, the one that serves agents. With no daemon,
// it's this process's, for this machine.
func (b *uiBackend) SSHStatus(ctx context.Context, host string, hosts []string) (*sshagent.Status, error) {
	if src, err := b.src(ctx); err == nil {
		if sp, ok := src.(sshStatuser); ok {
			st, err := sp.SSH(ctx, host, hosts)
			if err != nil {
				return nil, err
			}
			if st == nil {
				return nil, errors.New("agentyard on " + cmp.Or(host, "this machine") + " is too old to share SSH keys: update it")
			}
			return st, nil
		}
	}
	if host != "" {
		return nil, errors.New("agentyard isn't running, so " + host + " can't be asked")
	}
	st := sshagent.Check(ctx, sshagent.Source(), hosts, sshagent.KnownHostsFiles(b.env.UserHome))
	return &st, nil
}
