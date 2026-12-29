package guest

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent's start commands (its shell_start: setting) run at the start of
// each of its shells, in that shell itself: `source .venv/bin/activate`
// has to change what the shell then has. They come from the daemon over
// the agent's socket and go to the shell in a file, so they're on no
// command line, and nothing quotes them.

// StartTimeout is how long the start commands may take before a harness
// starts without them. In a tab nothing limits them: ctrl+c ends them.
var StartTimeout = 30 * time.Second

// fetchWithin is how long the daemon may take to say what they are.
const fetchWithin = 3 * time.Second

// StartCommands asks the daemon behind the agent's socket for its start
// commands ("" for none).
func StartCommands(ctx context.Context, sock string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchWithin)
	defer cancel()
	for {
		one, stop := context.WithTimeout(ctx, time.Second) // a sandbox's socket may take a moment
		s, err := fetchStart(one, sock)
		stop()
		if err == nil {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func fetchStart(ctx context.Context, sock string) (string, error) {
	c, err := dial(ctx, sock, wire.RoleShell, "")
	if err != nil {
		return "", err
	}
	defer c.close()
	raw, err := c.call(ctx, wire.MethodShellStart, struct{}{}, nil)
	if err != nil {
		return "", err
	}
	var r wire.ShellStartResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", err
	}
	return r.Commands, nil
}

// shellName is a shell's name: zsh, bash, powershell…
func shellName(shell string) string {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(filepath.ToSlash(shell))), ".exe")
}

// StartsIn says whether agentyard can run start commands in shell.
func StartsIn(shell string) bool {
	switch shellName(shell) {
	case "zsh", "bash", "fish", "sh", "dash", "ash", "ksh", "ksh93", "mksh", "pwsh", "powershell":
		return true
	}
	return false
}

// StartShell is the command line (and the variables to add) of an
// interactive login shell that reads the account's own startup files, runs
// the start commands and then line, a command in the shell's own words, or
// with none stays, at its prompt. The files it reads go to a new folder,
// which the shell removes before the first of the commands.
//
// Commands that end their shell (exit, or set -e and an error) get a plain
// one in its place, that says so; ctrl+c ends them all and leaves the
// prompt.
func StartShell(shell, start, line string) (argv, env []string, err error) {
	dir, err := os.MkdirTemp("", "agentyard-shell-")
	if err != nil {
		return nil, nil, err
	}
	if argv, env, err = startShell(dir, shell, start, line); err != nil {
		os.RemoveAll(dir)
	}
	return argv, env, err
}

func startShell(dir, shell, start, line string) (argv, env []string, err error) {
	name, file, rc := shellName(shell), filepath.Join(dir, "start-commands"), filepath.Join(dir, "rc")
	start = strings.ReplaceAll(start, "\r\n", "\n") + "\n"
	files := map[string]string{}
	switch name {
	case "pwsh", "powershell":
		files[file] = start
		argv = append([]string{shell, "-NoLogo"}, psStay...)
		argv = append(argv, psEncode(`$_ay = [IO.File]::ReadAllText(`+psQuote(file)+`); Remove-Item -Recurse -Force -LiteralPath `+psQuote(dir)+
			`; . ([scriptblock]::Create($_ay)); Remove-Variable _ay -ErrorAction Ignore`))
	default:
		// On the commands' first line, so their line numbers stay right. Every
		// one of these shells goes on reading a file it has open.
		files[file] = "command rm -rf -- " + shQuote(dir) + "; " + start
		source := ". " + shQuote(file) + "\n"
		again := shQuote(shell) + " -l"
		if line != "" {
			again += " -i -c " + shQuote(line)
			argv = []string{shell, "-l", "-i", "-c"}
		}
		switch name {
		case "fish": // exit in a file only ends the file there; an error in its syntax runs none of it
			source += "command rm -rf -- " + shQuote(dir) + "\n"
			if line != "" {
				argv = append(argv, source+line)
			} else {
				argv = []string{shell, "-l", "-i", "-C", source}
			}
		case "zsh":
			run := strings.NewReplacer("AGAIN", again, "SOURCE\n", source).Replace(zshStart)
			if line != "" {
				argv = append(argv, run+line)
				break
			}
			argv, env = []string{shell, "-l", "-i"}, []string{"ZDOTDIR=" + dir}
			if z, ok := os.LookupEnv("ZDOTDIR"); ok {
				env = append(env, zdotVar+"="+z)
			}
			files[filepath.Join(dir, ".zshenv")] = zshEnv
			files[filepath.Join(dir, ".zprofile")] = zshFile(".zprofile")
			files[filepath.Join(dir, ".zshrc")] = zshFile(".zshrc")
			files[filepath.Join(dir, ".zlogin")] = zshFile(".zlogin") + "_ay_own; unfunction _ay_own _ay_ours; unset _ay_dir _ay_dot _ay_has\n" + run
		case "bash":
			run := strings.NewReplacer("AGAIN", again, "SOURCE\n", source).Replace(bashStart)
			if line != "" {
				argv = append(argv, run+line)
				break
			}
			argv = []string{shell, "--rcfile", rc, "-i"}
			files[rc] = bashLogin + run
		case "sh", "dash", "ash", "ksh", "ksh93", "mksh":
			run := strings.NewReplacer("AGAIN", again, "SOURCE\n", source).Replace(shStart)
			if line != "" {
				argv = append(argv, run+line)
				break
			}
			argv, env = []string{shell, "-i"}, []string{"ENV=" + rc}
			if e, ok := os.LookupEnv("ENV"); ok {
				env = append(env, envVar+"="+e)
			}
			files[rc] = strings.ReplaceAll(shLogin, "DEFAULT", map[string]string{"ksh": "$HOME/.kshrc", "ksh93": "$HOME/.kshrc", "mksh": "$HOME/.mkshrc"}[name]) + run
		default:
			return nil, nil, fmt.Errorf("agentyard can't run start commands in %s (it can in zsh, bash, fish, sh and PowerShell)", name)
		}
	}
	for p, s := range files {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			return nil, nil, err
		}
	}
	return argv, env, nil
}

// The account's own ZDOTDIR and ENV, while the shell's points at
// StartShell's folder.
const (
	zdotVar = "AGENTYARD_ZDOTDIR"
	envVar  = "AGENTYARD_ENV"
)

const startEnded = `printf '%s\n' "agentyard: the start commands ended this shell, so here is one without them (they're in the agent's settings)" >&2`

// zsh reads its startup files from ZDOTDIR. Each of ours reads the
// account's own in its place, with the ZDOTDIR it would have there.
const zshEnv = `_ay_dir=$ZDOTDIR
_ay_ours() {
  _ay_has= _ay_dot=
  if (( ${+ZDOTDIR} )); then _ay_has=set _ay_dot=$ZDOTDIR; [[ ${(t)ZDOTDIR} == *export* ]] && _ay_has=export; fi
  unset ZDOTDIR; typeset -g ZDOTDIR=$_ay_dir
}
_ay_own() {
  unset ZDOTDIR
  case $_ay_has in set) typeset -g ZDOTDIR=$_ay_dot ;; export) typeset -gx ZDOTDIR=$_ay_dot ;; esac
  [[ ${HISTFILE-} == $_ay_dir/* ]] && HISTFILE=${ZDOTDIR:-$HOME}/${HISTFILE##*/}
  return 0
}
_ay_has= _ay_dot=
if (( ${+AGENTYARD_ZDOTDIR} )); then _ay_has=export _ay_dot=$AGENTYARD_ZDOTDIR; unset AGENTYARD_ZDOTDIR; fi
_ay_own
if [[ -r ${ZDOTDIR:-$HOME}/.zshenv ]]; then . ${ZDOTDIR:-$HOME}/.zshenv; fi
_ay_ours
`

func zshFile(name string) string {
	return "_ay_own\nif [[ -r ${ZDOTDIR:-$HOME}/" + name + " ]]; then . ${ZDOTDIR:-$HOME}/" + name + "; fi\n_ay_ours\n"
}

// The hook stays when ctrl+c ends the commands: it only acts inside them.
const zshStart = `_ay_ended() {
  [[ "${zsh_eval_context[*]}" == *file* ]] || return 0
  zshexit_functions=(); unsetopt errexit nounset
  ` + startEnded + `
  exec AGAIN
}
typeset -ga zshexit_functions; zshexit_functions+=(_ay_ended)
SOURCE
unsetopt errexit
zshexit_functions=(${zshexit_functions:#_ay_ended}); unfunction _ay_ended
`

// What a login bash reads. --rcfile is for one that isn't.
const bashLogin = `if [ -r /etc/profile ]; then . /etc/profile; fi
if [ -r ~/.bash_profile ]; then . ~/.bash_profile
elif [ -r ~/.bash_login ]; then . ~/.bash_login
elif [ -r ~/.profile ]; then . ~/.profile
fi
`

// _ay_done tidies up after them. When ctrl+c or an error ends them early,
// it runs at the first prompt instead. An EXIT trap of the account's own
// is back after it.
const bashStart = `_ay_trap=$(trap -p EXIT)
_ay_ended() {
  trap - EXIT; set +eu
  ` + startEnded + `
  exec AGAIN
}
_ay_done() {
  set +e
  case "$(trap -p EXIT)" in *_ay_ended*) trap - EXIT; eval "$_ay_trap" ;; esac
  PROMPT_COMMAND=${PROMPT_COMMAND/_ay_done$'\n'/}
  [ -n "${PROMPT_COMMAND[*]}" ] || unset PROMPT_COMMAND
  unset _ay_trap; unset -f _ay_ended _ay_done
}
trap _ay_ended EXIT
PROMPT_COMMAND=_ay_done$'\n'${PROMPT_COMMAND-}
SOURCE
_ay_done
`

const shLogin = `if [ -n "${AGENTYARD_ENV+x}" ]; then ENV=$AGENTYARD_ENV; export ENV; unset AGENTYARD_ENV; else unset ENV; fi
if [ -r /etc/profile ]; then . /etc/profile; fi
if [ -r ~/.profile ]; then . ~/.profile; fi
eval "_ay_env=\"${ENV:-DEFAULT}\""
if [ -n "$_ay_env" ] && [ -r "$_ay_env" ]; then . "$_ay_env"; fi
unset _ay_env
`

// A plain sh has no hook for its first prompt, but writing PS1 out can set
// a variable: after ctrl+c, or an error that ends the file, that says the
// commands are over, so an exit is the user's.
const shStart = `_ay_ended() {
  [ -z "${_ay_over+x}" ] || return 0
  trap - EXIT; set +eu
  ` + startEnded + `
  exec AGAIN
}
trap _ay_ended EXIT
PS1='${_ay_over=}'${PS1-}
SOURCE
set +e; trap - EXIT; unset -f _ay_ended
case ${PS1-} in *'${_ay_over=}'*) PS1=${PS1%%'${_ay_over=}'*}${PS1#*'${_ay_over=}'} ;; esac
`

// ReadStartEnv is ReadStartedEnv for PowerShell, on Windows, whose programs
// all have the account's environment: what is left to read is what the
// start commands make of it.
func ReadStartEnv(ctx context.Context, shell, dir, self string, base []string, start string) (*LoginEnv, error) {
	tmp, err := os.MkdirTemp("", "agentyard-start-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	file, dump := filepath.Join(tmp, "start-commands"), filepath.Join(tmp, "started.json")
	if err := os.WriteFile(file, []byte(start+"\n"), 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, StartTimeout)
	defer cancel()
	cmd := sys.CommandContext(ctx, shell, "-NoLogo", "-NonInteractive", "-OutputFormat", "Text", "-EncodedCommand", psEncode(psStartEnv(file)))
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, base...), envOutVar+"="+dump, "AGENTYARD_SELF="+self)
	logf, err := os.Create(startLog(tmp)) // a file, as in ReadStartedEnv
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd.Stdout, cmd.Stderr = logf, logf
	detach(cmd)
	began := time.Now()
	_ = cmd.Run() // the dump, or its absence, says how it went
	le := &LoginEnv{Shell: shellName(shell), Env: map[string]string{}}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			le.Env[k] = v
		}
	}
	le.Start = startReport(ctx, le, tmp, dump, time.Since(began))
	return le, nil
}

// psStartEnv runs the commands in file and then hands the environment
// back. The status is 1 for any error of PowerShell's own.
func psStartEnv(file string) string {
	return `$Error.Clear(); $global:LASTEXITCODE = 0
. ([scriptblock]::Create([IO.File]::ReadAllText(` + psQuote(file) + `)))
$env:` + statusVar + ` = $(if ($LASTEXITCODE) { $LASTEXITCODE } elseif ($Error.Count) { 1 } else { 0 })
& $env:AGENTYARD_SELF guest login-env-dump`
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// psStay is a PowerShell that stays after the script that follows.
var psStay = []string{"-NoExit", "-EncodedCommand"}

// psEncode is a script for PowerShell's -EncodedCommand: base64 of
// UTF-16LE, so nothing in it needs quoting for a command line.
func psEncode(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return base64.StdEncoding.EncodeToString(b)
}
