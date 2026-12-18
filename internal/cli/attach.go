package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/link"
	"github.com/smolmesh/smolmesh/internal/rexattach"
)

// runAttach is `smolmesh attach <project> [--window W] [--read-only]
// [--detach-key K]`: the agent's window in this terminal, as tmux attach
// shows a session, without Rex.app (P12). The agent starts first if it's
// stopped. Rex keeps running the session; detaching (ctrl-\) leaves it
// exactly as it was.
func runAttach(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("attach", `attach [--window W] [--read-only] [--detach-key ctrl-\] [--home DIR] <project>`, env)
	window := fs.String("window", "", "the window to show, by label (default: the agent's)")
	readOnly := fs.Bool("read-only", false, "watch only: take no keys but the detach key, leave the size alone")
	detachKey := fs.String("detach-key", `ctrl-\`, "the key that detaches: ctrl-<key>")
	home := fs.String("home", "", "the smolmesh home (default $SMOLMESH_HOME, else ~/.smolmesh); other hosts use it over ssh")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef(`usage: smolmesh attach <project> [--window W] [--read-only] [--detach-key ctrl-\]`)
	}
	key, err := rexattach.ParseDetachKey(*detachKey)
	if err != nil {
		return usagef("%v", err)
	}
	if *home != "" {
		get := env.Getenv
		env.Getenv = func(k string) string {
			if k == "SMOLMESH_HOME" {
				return *home
			}
			return get(k)
		}
	}
	in, out, ok := env.terminal()
	if !ok {
		return errors.New("attach needs a terminal: run it in kitty, Ghostty, iTerm… (to read a screen from a script: rex capture)")
	}
	agent := pos[0]
	if err := env.checkAgents(agent); err != nil {
		return err
	}
	lc, src, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	res, _, err := openAgent(ctx, env, lc, src, agent, pf)
	if err != nil {
		return err
	}
	if res.RemoteHost != "" {
		return env.attachRemote(ctx, agent, res.RemoteHost, *window, *readOnly, key.Name)
	}
	server := res.RexServer
	if server == "" {
		server = env.daemonRex(ctx, src)
	}
	if server == "" {
		if server, err = defaultRexServer(ctx); err != nil {
			return err
		}
	}
	w := *window
	if w == "" && len(res.Windows) > 0 {
		w = res.Windows[0] // the agent's window comes first
	}

	old, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return fmt.Errorf("attach: %w", err)
	}
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	resized := make(chan struct{}, 1)
	go func() {
		for range winch {
			select {
			case resized <- struct{}{}:
			default:
			}
		}
	}()
	attach := env.Attach
	if attach == nil {
		attach = rexattach.Attach
	}
	r, err := attach(ctx, rexattach.Options{
		Addr: server, SessionID: res.SessionID, Session: res.Session, Window: w,
		ReadOnly: *readOnly, Detach: key, Version: Version, Title: "smolmesh: " + agent + " (" + *detachKey + " detaches)",
		In: in, Out: out, Resized: resized,
		Size: func() (int, int, error) { return term.GetSize(int(out.Fd())) },
	})
	signal.Stop(winch)
	close(winch)
	term.Restore(int(in.Fd()), old)
	if err != nil {
		return fmt.Errorf("%s: %w", agent, err)
	}
	if r.Detached {
		fmt.Fprintf(env.Stderr, "%s: detached; the agent keeps running (smolmesh attach %s to come back)\n", agent, agent)
	} else {
		fmt.Fprintf(env.Stderr, "%s: %s\n", agent, r.Reason)
	}
	return nil
}

// terminal is stdin and stdout when both are terminals.
func (env Env) terminal() (in, out *os.File, ok bool) {
	in, ok1 := env.Stdin.(*os.File)
	out, ok2 := env.Stdout.(*os.File)
	if !ok1 || !ok2 || !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return nil, nil, false
	}
	return in, out, true
}

// daemonRex is the Rex server the daemon uses ("" = the default one, or
// the daemon doesn't say).
func (env Env) daemonRex(ctx context.Context, src any) string {
	if s, ok := src.(statuser); ok {
		if st, err := s.Status(ctx); err == nil && st.Daemon != nil && st.Daemon.Rex != "" {
			return st.Daemon.Rex
		}
	}
	return env.rexServer()
}

// defaultRexServer asks rex where the default server listens.
func defaultRexServer(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "server", "status", "--json").Output()
	if err != nil {
		return "", fmt.Errorf("finding the Rex server (rex server status): %w", err)
	}
	var st struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.Unmarshal(out, &st); err != nil || st.Endpoint == "" {
		return "", fmt.Errorf("rex server status --json printed no endpoint")
	}
	return st.Endpoint, nil
}

// attachRemote runs attach on the agent's host over ssh -t: that host's
// smolmesh attaches to its own Rex server, and ssh carries the terminal.
func (env Env) attachRemote(ctx context.Context, agent, host, window string, readOnly bool, detachKey string) error {
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	var h config.Host
	ok := false
	for _, x := range m.Hosts {
		if x.Name == host {
			h, ok = x, true
		}
	}
	if !ok || !h.Dials() {
		return fmt.Errorf("%s runs on host %s, which has no ssh url in hosts: (add one to attach from here, or run smolmesh attach on %s)", agent, host, host)
	}
	argv, err := link.AttachSSHArgs(h, bareName(agent), window, readOnly, detachKey)
	if err != nil {
		return err
	}
	run := env.Exec
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) error {
			c := exec.CommandContext(ctx, name, args...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		}
	}
	fmt.Fprintf(env.Stderr, "%s runs on %s: attaching over ssh\n", agent, host)
	return run(ctx, "ssh", argv...)
}

// bareName is the agent's name on its own host: name@host → name.
func bareName(agent string) string {
	if i := strings.LastIndexByte(agent, '@'); i > 0 {
		return agent[:i]
	}
	return agent
}
