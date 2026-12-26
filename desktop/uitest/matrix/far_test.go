package matrix

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// far is another machine the test uses, reached by the ssh first on the
// PATH of the test's app and daemon (this test binary: sshStub). All that
// runs there has a throwaway folder for its home, so an agentyard the user
// has there, its daemon and its agents are out of reach.
type far struct {
	w     *world
	win   bool // a Windows machine: this computer, in a home of its own (winReach)
	set   sshSettings
	home  string                       // the folder there that's this computer's (~/.agentyard-<id>)
	back  *exec.Cmd                    // the way from there to the stand-in for the providers
	quiet func()                       // ends the measuring there
	seen  map[string]map[string]string // an agent's processes there, by PID: when each started
}

// sshSettings are in ssh.json beside the stand-in ssh.
type sshSettings struct {
	SSH    string            // the real one; "" runs the command on this computer
	Target string            // the only machine it goes to, by the test's name for it
	Host   string            // what the real ssh calls it
	There  string            // on a Windows machine, this test's program there, which takes the commands
	Config string            // the real ssh's config file; "" for the user's
	Agent  string            // the ssh agent's socket, for the real ssh alone
	Dir    string            // the home of all that runs there
	Env    map[string]string // more for it
	Memory string            // systemd's MemoryMax for all of it together; "" for none
	CPU    string            // and its CPUQuota
}

func (f *far) in(p ...string) string {
	return path.Join(append([]string{filepath.ToSlash(strings.ReplaceAll(f.set.Dir, `\`, "/"))}, p...)...)
}

// typed is a path there as its user types it.
func (f *far) typed(at string) string {
	if f.set.There != "" {
		return strings.ReplaceAll(at, "/", `\`)
	}
	return at
}

func (s sshSettings) confined() string {
	if s.There != "" {
		return s.confinedWin()
	}
	return confined(s.Dir)
}

// scpAsSSH is an scp command line as ssh's that writes the file there, and
// the file.
func scpAsSSH(s sshSettings, args []string) ([]string, string, error) {
	if len(args) < 3 || args[len(args)-3] != "--" {
		return nil, "", errors.New("not an scp command of agentyard's")
	}
	host, to, ok := strings.Cut(args[len(args)-1], ":")
	if !ok || !filepath.IsLocal(to) || strings.ContainsAny(to, `\:`) {
		return nil, "", errors.New("that isn't in the throwaway home")
	}
	var opts []string
	for _, a := range args[:len(args)-3] {
		if a == "-P" {
			a = "-p"
		}
		opts = append(opts, a)
	}
	at := quote(to)
	return append(append(opts, "-T", "--", host), inSh+b64("mkdir -p \"$(dirname "+at+")\" && cat > "+at)), args[len(args)-2], nil
}

// confined says why dir can't be the home over there, "" if it can.
func confined(dir string) string {
	switch {
	case !path.IsAbs(dir) || path.Clean(dir) != dir:
		return "it isn't a plain absolute path"
	case strings.ContainsAny(dir, "'\"\\$` \n"):
		return "it has characters a shell reads"
	case strings.Count(dir, "/") < 3:
		return "it's too near the root to be a throwaway folder"
	case strings.Contains(dir+"/", "/.agentyard/"), strings.Contains(dir, "/.agentyard-"):
		return "it's in an agentyard home"
	case !strings.Contains(path.Base(dir), "matrix"):
		return "its name doesn't say it's this test's (matrix)"
	}
	return ""
}

// slice is systemd's name for all that this test runs on another machine
// with limits, and nothing else there.
const slice = "agentyardmatrix.slice"

const farPath = "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

// script is what runs over there in place of command. It stops before
// anything else unless its home really is the throwaway one.
func (s sshSettings) script(command string) string {
	env := map[string]string{"HOME": s.Dir, "AGENTYARD_HOME": s.Dir + "/.agentyard", "SMOLVM_DATA_DIR": s.Dir + "/.smolvm", "XDG_CONFIG_HOME": s.Dir + "/.config",
		"XDG_DATA_HOME": s.Dir + "/.local/share", "XDG_STATE_HOME": s.Dir + "/.local/state", "XDG_CACHE_HOME": s.Dir + "/.cache", "XDG_RUNTIME_DIR": s.Dir + "/.run",
		"TMPDIR": s.Dir + "/.tmp", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/dev/null", "PATH": farPath, "SHELL": "/bin/sh"}
	maps.Copy(env, noContainers)
	maps.Copy(env, s.Env)
	var b strings.Builder
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	fmt.Fprintf(&b, "umask 077\nreal=$HOME\nexport MATRIX_REAL=$HOME\nD=%s\n", q(s.Dir))
	b.WriteString("[ \"$D\" != \"$real\" ] || { echo 'matrix: the throwaway home is the real one' >&2; exit 97; }\n")
	b.WriteString("mkdir -p \"$D/.run\" \"$D/.tmp\" || exit 97\nunset SSH_AUTH_SOCK REX_SERVER REX_BLOCK AGENTYARD_AGENT AGENTYARD_SOCK AGENTYARD_APP_DIR AGENTYARD_BIN AGENTYARD_E2E_ANSWER AGENTYARD_E2E_DESKTOP AGENTYARD_E2E_MEMORY MYGO_AUTOMATION\n")
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s=%s\n", k, q(env[k]))
	}
	b.WriteString("cd ~ && [ \"$(pwd -P)\" = \"$(cd \"$D\" && pwd -P)\" ] && [ \"$(pwd -P)\" != \"$(cd \"$real\" 2>/dev/null && pwd -P)\" ] || { echo \"matrix: home is $(pwd -P), not the throwaway one\" >&2; exit 97; }\n")
	fmt.Fprintf(&b, "exec /bin/sh -c %s\n", q(command))
	return b.String()
}

// line is script for the far side's login shell, whichever that is: no
// character in it means anything to sh, zsh or fish but what's plain.
func (s sshSettings) line(command string) string {
	if s.There != "" {
		return s.thereLine(command)
	}
	code := func(x string) string {
		return `/bin/sh -c 'eval "$(echo ` + base64.StdEncoding.EncodeToString([]byte(x)) + ` | base64 -d)"'`
	}
	inner := code(s.script(command))
	if s.Memory == "" && s.CPU == "" {
		return inner
	}
	// One slice for all of the test, so that its limits are for everything
	// together. This part still has the account's own session.
	props := "MemorySwapMax=0"
	if s.Memory != "" {
		props += " MemoryMax=" + s.Memory
	}
	if s.CPU != "" {
		props += " CPUQuota=" + s.CPU
	}
	return code("export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}\n" +
		"systemd-run --user --scope -q --slice=" + slice + " -- true && systemctl --user set-property --runtime " + slice + " " + props + " || { echo 'matrix: no limits can be set here' >&2; exit 98; }\n" +
		// As in a login: one process that runs out of memory doesn't end the rest.
		"exec systemd-run --user --scope --collect -q -p OOMPolicy=continue --slice=" + slice + " -- " + inner + "\n")
}

// parse reads an ssh command line as agentyard writes them.
func parseSSH(args []string) (opts []string, target, command string, forwards []string, noCommand bool, err error) {
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") {
			break
		}
		opts = append(opts, a)
		if a == "-N" {
			noCommand = true
		}
		if len(a) == 2 && strings.Contains("bcDEeFIiJLlmOopQRSWw", a[1:]) {
			if i++; i == len(args) {
				return nil, "", "", nil, false, errors.New(a + " needs a value")
			}
			switch a {
			case "-L":
				forwards = append(forwards, args[i])
			case "-R", "-D", "-W", "-J", "-w", "-S":
				return nil, "", "", nil, false, errors.New(a + " isn't something this test's ssh does")
			}
			opts = append(opts, args[i])
		} else if len(a) > 2 && a != "-o" && !strings.HasPrefix(a, "-o") && !strings.HasPrefix(a, "-v") {
			return nil, "", "", nil, false, errors.New(a + " isn't an option this test's ssh knows")
		}
	}
	if i >= len(args) {
		return nil, "", "", nil, false, errors.New("no machine named")
	}
	target = args[i]
	return opts, target, strings.Join(args[i+1:], " "), forwards, noCommand, nil
}

// with is options for the real ssh.
func (s sshSettings) with(opts []string) []string {
	if s.Config == "" {
		return opts
	}
	return append([]string{"-F", s.Config}, opts...)
}

// inside says that a forward's far end is in the throwaway home or a port
// of that machine's own loopback.
func (s sshSettings) inside(forward string) bool {
	if _, to, ok := strings.Cut(forward, ":/"); ok {
		p := "/" + to
		return path.Clean(p) == p && strings.HasPrefix(p, s.Dir+"/")
	}
	f := strings.Split(forward, ":")
	return len(f) >= 3 && (f[len(f)-2] == "127.0.0.1" || f[len(f)-2] == "localhost")
}

// sshStub is ssh for the test's app and daemon.
func sshStub(args []string) int {
	no := func(err error) int { fmt.Fprintln(os.Stderr, "matrix ssh:", err); return 255 }
	self, err := os.Executable()
	if len(os.Args[0]) > 0 && filepath.IsAbs(os.Args[0]) {
		self = os.Args[0]
	} else if p, lerr := exec.LookPath(os.Args[0]); lerr == nil {
		self, err = p, nil // the link, not what it's a link to
	}
	if err != nil {
		return no(err)
	}
	if isWindows && len(args) == 1 && args[0] == "setup" {
		if err := setThere(self); err != nil {
			return no(err)
		}
		return 0
	}
	var s sshSettings
	b, err := os.ReadFile(filepath.Join(filepath.Dir(self), "ssh.json"))
	if err != nil {
		return no(errors.New("no machine is set up for this test"))
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return no(err)
	}
	if scp := strings.TrimSuffix(filepath.Base(self), ".exe") == "scp"; isWindows && s.SSH == "" && s.Target != "" && args[0] != "-V" {
		return winFar(s, filepath.Dir(self), scp, args)
	}
	if len(args) == 1 && args[0] == "-V" {
		fmt.Fprintln(os.Stderr, "OpenSSH_9.9 (the test's)")
		return 0
	}
	scp := filepath.Base(self) == "scp"
	if scp && s.There == "" {
		return no(errors.New("scp isn't in this test"))
	}
	if why := s.confined(); why != "" {
		return no(fmt.Errorf("%s can't be the home there: %s", s.Dir, why))
	}
	file := os.Stdin
	if scp { // … -- file far:path, which goes as a command's input
		var to string
		if args, to, err = scpAsSSH(s, args); err != nil {
			return no(err)
		}
		if file, err = os.Open(to); err != nil {
			return no(err)
		}
		defer file.Close()
	}
	opts, target, command, forwards, noCommand, err := parseSSH(args)
	if err != nil {
		return no(err)
	}
	if _, host, ok := strings.Cut(target, "@"); target != s.Target && !(ok && host == s.Target) {
		return no(fmt.Errorf("%s isn't the machine of this test", target))
	}
	for _, f := range forwards {
		if !s.inside(f) {
			return no(fmt.Errorf("the tunnel %s leaves the throwaway home", f))
		}
	}
	if command == "" && !noCommand {
		return no(errors.New("a login there would be in the real home"))
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(self), cutFile)); err == nil && os.Getenv(cutFile) == "" {
		fmt.Fprintf(os.Stderr, "ssh: connect to host %s port 22: Network is unreachable\n", target)
		return 255
	}
	var cmd *exec.Cmd
	switch {
	case s.SSH == "" && noCommand:
		return no(tunnel(forwards))
	case s.SSH == "":
		cmd = exec.Command("/bin/sh", "-c", s.line(command))
	case noCommand:
		cmd = exec.Command(s.SSH, append(s.with(opts), "--", s.Host)...)
	default:
		cmd = exec.Command(s.SSH, append(s.with(opts), "--", s.Host, s.line(command))...)
	}
	if s.Agent != "" {
		cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+s.Agent)
	}
	// As ssh itself: with a child, whoever kills this one leaves that running.
	if scp { // whose input is a file
	} else if err := become(cmd); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return no(err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = file, os.Stdout, os.Stderr
	if isWindows { // through this one: ssh ends when whoever started it kills this
		cmd.Stdin, cmd.Stdout, cmd.Stderr = struct{ io.Reader }{os.Stdin}, struct{ io.Writer }{os.Stdout}, struct{ io.Writer }{os.Stderr}
		cmd.WaitDelay = time.Second // its input may stay open
	}
	if err := cmd.Start(); err != nil {
		return no(err)
	}
	stop := make(chan os.Signal, 4)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		for g := range stop {
			_ = cmd.Process.Signal(g)
		}
	}()
	if err := cmd.Wait(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if e, ok := errors.AsType[*exec.ExitError](err); ok && e.ExitCode() >= 0 {
			return e.ExitCode()
		}
		return 255
	}
	return 0
}

// tunnel is -N -L on this computer.
func tunnel(forwards []string) error {
	bad := make(chan error)
	for _, f := range forwards {
		var from, to string
		if a, b, ok := strings.Cut(f, ":/"); ok {
			from, to = a, "/"+b
		} else {
			p := strings.Split(f, ":")
			from, to = strings.Join(p[:len(p)-2], ":"), strings.Join(p[len(p)-2:], ":")
		}
		kind := func(a string) string {
			if strings.HasPrefix(a, "/") {
				return "unix"
			}
			return "tcp"
		}
		if kind(from) == "tcp" && !strings.Contains(from, ":") {
			from = "127.0.0.1:" + from
		}
		ln, err := net.Listen(kind(from), from)
		if err != nil {
			return err
		}
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					bad <- err
					return
				}
				go func() {
					defer c.Close()
					up, err := net.Dial(kind(to), to)
					if err != nil {
						return
					}
					defer up.Close()
					go func() { _, _ = io.Copy(up, c); up.Close() }()
					_, _ = io.Copy(c, up)
				}()
			}
		}()
	}
	return <-bad
}

// cutFile, beside the stand-in ssh, is a network that's down: it connects
// to nothing, but for the test itself, which has the variable of that name.
const cutFile = "ssh.cut"

// cut takes the network away: new connections fail, and the app's and the
// daemon's are ended or, with hang, left with nothing passing. It returns how
// many there were. The test's own stay.
func (f *far) cut(hang bool) int {
	w := f.w
	w.put(w.in("b", cutFile), "")
	g := os.Kill
	if hang {
		g = stopSignal
	}
	all, err := procs()
	if err != nil {
		w.t.Fatal(err)
	}
	// By its own daemon's pid: another run of these tests may use the same build.
	pid, _ := os.ReadFile(w.in("m", "agentyardd.pid"))
	daemon, _ := strconv.Atoi(strings.TrimSpace(string(pid)))
	theirs := map[int]bool{w.cmd.Process.Pid: true, daemon: daemon > 0}
	n := 0
	for _, p := range all {
		if theirs[p.Parent] && (strings.Contains(p.Command, " BatchMode=yes") || f.set.SSH == "" && (strings.Contains(p.Command, "base64 -d") || strings.Contains(p.Command, f.set.Dir+"/"+f.home+"/bin/"))) {
			if x, err := os.FindProcess(p.PID); err == nil && x.Signal(g) == nil {
				n++
			}
		}
	}
	return n
}

// mend gives it back. What hung stays so: a connection that lost its other
// end doesn't come back.
func (f *far) mend() { _ = os.Remove(f.w.in("b", cutFile)) }
