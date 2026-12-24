package spec

import "strings"

// loginScript is how a tab gets the account's login shell, in a sandbox
// or on a Mac or Linux host: /bin/sh -c loginScript name [line [shown]].
// The shell is the account's own, looked up where the tab runs (its
// passwd entry, or on macOS its directory record; else $SHELL, else
// /bin/sh), not the one the Rex server or the daemon has. With no line it
// becomes that shell, as an interactive login shell. With one it prints
// shown first ("$ npm run dev"), so whoever looks at the tab sees what
// runs there, then runs line in that shell as a login and interactive one
// (-l -i -c): a terminal's shell reads the interactive startup files too
// (~/.zshrc, ~/.bashrc, config.fish), and that is where nvm, pyenv, conda
// and the like set up the PATH. A shell that doesn't take sh's flags (nu,
// elvish, pwsh) runs the line in a login /bin/sh instead.
const loginScript = `u=$(id -un); s=$(getent passwd "$u" 2>/dev/null | cut -d: -f7); ` +
	`[ -n "$s" ] || s=$(awk -F: -v u="$u" '$1 == u { print $7; exit }' /etc/passwd 2>/dev/null); ` +
	`[ -n "$s" ] || s=$(dscl . -read "/Users/$u" UserShell 2>/dev/null | sed -n 's/^UserShell: *//p'); ` +
	`case ${s##*/} in nologin|false) s= ;; esac; [ -n "$s" ] && [ -x "$s" ] || s=${SHELL:-/bin/sh}; export SHELL="$s"; ` +
	`case ${s##*/} in sh|bash|zsh|dash|ksh|ksh93|mksh|oksh|ash|yash|fish) l=-l ;; *) l= ;; esac; ` +
	`[ $# -gt 0 ] || exec "$s" $l; printf '$ %s\n' "${2:-$1}"; [ -n "$l" ] && exec "$s" -l -i -c "$1"; exec /bin/sh -l -c "$1"`

// LoginShell is a sandbox's (or a Mac or Linux host's) login shell for a
// tab with no command: the account's own shell, an interactive login one
// (loginScript).
var LoginShell = []string{"/bin/sh", "-c", loginScript, "agentyard-shell"}

// LoginCommand is how a tab runs argv that a person or an agent gave, in
// a sandbox or on a Mac or Linux host: printed (ShownLine), then run in
// the account's login shell (CommandLine, loginScript), so it gets the
// environment a terminal there would. nil for none: a login shell.
func LoginCommand(argv []string) []string {
	if len(argv) == 0 {
		return nil
	}
	return []string{"/bin/sh", "-c", loginScript, "agentyard-run", CommandLine(argv), ShownLine(argv)}
}

// CommandLine is argv as one line for a login shell's -c: plain words
// stay bare, the rest are single quoted. A quote or a backslash inside
// ends the quotes, comes as \' or \\, and the quotes go on: that means
// the same to every POSIX shell and to fish (inside fish's single quotes
// a doubled backslash is one, so none is left there).
func CommandLine(argv []string) string { return joinLine(argv, true) }

// ShownLine is argv as the line a tab prints before it runs it: as
// CommandLine, but with backslashes left as they are, as one would type
// it in sh.
func ShownLine(argv []string) string { return joinLine(argv, false) }

func joinLine(argv []string, fish bool) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = lineQuote(a, i == 0, fish)
	}
	return strings.Join(out, " ")
}

// lineSafe are the characters a word may have and stay bare: none that a
// POSIX shell, zsh or fish expands or splits on (fish's % and zsh's ~ and
// leading = aside, which are left out or quoted).
const lineSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@+=:,./-"

func lineQuote(s string, first, fish bool) string {
	bare := s != "" && strings.Trim(s, lineSafe) == "" && s[0] != '='
	if bare && first && strings.Contains(s, "=") {
		bare = false // a first word with = is an assignment, not the program
	}
	if bare {
		return s
	}
	var b strings.Builder
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'':
			b.WriteString(`'\''`)
		case c == '\\' && fish:
			b.WriteString(`'\\'`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// HostTab is how a tab on this machine runs argv that a person or an agent
// gave, in dir ("" where the tab starts: Rex's --cwd). On a Mac or Linux it
// runs in the account's login shell after printing it (LoginCommand). On
// Windows there's no login shell: every program gets the account's
// environment, so argv runs as it is, through agentyard guest launch,
// which prints it first. No argv: a shell there (HostExec), or with no
// dir, nil, Rex's own.
func HostTab(dir string, argv []string) []string {
	switch {
	case len(argv) == 0 && dir == "":
		return nil
	case len(argv) == 0:
		return HostExec(dir, nil)
	case hostOS == "windows":
		return guestLaunchEcho(HostLauncher, dir, ShownLine(argv), argv)
	case dir == "":
		return LoginCommand(argv)
	}
	return HostExec(dir, LoginCommand(argv))
}
