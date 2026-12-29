package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/guptap504/agentyard/internal/guest"
	"github.com/guptap504/agentyard/internal/spec"
)

// runGuestShell is `agentyard guest shell [--sock S] [--cd DIR] [--env K=V]…
// [--note TEXT] -- [CMD…]`: a tab of an agent that has start commands (its
// shell_start: setting). It gets them from the daemon and becomes the
// account's own shell, which runs them after its startup files, and then
// CMD, if there is one (guest.StartShell). Without them (the daemon doesn't
// answer, or it's a shell agentyard can't run them in) it says so and is
// the shell the tab would be otherwise. Not for people: the daemon writes
// these command lines.
func runGuestShell(ctx context.Context, args []string, env Env) int {
	f, err := launchFlags(args)
	if err == nil {
		err = launchEnv("", f.vars)
	}
	if err != nil {
		fmt.Fprintln(env.Stderr, "agentyard guest shell:", err)
		return 2
	}
	if f.note != "" {
		fmt.Fprintln(env.Stdout, f.note)
	}
	without := func(err error) { fmt.Fprintf(env.Stderr, "agentyard: without this agent's start commands: %v\n", err) }
	start, err := guest.StartCommands(ctx, agentSock(f.sock))
	if err != nil {
		without(err)
	}
	if runtime.GOOS == "windows" {
		return runStartWindows(ctx, f, start, without, env)
	}
	argv := spec.LoginShell
	if len(f.argv) > 0 {
		argv = spec.LoginCommand(f.argv)
	}
	if strings.TrimSpace(start) != "" {
		shell, line := guest.AccountShell(), ""
		if len(f.argv) > 0 {
			line = spec.CommandLine(f.argv)
		}
		with, vars, err := guest.StartShell(shell, start, line)
		if err != nil {
			without(err)
		} else {
			if line != "" {
				fmt.Fprintln(env.Stdout, "$ "+spec.ShownLine(f.argv))
			}
			argv = with
			for _, kv := range append(vars, "SHELL="+shell) {
				k, v, _ := strings.Cut(kv, "=")
				os.Setenv(k, v)
			}
		}
	}
	return runProgram("shell", f.dir, argv, env)
}

// runStartWindows is runGuestShell where there's PowerShell: a shell runs the
// commands itself, and a program gets the environment they leave.
func runStartWindows(ctx context.Context, f launchOpts, start string, without func(error), env Env) int {
	shell := launchShell()
	argv := f.argv
	switch {
	case strings.TrimSpace(start) == "":
	case !guest.StartsIn(shell[0]):
		without(fmt.Errorf("they run in PowerShell, which isn't here"))
	case len(argv) == 0:
		with, _, err := guest.StartShell(shell[0], start, "")
		if err != nil {
			without(err)
			break
		}
		argv = with
	default:
		startEnvWindows(ctx, shell[0], f, start).warn(env)
	}
	if len(argv) == 0 {
		argv = shell
	} else if len(f.argv) > 0 {
		fmt.Fprintln(env.Stdout, "$ "+spec.ShownLine(f.argv))
	}
	return runProgram("shell", f.dir, argv, env)
}

// started is how the start commands went.
type started struct{ *guest.StartReport }

// warn says in the window what's wrong, if anything.
func (s started) warn(env Env) {
	if s.StartReport != nil && s.Problem != "" {
		fmt.Fprintln(env.Stderr, "agentyard: this agent's start commands:", s.Problem)
	}
}

// startEnvWindows makes the environment what the start commands leave,
// but for what's agentyard's own.
func startEnvWindows(ctx context.Context, shell string, f launchOpts, start string) started {
	self, err := os.Executable()
	if err != nil {
		return started{&guest.StartReport{Problem: err.Error()}}
	}
	base := os.Environ()
	le, err := guest.ReadStartEnv(ctx, shell, cmp.Or(f.dir, "."), self, base, start)
	if err != nil {
		return started{&guest.StartReport{Problem: err.Error()}}
	}
	setEnviron(base, le, append(f.keepAll(), "PSModulePath")) // PowerShell 7's own breaks Windows PowerShell
	return started{le.Start}
}

// setEnviron replaces the environment with le's (guest.Merge).
func setEnviron(base []string, le *guest.LoginEnv, keep []string) (changed int) {
	env, changed := guest.Merge(base, le, keep)
	os.Clearenv()
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		os.Setenv(k, v)
	}
	return changed
}

// keepAll are the variables that no shell may change.
func (o launchOpts) keepAll() []string {
	keep := append([]string{"TERM", "COLORTERM", "TERM_PROGRAM"}, o.keep...)
	for _, kv := range o.vars {
		k, _, _ := strings.Cut(kv, "=")
		keep = append(keep, k)
	}
	return keep
}

// agentSock is the agent's socket: sock, else where its hooks find it.
func agentSock(sock string) string {
	return cmp.Or(sock, os.Getenv(spec.HostSocketEnv), guest.DefaultSock)
}

// startCommands gets the agent's start commands for its harness: "" without
// any, or when they can't be had, which rep then says.
func startCommands(o launchOpts, rep *guest.LoginEnvReport) string {
	if !o.start {
		return ""
	}
	s, err := guest.StartCommands(context.Background(), agentSock(o.sock))
	if err != nil {
		rep.Start = &guest.StartReport{Problem: "agentyard's daemon didn't say what they are: " + err.Error()}
	}
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return s
}

// finds says whether the PATH has the program prog.
func finds(prog string) bool { _, err := exec.LookPath(prog); return err == nil }
