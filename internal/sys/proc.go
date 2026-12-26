// Programs: Command and CommandContext start the programs agentyard runs.
// Every child process goes through them (TestSpawnsGoThroughProc), so one
// rule decides whether it may open a window on the desktop.
//
// The rule, on Windows: a child is started with CREATE_NO_WINDOW when this
// process has no console of its own. That is the app (a GUI-subsystem
// binary) and any process started without one: Windows would give each
// console program it starts (rex, smolvm, git, ssh, PowerShell, an
// installer) a new console window of its own, on the desktop, for as long
// as it runs. CREATE_NO_WINDOW gives the child a console with no window
// instead, which its own children then share, so they show none either.
//
// A process that has a console (a terminal, Rex's ConPTY, or the hidden
// console the daemon is started with) passes it down as Windows always
// does: the child shares it and nothing new shows. This is what keeps
// interactive children working: `agentyard attach` running ssh -t, or
// `agentyard guest launch` running the harness in its Rex pane, hand the
// child their own console, and a child given CREATE_NO_WINDOW would be cut
// off from it. A process with no console can have no console to hand on,
// so the rule never hides a child from a terminal a person is looking at.
//
// A command whose SysProcAttr already asks for a console of its own
// (CREATE_NEW_CONSOLE, DETACHED_PROCESS or CREATE_NO_WINDOW) keeps it.
// Elsewhere they change nothing.
//
// PowerShell's -WindowStyle Hidden is no substitute: it hides the console
// window PowerShell is attached to after it has shown, and when PowerShell
// shares a person's terminal, that is the terminal. agentyard never passes
// it.

package sys

import (
	"context"
	"os/exec"
)

// Command is exec.Command, by the rule.
func Command(name string, arg ...string) *exec.Cmd {
	return Hide(exec.Command(name, arg...))
}

// CommandContext is exec.CommandContext, by the rule.
func CommandContext(ctx context.Context, name string, arg ...string) *exec.Cmd {
	return Hide(exec.CommandContext(ctx, name, arg...))
}

// Hide applies the rule to cmd (made elsewhere: a test's, or one a library
// built), before it starts. It returns cmd.
func Hide(cmd *exec.Cmd) *exec.Cmd {
	hide(cmd)
	return cmd
}

// Windows' process creation flags the rule reads and sets (the values of
// golang.org/x/sys/windows', here so the rule is tested on every OS).
const (
	createNoWindow   = 0x08000000
	detachedProcess  = 0x00000008
	createNewConsole = 0x00000010
)

// creationFlags is the rule: flags as a child of a process that has a
// console (hasConsole) or not should start with.
func creationFlags(hasConsole bool, flags uint32) uint32 {
	if hasConsole || flags&(createNoWindow|detachedProcess|createNewConsole) != 0 {
		return flags
	}
	return flags | createNoWindow
}
