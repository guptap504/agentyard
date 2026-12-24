package cli

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/plaintext"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
)

// signInner is a daemon connection that looks at logins and runs sign-ins
// (control.Client).
type signInner interface {
	SignIn(ctx context.Context, p control.SignInParams) (control.SignInResult, error)
}

func signInOf(ctx context.Context, src registry.Source, p control.SignInParams) (control.SignInResult, error) {
	si, ok := src.(signInner)
	if !ok {
		return control.SignInResult{}, ui.ErrOlderSignIn
	}
	r, err := si.SignIn(ctx, p)
	if err != nil && strings.Contains(err.Error(), "unknown method") {
		err = ui.ErrOlderSignIn
	}
	return r, err
}

// askStart comes before a start (or restart) of agent: what its repo spec
// asks for (askRepo), then the login it would start with. It returns
// whether to start.
func (env Env) askStart(ctx context.Context, src registry.Source, agent string, restart bool) (bool, error) {
	if start, err := env.askRepo(ctx, src, agent, restart); !start || err != nil {
		return start, err
	}
	return env.askLogin(ctx, src, agent, restart)
}

// askLogin asks what to do when agent has no login to start with. Without
// a person to ask, the start goes on and says what's missing itself.
func (env Env) askLogin(ctx context.Context, src registry.Source, agent string, restart bool) (bool, error) {
	if !env.asks() {
		return true, nil
	}
	if live, err := src.Live(ctx); err == nil && !restart {
		switch l := live[agent]; {
		case l.State == "", l.State == state.Stopped, l.State == state.Error && l.StateReason.StartFailed():
		default:
			return true, nil // it runs: nothing starts
		}
	}
	w := env.Stdout
	look := func() *signin.Need {
		r, err := signInOf(ctx, src, control.SignInParams{Action: control.SignInLook, Agent: agent})
		if err != nil {
			return nil // the start itself says what's wrong
		}
		return r.Need
	}
	for n := look(); n != nil; {
		fmt.Fprintf(w, "\n%s\n", plaintext.Visible(n.Title()))
		if n.Detail != "" {
			fmt.Fprintf(w, "%s\n", plaintext.Visible(n.Detail))
		}
		if g := signin.Group(n.Places, env.UserHome, n.OS); len(g) > 0 {
			fmt.Fprintf(w, "Looked in:\n")
			for _, p := range g {
				fmt.Fprintf(w, "  %s\n", plaintext.Visible(p))
			}
		}
		var keys []string
		fmt.Fprintln(w)
		if n.CanHere() {
			keys = append(keys, "here")
			how := plaintext.Visible(n.Command)
			if n.NotInstalled {
				how = "installs " + n.Label + " there first"
			}
			fmt.Fprintf(w, "  here    Sign in on %s: every agent that reuses the login gets it (%s)\n", n.Where(), how)
		} else {
			fmt.Fprintf(w, "  %s\n", plaintext.Visible(n.Instead))
		}
		if n.CanAgent() {
			keys = append(keys, "agent")
			fmt.Fprintf(w, "  agent   Sign in for %s only: its mode becomes login in mesh.yaml, and no other agent gets the login\n", agent)
		} else if n.AgentWhy != "" {
			fmt.Fprintf(w, "  (Not for this agent only: %s.)\n", n.AgentWhy)
		}
		keys = append(keys, "cancel")
		if len(keys) == 1 {
			return true, nil // the start waits for the login, and says so
		}
		fmt.Fprintf(w, "Which? [%s] (Enter: %s) ", strings.Join(keys, "/"), keys[0])
		line, err := readLine(env.Stdin)
		if err != nil {
			fmt.Fprintln(w)
			return false, nil
		}
		a := strings.ToLower(strings.TrimSpace(line))
		if a == "" {
			a = keys[0]
		}
		switch {
		case a == "c" || a == "cancel":
			return false, nil
		case (a == "a" || a == "agent") && n.CanAgent():
			b := &uiBackend{env: env}
			if err := b.OwnLogin(agent, n.Harness); err != nil {
				return false, err
			}
			fmt.Fprintf(w, "%s signs in by itself from now on (auth: { %s: { mode: login } } in mesh.yaml). %s\nagentyard attach %s shows its window.\n", agent, n.Harness, n.AgentHow, agent)
			return true, nil
		case (a == "h" || a == "here") && n.CanHere():
			err := env.signInNow(ctx, src, agent, n)
			if ctx.Err() != nil {
				return false, nil // Ctrl-C there: nothing starts
			}
			next := look()
			switch {
			case next == nil:
				fmt.Fprintf(w, "Signed in to %s on %s.\n", n.Label, n.Where())
			case err != nil:
				fmt.Fprintf(w, "\nThe sign-in ended without a login: %v\n", err)
			default:
				fmt.Fprintf(w, "\nThe sign-in ended, and there's still no login agents can use.\n")
			}
			n = next
		}
	}
	return true, nil
}

// signInNow runs n's sign-in on this terminal, as the user: here, or over
// ssh on the machine that needs it.
func (env Env) signInNow(ctx context.Context, src registry.Source, agent string, n *signin.Need) error {
	argv, command := n.Argv, n.Command
	if n.NotInstalled {
		fmt.Fprintf(env.Stdout, "Installing %s on %s…\n", n.Label, n.Where())
		if _, err := signInOf(ctx, src, control.SignInParams{Action: control.SignInInstall, Harness: n.Harness, Host: n.Host}); err != nil {
			return err
		}
		r, err := signInOf(ctx, src, control.SignInParams{Action: control.SignInLook, Agent: agent})
		if err != nil || r.Need == nil {
			return err
		}
		argv, command = r.Need.Argv, r.Need.Command
	}
	if len(argv) == 0 {
		return errors.New("its command isn't known")
	}
	if len(n.Pick) > 0 {
		id, err := env.pickSignIn(n)
		if err != nil {
			return err
		}
		if id != n.Pick[0].ID {
			argv, command = pickArgv(argv, n.Pick[0].ID, id), ""
		}
	}
	if n.Then != "" {
		fmt.Fprintf(env.Stdout, "%s\n\n", n.Then)
	}
	run := env.Exec
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) error {
			c := proc.CommandContext(ctx, name, args...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		}
	}
	if n.Host == "" {
		return run(ctx, argv[0], argv[1:]...)
	}
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	var h *config.Host
	for i := range m.Hosts {
		if m.Hosts[i].Name == n.Host {
			h = &m.Hosts[i]
		}
	}
	if h == nil || !h.Dials() {
		return fmt.Errorf("%s has no ssh url in hosts: sign in on it yourself", n.Host)
	}
	if command == "" || n.OS == "windows" {
		command = shellLine(argv, n.OS)
	}
	args, err := link.RunSSHArgs(*h, command)
	if err != nil {
		return err
	}
	return run(ctx, "ssh", args...)
}

// pickArgv is argv with the choice was replaced by id.
func pickArgv(argv []string, was, id string) []string {
	out := append([]string{}, argv...)
	for i := len(out) - 1; i > 0; i-- {
		if out[i] == was {
			out[i] = id
			break
		}
	}
	return out
}

func (env Env) pickSignIn(n *signin.Need) (string, error) {
	for {
		fmt.Fprintf(env.Stdout, "\nWith which provider?\n")
		for i, p := range n.Pick {
			fmt.Fprintf(env.Stdout, "  %2d  %s\n", i+1, p.Label)
		}
		fmt.Fprintf(env.Stdout, "Number (Enter: 1): ")
		line, err := readLine(env.Stdin)
		if err != nil {
			return "", err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return n.Pick[0].ID, nil
		}
		for i, p := range n.Pick {
			if line == fmt.Sprint(i+1) || strings.EqualFold(line, p.ID) {
				return p.ID, nil
			}
		}
	}
}

// shellLine is argv for the shell that ssh starts on a machine of goos. On
// Windows that's cmd or PowerShell: an encoded command is read alike by
// both.
func shellLine(argv []string, goos string) string {
	q := make([]string, len(argv))
	for i, s := range argv {
		if goos == "windows" {
			q[i] = "'" + strings.ReplaceAll(s, "'", "''") + "'"
		} else {
			q[i] = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	if goos != "windows" {
		return strings.Join(q, " ")
	}
	var b []byte
	for _, u := range utf16.Encode([]rune("& " + strings.Join(q, " "))) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return "powershell -NoProfile -EncodedCommand " + base64.StdEncoding.EncodeToString(b)
}
