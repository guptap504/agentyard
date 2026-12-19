package setup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/progress"
)

// ensureSmolvm finds smolvm at the pinned version (runtime/bin, then the
// PATH), else installs the pinned release into runtime/smolvm-<version>.
func ensureSmolvm(ctx context.Context, o Options, rep *progress.Reporter, install bool) (*Tool, error) {
	rep.Begin(StepSmolvm)
	version := func(path string) string {
		out, err := o.Run(ctx, path, "--version")
		if err != nil {
			return ""
		}
		return strings.TrimPrefix(strings.TrimSpace(firstLine(string(out))), "smolvm ")
	}
	ours := filepath.Join(BinDir(o.Home), "smolvm")
	if v := version(ours); v == SmolvmVersion {
		target, _ := filepath.EvalSymlinks(ours)
		t := &Tool{Path: ours, Version: v, Source: sourceOf(o.Home, target)}
		rep.OK(StepSmolvm, "smolvm "+v+" ("+t.Source+")", map[string]any{"path": target})
		return t, nil
	}
	if p, err := o.LookPath("smolvm"); err == nil {
		if v := version(p); v == SmolvmVersion {
			if !install {
				rep.Info(StepSmolvm, "smolvm "+v+" at "+p+": setup will use it", nil)
				return nil, ErrMissing
			}
			target, err := filepath.EvalSymlinks(p)
			if err != nil {
				return nil, err
			}
			if err := link(o.Home, "smolvm", target); err != nil {
				return nil, err
			}
			rep.OK(StepSmolvm, "smolvm "+v+", already installed at "+p, map[string]any{"path": target})
			return &Tool{Path: ours, Version: v, Source: p}, nil
		} else if v != "" {
			rep.Info(StepSmolvm, fmt.Sprintf("smolvm %s at %s isn't the version agentyard is tested with (%s): it's left as it is, and agentyard uses its own", v, p, SmolvmVersion), nil)
		}
	}
	a, ok := o.SmolvmAssets[o.platform()]
	if !ok {
		return nil, fmt.Errorf("no smolvm release for %s", o.platform())
	}
	if !install {
		rep.Info(StepSmolvm, fmt.Sprintf("smolvm %s will be downloaded (%s)", SmolvmVersion, mb(a.Size)), nil)
		return nil, ErrMissing
	}
	dir := filepath.Join(Dir(o.Home), "smolvm-"+SmolvmVersion)
	rep.Start(StepSmolvm, fmt.Sprintf("downloading smolvm %s (%s)", SmolvmVersion, mb(a.Size)), map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home))
	if err != nil {
		return nil, err
	}
	defer os.Remove(file)
	if err := untarGz(file, dir, 1); err != nil {
		return nil, fmt.Errorf("unpacking %s: %w", filepath.Base(a.URL), err)
	}
	bin := filepath.Join(dir, "smolvm")
	if o.GOOS == "darwin" {
		if err := checkSigned(ctx, o, filepath.Join(dir, "smolvm-bin"), ""); err != nil {
			return nil, err
		}
	}
	if v := version(bin); v != SmolvmVersion {
		return nil, fmt.Errorf("the unpacked smolvm reports %q, not %s", v, SmolvmVersion)
	}
	if err := link(o.Home, "smolvm", bin); err != nil {
		return nil, err
	}
	rep.OK(StepSmolvm, "smolvm "+SmolvmVersion+" installed in "+dir, map[string]any{"path": bin})
	return &Tool{Path: ours, Version: SmolvmVersion, Source: "installed by agentyard"}, nil
}

// ensureRex finds Superlogical's rex (runtime/bin, the PATH, Rex.app),
// else installs the pinned release: Rex.app into ~/Applications on macOS,
// the .deb's rex unpacked into runtime/rex-<version> on Linux.
func ensureRex(ctx context.Context, o Options, rep *progress.Reporter, install bool) (*Tool, error) {
	rep.Begin(StepRex)
	ours := filepath.Join(BinDir(o.Home), "rex")
	if v := rexVersion(ctx, o, ours); v != "" {
		target, _ := filepath.EvalSymlinks(ours)
		t := &Tool{Path: ours, Version: v, Source: sourceOf(o.Home, target)}
		rep.OK(StepRex, "Rex "+v+" ("+t.Source+")", map[string]any{"path": target})
		return t, nil
	}
	var found []string
	if p, err := o.LookPath("rex"); err == nil {
		found = append(found, p)
	}
	if o.GOOS == "darwin" {
		for _, d := range o.Apps {
			found = append(found, rexInApp(filepath.Join(d, "Rex.app")))
		}
	}
	for _, p := range found {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		v := rexVersion(ctx, o, target)
		if v == "" {
			if _, err := os.Stat(target); err == nil {
				rep.Info(StepRex, p+" isn't Superlogical's Rex (Homebrew's rex is another program): it's left alone", nil)
			}
			continue
		}
		if !install {
			rep.Info(StepRex, "Rex "+v+" at "+p+": setup will use it", nil)
			return nil, ErrMissing
		}
		if err := link(o.Home, "rex", target); err != nil {
			return nil, err
		}
		rep.OK(StepRex, "Rex "+v+", already installed at "+p, map[string]any{"path": target})
		return &Tool{Path: ours, Version: v, Source: p}, nil
	}
	a, ok := o.RexAssets[o.platform()]
	if !ok {
		return nil, fmt.Errorf("no Rex release for %s", o.platform())
	}
	if !install {
		rep.Info(StepRex, fmt.Sprintf("Rex %s will be downloaded from Superlogical (%s)", RexVersion, mb(a.Size)), nil)
		return nil, ErrMissing
	}
	rep.Start(StepRex, fmt.Sprintf("downloading Rex %s from Superlogical (%s)", RexVersion, mb(a.Size)), map[string]any{"url": a.URL})
	file, err := fetch(ctx, o.HTTP, a, Dir(o.Home))
	if err != nil {
		return nil, err
	}
	defer os.Remove(file)
	var bin, where string
	if o.GOOS == "darwin" {
		app := filepath.Join(o.Apps[len(o.Apps)-1], "Rex.app")
		if err := installApp(ctx, o, file, app); err != nil {
			return nil, err
		}
		bin, where = rexInApp(app), app
	} else {
		dir := filepath.Join(Dir(o.Home), "rex-"+RexVersion)
		if err := unpackRexDeb(file, dir, filepath.Join(o.User, ".terminfo")); err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", filepath.Base(a.URL), err)
		}
		bin, where = filepath.Join(dir, "rex"), dir
	}
	v := rexVersion(ctx, o, bin)
	if v == "" {
		return nil, fmt.Errorf("the installed rex (%s) doesn't run", bin)
	}
	if err := link(o.Home, "rex", bin); err != nil {
		return nil, err
	}
	rep.OK(StepRex, "Rex "+v+" installed in "+where, map[string]any{"path": bin})
	return &Tool{Path: ours, Version: v, Source: "installed by agentyard"}, nil
}

// rexInApp is the rex command inside a Rex.app.
func rexInApp(app string) string {
	return filepath.Join(app, "Contents", "Helpers", "Rex Server.rex", "Contents", "MacOS", "rex")
}

// rexVersion is the version Superlogical's rex at path reports, or "" when
// it isn't there or isn't that rex (Homebrew's rex is another program).
func rexVersion(ctx context.Context, o Options, path string) string {
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	out, err := o.Run(ctx, path, "version")
	if err != nil {
		return ""
	}
	s := string(out)
	if !strings.HasPrefix(s, "rex ") || !strings.Contains(s, "commit:") {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(firstLine(s)), "rex ")
}

// sourceOf says where runtime/bin's link leads.
func sourceOf(home, target string) string {
	dir := Dir(home)
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d // target is resolved too (/var is /private/var on macOS)
	}
	if strings.HasPrefix(target, dir+string(filepath.Separator)) {
		return "installed by agentyard"
	}
	if target == "" {
		return "runtime/bin"
	}
	return target
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func mb(n int64) string {
	return fmt.Sprintf("%d MB", (n+(1<<20)/2)>>20)
}

// ensureClaude finds this account's Claude Code (the PATH, then
// ~/.local/bin, where Anthropic's installer puts it), else runs that
// installer as the user for ClaudeVersion. runtime/bin/claude links it.
func ensureClaude(ctx context.Context, o Options, rep *progress.Reporter, install bool) (*Tool, error) {
	rep.Begin(StepClaude)
	version := func(path string) string {
		out, err := o.Run(ctx, path, "--version")
		if err != nil {
			return ""
		}
		v, _, _ := strings.Cut(strings.TrimSpace(firstLine(string(out))), " ")
		return v
	}
	ours := filepath.Join(BinDir(o.Home), "claude")
	var candidates []string
	if p, err := o.LookPath("claude"); err == nil {
		candidates = append(candidates, p)
	}
	local := filepath.Join(o.User, ".local", "bin", "claude")
	candidates = append(candidates, local)
	for _, p := range candidates {
		target, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		v := version(target)
		if v == "" {
			continue
		}
		if !install {
			rep.Info(StepClaude, "Claude Code "+v+" at "+p+": agents will use it", nil)
			return nil, ErrMissing
		}
		if err := link(o.Home, "claude", target); err != nil {
			return nil, err
		}
		rep.OK(StepClaude, "Claude Code "+v+", already installed at "+p+" (agents use your own Claude: its login and settings)", map[string]any{"path": target})
		return &Tool{Path: ours, Version: v, Source: p}, nil
	}
	if !install {
		rep.Info(StepClaude, "Claude Code "+ClaudeVersion+" will be installed with Anthropic's installer, into ~/.local/bin", nil)
		return nil, ErrMissing
	}
	rep.Start(StepClaude, "installing Claude Code "+ClaudeVersion+" with Anthropic's installer (claude.ai/install.sh), as you, into ~/.local/bin", nil)
	if _, err := o.Run(ctx, "sh", "-c", `curl -fsSL https://claude.ai/install.sh | bash -s -- "$1"`, "install-claude", ClaudeVersion); err != nil {
		return nil, fmt.Errorf("Anthropic's installer failed: %w", err)
	}
	v := version(local)
	if v == "" {
		return nil, fmt.Errorf("the installer ran, but %s doesn't run", local)
	}
	if err := link(o.Home, "claude", local); err != nil {
		return nil, err
	}
	rep.OK(StepClaude, "Claude Code "+v+" installed in ~/.local/bin; log in once in an agent's window (claude asks)", map[string]any{"path": local})
	return &Tool{Path: ours, Version: v, Source: "installed by agentyard"}, nil
}
