package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/sshexec"
)

// Steps of agentyard host add, after setup's own (which the remote runs).
const (
	stepSSH    = "ssh"
	stepCopy   = "copy"
	stepMesh   = "mesh"
	stepDaemon = "daemon"
)

// remoteBin is where host add puts agentyard on the other machine: the
// user's own agentyard home, like VS Code Remote's server, never a system
// path.
const remoteBin = "~/.agentyard/bin/agentyard"

// scpRun copies a file here to dst (host:path) with scp's args (tests
// replace it).
var scpRun = func(ctx context.Context, args []string, src, dst string) error {
	cmd := sshexec.SCP(ctx, append(append([]string{}, args...), "--", src, dst)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := sshexec.Run(cmd); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%w: %s", err, lastLine(msg))
		}
		return err
	}
	return nil
}

// scpArgs are ssh's arguments as scp takes them: no -T, and a port is -P.
func scpArgs(ssh []string) []string {
	var out []string
	for i := 0; i < len(ssh); i++ {
		switch ssh[i] {
		case "-T":
		case "-p":
			out = append(out, "-P")
		default:
			out = append(out, ssh[i])
		}
	}
	return append(out, "-q")
}

// sshRun runs ssh with args, stdin and stdout (tests replace it).
var sshRun = func(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	cmd := sshexec.Command(ctx, args...)
	var stderr said
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	if err := sshexec.Run(cmd); err != nil {
		if strings.Contains(string(stderr), "REMOTE HOST IDENTIFICATION HAS CHANGED") {
			return errHostKeyChanged
		}
		if msg := oneLineOf(lastLine(string(stderr))); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

var errHostKeyChanged = errors.New("its host key isn't the one your known_hosts has: the machine was reinstalled, or something else answers in its place")

// said is the end of what a command writes, however much that is.
type said []byte

func (b *said) Write(p []byte) (int, error) {
	const most = 16 << 10
	*b = append(*b, p[max(0, len(p)-most):]...)
	*b = (*b)[max(0, len(*b)-most):]
	return len(p), nil
}

// answer is what a command on the other machine answers: over is called
// when that's more than any answer is.
type answer struct {
	b    []byte
	over func()
}

func (a *answer) Write(p []byte) (int, error) {
	if len(a.b)+len(p) > 1<<20 {
		a.over()
	} else {
		a.b = append(a.b, p...)
	}
	return len(p), nil
}

// oneLineOf is what another machine said, to show: a line of it, without
// what would drive a terminal.
func oneLineOf(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// hostStopped is a setup stopped midway, for people.
type hostStopped struct{ err error }

func (hostStopped) Error() string   { return "stopped" }
func (e hostStopped) Unwrap() error { return e.err }

// noAnswer is why a command was given up: asking another way is no use.
type noAnswer string

func (e noAnswer) Error() string { return string(e) }

// answerTimeout is how long a short command on the other machine may take.
var answerTimeout = 2 * time.Minute

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// runHost is `agentyard host add <name> <ssh-target>`.
func runHost(ctx context.Context, args []string, env Env) error {
	if len(args) == 2 && args[0] == "allow" {
		// What host add runs on the other machine: accept links from the
		// machine that set it up (hosts.<name>: {} there).
		if err := config.SetHost(config.MeshFile(env.dir()), env.UserHome, config.Host{Name: args[1]}); err != nil {
			return err
		}
		fmt.Fprintf(env.Stdout, "%s may link to this machine now\n", args[1])
		return nil
	}
	if len(args) > 0 && args[0] == "forward" {
		return runHostForward(env, args[1:])
	}
	if len(args) == 0 || args[0] != "add" {
		return usagef("usage: agentyard host add <name> <ssh-target> [--ssh-arg ARG]… [--forward-login yes|no], or agentyard host forward <name> on|off")
	}
	fs := newFlagSet("host add", "host add <name> <ssh-target> [--ssh-arg ARG]…", env)
	var pf progressFlags
	pf.register(fs)
	var sshArgs stringList
	fs.Var(&sshArgs, "ssh-arg", "an extra ssh argument, such as -i ~/.ssh/devbox (repeatable); your ~/.ssh/config applies anyway")
	forward := fs.String("forward-login", "", "yes: agents there use this machine's logins and API keys for the harnesses it has none of its own of (Claude, Codex, Copilot, …), never a refresh token; no: they don't. Unset: asked for a new host")
	pos, err := parseFlags(fs, args[1:])
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 {
		return usagef("usage: agentyard host add <name> <ssh-target> (for example: agentyard host add devbox me@devbox.example.com)")
	}
	r, err := pf.renderer(env, []string{pos[0]}, false)
	if err != nil {
		return err
	}
	rep := progress.NewReporter(progress.SinkFunc(r.Event), pos[0], progress.OpSetup, nil)
	switch *forward {
	case "", "yes", "no":
	default:
		return usagef("--forward-login is yes or no")
	}
	req := hostAddRequest{Name: pos[0], Target: pos[1], SSHArgs: sshArgs}
	req.Forward = func(res hostAddResult) bool {
		switch {
		case *forward != "":
			return *forward == "yes"
		case res.Forward:
			return true // on already: this updates the host
		case res.Known || !env.IsTTY || pf.json || env.Stdin == nil:
			return false
		}
		fmt.Fprintf(env.Stdout, "\nAgents on %s can use this machine's logins (%s) where it has none of its own,\n"+
			"so you needn't sign in there. %s keeps a copy of the access token or key while an agent there uses it, which\n"+
			"anyone with root there could read; never a refresh token.\n"+
			"Use this machine's logins on %s? [Y/n] ", res.Name, strings.Join(harness.Shorts(), ", "), res.Name, res.Name)
		line, _ := bufio.NewReader(env.Stdin).ReadString('\n')
		a := strings.ToLower(strings.TrimSpace(line))
		return a == "" || a == "y" || a == "yes"
	}
	res, err := addHost(ctx, env, req, rep)
	if err != nil {
		return err
	}
	if !pf.json && !pf.quiet {
		fmt.Fprintf(env.Stdout, "\n%s is in %s. Add a project there with agentyard add, or in mesh.yaml with host: %s.\n", res.Name, config.AbbrevPath(config.MeshFile(env.dir()), env.UserHome), res.Name)
		if res.Manifest.Sandbox == setup.SandboxNone {
			fmt.Fprintf(env.Stdout, "Agents there run without isolation (%s).\n", res.Manifest.SandboxWhy)
			if u := res.Manifest.AdminStep(); u != nil {
				fmt.Fprintf(env.Stdout, "For %s, an admin there runs once:\n\n    %s\n\nthen %s.\n", u.Gives, u.Command, u.Then)
			}
		}
		switch {
		case res.Forward:
			fmt.Fprintf(env.Stdout, "Agents there use this machine's logins where %s has none of its own (agentyard host forward %s off stops it).\n", res.Name, res.Name)
		case res.ClaudeLogin:
		case res.Manifest.Sandbox == setup.SandboxNone:
			fmt.Fprintf(env.Stdout, "There's no Claude login on %s yet: an agent there asks you to log in once in its window (or let agents there use this machine's logins: agentyard host forward %s on).\n", res.Name, res.Name)
		default:
			fmt.Fprintf(env.Stdout, "There's no Claude login on %s yet, and its sandboxed agents need one: log in with %s once there, give the agent an api_key, or let agents there use this machine's logins: agentyard host forward %s on.\n", res.Name, loginHarness().Info().Binary, res.Name)
		}
	}
	return nil
}

type hostAddRequest struct {
	Name, Target string
	SSHArgs      []string
	// Forward decides, once the login check ran, whether this machine
	// forwards its logins to the host (hosts.<name>.forward_login).
	// The result's Forward is what it is now. nil: it stays so.
	Forward func(hostAddResult) bool
}

// hostAddResult is what host add found on the other machine.
type hostAddResult struct {
	Name        string
	OS, Arch    string // GOOS and GOARCH
	Manifest    setup.Manifest
	ClaudeLogin bool // ~/.claude/.credentials.json exists there
	Forward     bool // forward_login was set
	Known       bool // it was in mesh.yaml already: this updates it
}

// addHost sets up another machine for agentyard over ssh, as its user and
// never as root: it copies this agentyard (the build for that machine's
// OS and CPU) into ~/.agentyard/bin there, runs agentyard setup there, and
// adds the host to mesh.yaml. Running it again updates the binary.
func addHost(ctx context.Context, env Env, req hostAddRequest, rep *progress.Reporter) (hostAddResult, error) {
	res := hostAddResult{Name: req.Name}
	if err := config.ValidName(req.Name); err != nil {
		return res, err
	}
	// What the daemon will dial (hosts.<name>.url) has to be what's set up.
	dials, err := link.SSHArgs(config.Host{Name: req.Name, URL: "ssh://" + req.Target})
	if user, host, ok := strings.Cut(req.Target, "@"); err != nil || len(dials) < 2 || dials[len(dials)-2] != req.Target ||
		strings.HasPrefix(req.Target, "-") || ok && (user == "" || strings.HasPrefix(host, "-")) || strings.ContainsAny(req.Target, " \t'\"`$;&|<>(){}*?!\\#") {
		return res, fmt.Errorf("%q isn't an ssh target: write user@host, or a Host alias from ~/.ssh/config", req.Target)
	}
	// Said before anything is changed over there, not after.
	switch m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return res, err
	case m.Project(req.Name) != nil || m.Orchestrator(req.Name) != nil:
		return res, fmt.Errorf("%s is already an agent's name; give the host another", req.Name)
	case req.Name == config.LocalHost:
		return res, fmt.Errorf("%q is reserved for this machine", req.Name)
	case m.Host(req.Name) != nil && strings.TrimPrefix(m.Host(req.Name).URL, "ssh://") != req.Target:
		at := "it links to this one by itself"
		if u := m.Host(req.Name).URL; u != "" {
			at = "at " + strings.TrimPrefix(u, "ssh://")
		}
		return res, fmt.Errorf("%s is another machine here already (%s): give this one another name, or, if %s has moved, set url: ssh://%s in hosts.%s in %s and run this again", req.Name, at, req.Name, req.Target, req.Name, config.AbbrevPath(config.MeshFile(env.dir()), env.UserHome))
	}
	base := append([]string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"}, req.SSHArgs...)
	started := ctx
	runIn := func(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
		err := sshRun(ctx, append(append([]string{}, base...), "--", req.Target, cmd), stdin, stdout)
		if started.Err() != nil {
			return hostStopped{started.Err()}
		}
		return err
	}
	run := func(cmd string, stdin io.Reader, stdout io.Writer) error { return runIn(ctx, cmd, stdin, stdout) }
	out := func(cmd string) (string, error) {
		ctx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		defer time.AfterFunc(answerTimeout, func() { stop(noAnswer("it didn't answer in " + progress.Short(answerTimeout))) }).Stop()
		b := answer{over: func() { stop(noAnswer("it answered with far more than was asked")) }}
		err := runIn(ctx, cmd, nil, &b)
		if why := context.Cause(ctx); why != nil && started.Err() == nil {
			return "", why
		}
		return strings.TrimSpace(string(b.b)), err
	}

	// 1. Reach it, and learn its OS and CPU (uname, else Windows').
	rep.Start(stepSSH, "connecting to "+req.Target+" over ssh", nil)
	var rem remoteOS = unixRemote{}
	uname, err := out("uname -sm")
	goos, arch, ok := platformOf(uname)
	var none noAnswer
	if !ok && !errors.Is(err, errHostKeyChanged) && !errors.As(err, &none) {
		if w, werr := out(probeWindows); werr == nil {
			if a, home, isWin := windowsOf(w); isWin {
				goos, arch, ok, err = "windows", a, true, nil
				rem = winRemote{home: home, arch: a}
			}
		}
	}
	if goos == "darwin" {
		rem = unixRemote{mac: arch}
	}
	if err != nil && !ok {
		hint := "ssh " + req.Target + " must work without a password prompt (a key or your ssh agent); ~/.ssh/config applies"
		if errors.As(err, &none) {
			hint = "ssh " + req.Target + " uname -sm in a terminal shows what it answers"
		} else if errors.Is(err, errHostKeyChanged) {
			hint = "find out why before you go on; ssh " + req.Target + " in a terminal says which line of known_hosts is meant"
		} else if strings.Contains(err.Error(), "Host key verification failed") {
			hint = "ssh " + req.Target + " once in a terminal, and confirm its host key there"
		}
		rep.Fail(stepSSH, "", err, hint, nil)
		return res, fmt.Errorf("ssh %s: %w", req.Target, err)
	}
	if !ok {
		uname = or(oneLineOf(uname), "something unnamed")
		rep.Fail(stepSSH, "", fmt.Errorf("%s runs %s, which agentyard doesn't support yet", req.Target, uname), "", nil)
		return res, fmt.Errorf("%s runs %s, which agentyard doesn't support yet (Linux, macOS and Windows on arm64 or x86_64)", req.Target, uname)
	}
	res.OS, res.Arch = goos, arch
	rep.OK(stepSSH, "reached "+req.Target+": "+platformName(goos, arch), map[string]any{"os": goos, "arch": arch})

	// 2. This agentyard, built for it, into ~/.agentyard/bin there (and on
	// Windows, the Linux build its agents' VMs run, beside it).
	rep.Start(stepCopy, "copying agentyard to "+rem.bin()+" on "+req.Name, nil)
	var copies [][2]string
	bin, err := binaryFor(env.Exe, goos, arch)
	if err == nil {
		copies = append(copies, [2]string{bin, rem.bin()})
	} else if v, _ := out(rem.agentyard("version")); !lineIs(v, "agentyard "+Version) {
		// Unless the user put this version there, as the error says to.
		rep.Fail(stepCopy, "", err, "", nil)
		return res, err
	}
	if g := rem.guest(); g != "" {
		gb, err := binaryFor(env.Exe, "linux", arch)
		if err != nil {
			rep.Fail(stepCopy, "", err, "", nil)
			return res, err
		}
		copies = append(copies, [2]string{gb, g})
	}
	var copied []string
	for _, c := range copies {
		data, err := os.ReadFile(c[0])
		if err != nil {
			return res, err
		}
		sum := sha256.Sum256(data)
		want := hex.EncodeToString(sum[:])
		if have, _ := out(rem.sum(c[1])); lineWith(have, want) {
			continue
		}
		var got said
		var stdin io.Reader = bytes.NewReader(data)
		if up := rem.upload(c[1]); up != "" {
			stdin = nil
			err := run(rem.mkdir(c[1]), nil, io.Discard)
			if err == nil {
				err = scpRun(ctx, scpArgs(base), c[0], req.Target+":"+up)
			}
			if err != nil {
				rep.Fail(stepCopy, "", err, "", nil)
				return res, fmt.Errorf("copying agentyard to %s: %w", req.Name, err)
			}
		}
		if err := run(rem.write(c[1], want), stdin, &got); err != nil {
			rep.Fail(stepCopy, "", err, "", nil)
			return res, fmt.Errorf("copying agentyard to %s: %w", req.Name, err)
		}
		if !lineWith(string(got), want) {
			err := fmt.Errorf("the copy on %s doesn't match (sha256 %q, want %s)", req.Name, oneLineOf(lastLine(string(got))), want[:12])
			rep.Fail(stepCopy, "", err, "", nil)
			return res, err
		}
		copied = append(copied, fmt.Sprintf("%s (%d MB)", c[1], len(data)>>20))
	}
	if len(copied) == 0 {
		rep.OK(stepCopy, "agentyard on "+req.Name+" is already this build", nil)
	} else {
		rep.OK(stepCopy, "copied agentyard to "+strings.Join(copied, " and ")+" on "+req.Name+"; checksums match", nil)
	}

	// 3. agentyard setup there, as its user: its steps show here.
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- run(rem.agentyard("setup", "--json"), nil, pw); pw.Close() }()
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e progress.Event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Step == "" {
			continue
		}
		e.Agent = req.Name
		rep.Relay(e)
	}
	io.Copy(io.Discard, pr)
	if err := <-done; err != nil {
		return res, fmt.Errorf("agentyard setup on %s: %w", req.Name, err)
	}
	manifest, err := out(rem.cat("runtime/manifest.json"))
	if err != nil || json.Unmarshal([]byte(manifest[max(0, strings.IndexByte(manifest, '{')):]), &res.Manifest) != nil {
		return res, fmt.Errorf("agentyard setup on %s left no manifest (%v)", req.Name, err)
	}
	_, err = out(rem.exists(loginHarness().UI().LoginFile))
	res.ClaudeLogin = err == nil

	// An update: a daemon there still runs the build before it, which knows
	// nothing of what this one asks of it. Its agents keep running.
	rep.Start(stepDaemon, "checking the daemon on "+req.Name, nil)
	if told, err := out(rem.agentyard("daemon", "restart", "--if-older")); err != nil {
		rep.Warn(stepDaemon, "couldn't restart the daemon on "+req.Name+": "+err.Error()+" (ssh "+req.Target+" '"+rem.agentyard("daemon", "restart")+"' does it)", nil)
	} else {
		rep.OK(stepDaemon, req.Name+": "+oneLineOf(lastLine(told)), nil)
	}

	// 4. Each side's mesh.yaml: there, this machine may link in (under the
	// name it gives itself); here, the host to dial.
	self := "this machine"
	if m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome); err == nil {
		self = m.SelfName()
	}
	if err := config.ValidName(self); err != nil {
		return res, fmt.Errorf("this machine's name %q can't be a host name there: set self: in mesh.yaml", self)
	}
	if err := run(rem.agentyard("host", "allow", self), nil, io.Discard); err != nil {
		rep.Fail(stepMesh, "", err, "", nil)
		return res, fmt.Errorf("letting %s accept links from %s: %w", req.Name, self, err)
	}
	h := config.Host{Name: req.Name, URL: "ssh://" + req.Target, Agentyard: rem.bin(), SSHArgs: req.SSHArgs}
	if m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome); err == nil {
		if was := m.Host(req.Name); was != nil { // an update: what host add doesn't ask about stays
			h.Home, h.NoAutostart, res.Forward, res.Known = was.Home, was.NoAutostart, was.ForwardLogin, true
		}
	}
	if req.Forward != nil {
		res.Forward = req.Forward(res)
	}
	h.ForwardLogin = res.Forward
	if err := config.SetHost(config.MeshFile(env.dir()), env.UserHome, h); err != nil {
		rep.Fail(stepMesh, "", err, "", nil)
		return res, err
	}
	rep.OK(stepMesh, "added hosts."+req.Name+" to "+config.AbbrevPath(config.MeshFile(env.dir()), env.UserHome)+", and "+self+" to "+req.Name+"'s: the daemon links to it", nil)
	return res, nil
}

// lineWith reports whether a line of s starts with want: the shell there
// may greet before it answers (an echo in ~/.bashrc).
func lineWith(s, want string) bool {
	for l := range strings.Lines(s) {
		if strings.HasPrefix(l, want) {
			return true
		}
	}
	return false
}

// lineIs reports whether a line of s is want.
func lineIs(s, want string) bool {
	for l := range strings.Lines(s) {
		if strings.TrimSpace(l) == want {
			return true
		}
	}
	return false
}

// platformOf reads `uname -sm`, the last line of what it's given.
func platformOf(uname string) (goos, arch string, ok bool) {
	f := strings.Fields(lastLine(uname))
	if len(f) != 2 {
		return "", "", false
	}
	switch f[0] {
	case "Linux":
		goos = "linux"
	case "Darwin":
		goos = "darwin"
	default:
		return "", "", false
	}
	switch f[1] {
	case "aarch64", "arm64":
		arch = "arm64"
	case "x86_64", "amd64":
		arch = "amd64"
	default:
		return "", "", false
	}
	return goos, arch, true
}

// binaryFor finds this build of agentyard for goos/arch: exe (the CLI;
// "" = this executable) when it matches, else linux-<arch>/agentyard
// beside it (bin/ of a build) or in the app bundle's Resources.
func binaryFor(exe, goos, arch string) (string, error) {
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", err
		}
	}
	if goos == runtime.GOOS && arch == runtime.GOARCH {
		return exe, nil
	}
	name := map[string]string{"linux": "agentyard", "windows": "agentyard.exe"}[goos]
	if name == "" {
		return "", fmt.Errorf("this agentyard has no build for %s to copy there: put agentyard %s for it at ~/.agentyard/bin/agentyard on that machine, then add it again", platformName(goos, arch), Version)
	}
	dir := filepath.Dir(exe)
	sub := goos + "-" + arch
	for _, p := range []string{
		filepath.Join(dir, sub, name),
		filepath.Join(dir, "..", "Resources", sub, name),
	} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", errors.New("no " + sub + " build of agentyard beside " + exe + " (make " + goos + " builds it)")
}

// runHostForward turns forward_login on or off for a host in mesh.yaml.
func runHostForward(env Env, args []string) error {
	if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
		return usagef("usage: agentyard host forward <name> on|off")
	}
	if err := setForwardLogin(env, args[0], args[1] == "on"); err != nil {
		return err
	}
	if args[1] == "on" {
		fmt.Fprintf(env.Stdout, "agents on %s now use this machine's logins where it has none of its own (never a refresh token)\n", args[0])
	} else {
		fmt.Fprintf(env.Stdout, "agents on %s no longer use this machine's logins: the copies there are deleted, now or once it's linked\n", args[0])
	}
	return nil
}

func setForwardLogin(env Env, host string, on bool) error {
	path := config.MeshFile(env.dir())
	m, err := config.LoadMesh(path, env.UserHome)
	if err != nil {
		return err
	}
	h := m.Host(host)
	if h == nil {
		return fmt.Errorf("mesh.yaml has no host named %s (add one with agentyard host add)", host)
	}
	nh := *h
	nh.ForwardLogin = on
	return config.SetHost(path, env.UserHome, nh)
}
