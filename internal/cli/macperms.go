package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/ui"
)

// runMacPerms is agentyard macos-permissions [--ask PERM] [--out FILE]:
// what this process's responsible app may do (Screen Recording,
// Accessibility), as JSON; --ask first has macOS show its prompt for one.
// The app runs it in a Rex session (macPermissions), where the answer is
// Rex Server's: what Mac shells and agents without isolation get.
func runMacPerms(args []string, env Env) error {
	fs := flag.NewFlagSet("macos-permissions", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	ask := fs.String("ask", "", "show macOS's prompt for "+macperm.Screen+" or "+macperm.Accessibility+" first")
	out := fs.String("out", "", "write the JSON here instead of stdout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *ask != "" {
		if err := macperm.Ask(*ask); err != nil {
			return err
		}
	}
	b, err := json.Marshal(macperm.Check())
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = fmt.Fprintln(env.Stdout, string(b))
		return err
	}
	return atomicfile.Write(*out, b, 0o600)
}

// rexApp is what macOS calls the app responsible for Rex sessions.
const rexApp = "Rex Server"

// macPermissions runs agentyard macos-permissions in a Rex session of the
// daemon's Rex server, so macOS answers for, and asks on behalf of, the
// app it holds responsible there: Rex Server. ask "" only checks.
func (b *uiBackend) macPermissions(ctx context.Context, ask string) (ui.MacPermissions, error) {
	res := ui.MacPermissions{App: rexApp}
	if runtime.GOOS != "darwin" {
		return res, nil
	}
	exe := b.env.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return res, err
		}
	}
	dir := filepath.Join(b.env.dir(), "run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return res, err
	}
	n := strconv.FormatInt(time.Now().UnixNano(), 36)
	out := filepath.Join(dir, "macos-permissions-"+n+".json")
	defer os.Remove(out)

	var server string
	if src, err := b.src(ctx); err == nil {
		server = b.env.daemonRex(ctx, src)
	} else {
		server = b.env.rexServer()
	}
	rex := func(args ...string) *exec.Cmd {
		g := []string{"--autostart=false"}
		if server != "" {
			g = append(g, "-S", server)
		}
		return exec.CommandContext(ctx, "rex", append(g, args...)...)
	}
	argv := []string{exe, "macos-permissions", "--out", out}
	if ask != "" {
		argv = append(argv, "--ask", ask)
	}
	label := "agentyard-check-" + n
	if o, err := rex(append([]string{"new", label, "--shell=none", "--json", "--"}, argv...)...).CombinedOutput(); err != nil {
		return res, fmt.Errorf("running the check in a Rex session: %v: %s", err, o)
	}
	defer rex("kill", label).Run() // it stays once the check exits

	deadline := time.Now().Add(15 * time.Second)
	for {
		data, err := os.ReadFile(out)
		if err == nil {
			var st macperm.State
			if err := json.Unmarshal(data, &st); err != nil {
				return res, fmt.Errorf("the check's answer: %w", err)
			}
			res.Supported, res.ScreenRecording, res.Accessibility = st.Supported, st.Screen, st.Accessibility
			if !st.Supported {
				res.Why = filepath.Base(exe) + " was built without macOS's permission calls (cgo)"
			}
			return res, nil
		}
		if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			return res, fmt.Errorf("the check in Rex didn't answer (%v)", err)
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// MacPermissions: see ui.Backend.
func (b *uiBackend) MacPermissions(ctx context.Context, ask string) (ui.MacPermissions, error) {
	return b.macPermissions(ctx, ask)
}
