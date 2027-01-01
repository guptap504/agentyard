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
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
)

// Steps of agentyard host add, after setup's own (which the remote runs).
const (
	stepSSH    = "ssh"
	stepCopy   = "copy"
	stepMesh   = "mesh"
	stepDaemon = "daemon"
	stepSpace  = "space"
)

// scpRun copies a file here to dst (host:path) with scp's args (tests
// replace it).
var scpRun = func(ctx context.Context, args []string, src, dst string) error {
	cmd := link.SCPCommand(ctx, append(append([]string{}, args...), "--", src, dst)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := link.RunSSH(cmd); err != nil {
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
	cmd := link.SSHCommand(ctx, args...)
	var stderr said
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	if err := link.RunSSH(cmd); err != nil {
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
	i := strings.LastIndexByte(s, '\n')
	if i >= 0 && s[i+1:] == "operable program or batch file." { // cmd.exe's second half of "'x' is not recognized…"
		i = strings.LastIndexByte(s[:i], '\n')
	}
	return s[i+1:]
}

// runHost is `agentyard host add <name> <ssh-target>`.
func runHost(ctx context.Context, args []string, env Env) error {
	if len(args) > 0 && (args[0] == "allow" || args[0] == "disallow") {
		return runHostAllow(env, args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "remove" {
		return runHostRemove(ctx, args[1:], env)
	}
	if len(args) > 0 && args[0] == "forward" {
		return runHostForward(ctx, env, args[1:])
	}
	if len(args) == 0 || args[0] != "add" {
		return usagef("usage: agentyard host add <name> <ssh-target> [--ssh-arg ARG]… [--forward-login yes|no], agentyard host remove <name>, or agentyard host forward <name> on|off|switch")
	}
	fs := newFlagSet("host add", "host add <name> <ssh-target> [--ssh-arg ARG]…", env)
	var pf progressFlags
	pf.register(fs)
	var sshArgs stringList
	fs.Var(&sshArgs, "ssh-arg", "an extra ssh argument, such as -i ~/.ssh/devbox (repeatable); your ~/.ssh/config applies anyway")
	forward := fs.String("forward-login", "", "yes: agents there use this machine's logins and API keys ("+strings.Join(harness.Shorts(), ", ")+"), never a refresh token; no: they don't. Unset: yes for a new host (asked with --its-agentyard)")
	its := fs.Bool("its-agentyard", false, "use the agentyard that's on that machine already, ~/.agentyard: your own other computer, with the same agents on both. Without it yours has a folder of its own there")
	space := fs.String("space", "", "use the folder ~/.agentyard-<ID> that another computer of yours made there (its ID); mine: this computer's own")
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
	req := hostAddRequest{Name: pos[0], Target: pos[1], SSHArgs: sshArgs, Space: *space}
	switch {
	case *its && *space != "":
		return usagef("--its-agentyard and --space are two different folders: choose one")
	case *its:
		req.Space = ownAgentyard
	case *space == "mine":
		if req.Space, err = config.ID(env.dir()); err != nil {
			return err
		}
	case *space != "" && !config.ValidID(*space):
		return usagef("--space takes the six letters and digits behind .agentyard-, or mine")
	}
	req.Forward = func(res hostAddResult) bool {
		switch {
		case *forward != "":
			return *forward == "yes"
		case res.Forward:
			return true // on already: this updates the host
		case !res.Known && res.Space != "":
			return true // the machine's own logins aren't yours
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
		if res.Space != "" {
			fmt.Fprintf(env.Stdout, "Everything of yours there is in %s; agentyard host remove %s deletes it.\n", res.Home, res.Name)
		}
		for _, o := range res.Others {
			fmt.Fprintf(env.Stdout, "Also there: %s, the folder of %s. If that's your own other computer, agentyard host add %s %s --space %s uses it instead.\n",
				"~/"+config.SpaceName(o.ID), strings.Join(o.Names, ", "), res.Name, pos[1], o.ID)
		}
		switch {
		case res.Forward && res.Space != "":
			fmt.Fprintf(env.Stdout, "Agents there use this machine's logins, not that one's (agentyard host forward %s off stops it).\n", res.Name)
		case res.Space != "":
			fmt.Fprintf(env.Stdout, "Agents there have no login yet: agentyard host forward %s on has them use this machine's, or each signs in in its window.\n", res.Name)
		case res.Forward:
			fmt.Fprintf(env.Stdout, "Agents there use this machine's logins where %s has none of its own (agentyard host forward %s off stops it).\n", res.Name, res.Name)
		case res.HasLogin:
		case res.Manifest.Sandbox == setup.SandboxNone:
			fmt.Fprintf(env.Stdout, "There's no %s login on %s yet: an agent there asks you to log in once in its window (or let agents there use this machine's logins: agentyard host forward %s on).\n", loginHarness().Info().Short, res.Name, res.Name)
		default:
			fmt.Fprintf(env.Stdout, "There's no %s login on %s yet, and its sandboxed agents need one: log in with %s once there, give the agent an api_key, or let agents there use this machine's logins: agentyard host forward %s on.\n", loginHarness().Info().Short, res.Name, loginHarness().Info().Binary, res.Name)
		}
	}
	return nil
}

type hostAddRequest struct {
	Name, Target string
	SSHArgs      []string
	// Space is where agentyard goes there: "" this computer's own space
	// (config.Space), or for a host that's in mesh.yaml the one it has;
	// ownAgentyard; or the id of another space there.
	Space string
	// Forward decides, once the login check ran, whether this machine
	// forwards its logins to the host (hosts.<name>.forward_login).
	// The result's Forward is what it is now. nil: it stays so, and a new
	// host with a space gets them: its agents use no others by themselves.
	Forward func(hostAddResult) bool
}

// ownAgentyard is hostAddRequest.Space for the agentyard of the account's
// owner, ~/.agentyard: one person's two computers with the same agents.
const ownAgentyard = "own"

// hostAddResult is what host add found on the other machine.
type hostAddResult struct {
	Name     string
	OS, Arch string // GOOS and GOARCH
	Manifest setup.Manifest
	HasLogin bool // the default harness's login file is there, and is ours to use
	Forward  bool // forward_login was set
	Known    bool // it was in mesh.yaml already: this updates it
	Home     string
	// Space is its id ("": the account's own agentyard), Others the other
	// spaces there, Owner whether the account has an agentyard of its own.
	Space  string
	Others []config.SpaceSeen
	Owner  bool
	// Listed are agents that were there already, now listed here.
	Listed []string
}

// listAgentsOf lists here the agents that the machine host has: all of
// them when it's first added (or moved to another folder there). On an
// update, only those whose name another agent here has: an agentyard
// before 0.9.1 left those off, and one that was taken off this list on
// purpose (remove --here) otherwise stays off. unlisted are those that
// can't be listed, each with why.
func listAgentsOf(meshFile, userHome, host string, agents []string, first bool) (listed, unlisted []string, err error) {
	m, err := config.LoadMesh(meshFile, userHome)
	if err != nil {
		return nil, nil, err
	}
	for _, a := range agents {
		at := config.Address{Name: a, Host: host}
		if m.ProjectAt(at) != nil || !first && !m.NameUsed(a) {
			continue
		}
		if err := config.AddRemoteProject(meshFile, userHome, a, host); err != nil {
			unlisted = append(unlisted, at.String()+" ("+firstLine(err.Error())+")")
			continue
		}
		listed = append(listed, a)
	}
	return listed, unlisted, nil
}

// addHost sets up another machine for agentyard over ssh, as its user and
// never as root: it copies this agentyard (the build for that machine's
// OS and CPU) into a folder there, runs agentyard setup there, and
// adds the host to mesh.yaml. Running it again updates the binary.
//
// The folder is ~/.agentyard-<id>, this computer's own space: what's in
// ~/.agentyard there, its owner's, is neither read nor changed.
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
	if req.Space != "" && req.Space != ownAgentyard && !config.ValidID(req.Space) {
		return res, fmt.Errorf("%q isn't the id of a folder there (%s…)", req.Space, config.SpaceName(""))
	}
	meshFile := config.MeshFile(env.dir())
	// Said before anything is changed over there, not after.
	var was *config.Host
	switch m, err := config.LoadMesh(meshFile, env.UserHome); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return res, err
	case m.NameUsed(req.Name):
		return res, fmt.Errorf("%s is already an agent's name; give the host another", req.Name)
	case req.Name == config.LocalHost:
		return res, fmt.Errorf("%q is reserved for this machine", req.Name)
	case m.Host(req.Name) != nil && strings.TrimPrefix(m.Host(req.Name).URL, "ssh://") != req.Target:
		at := "it links to this one by itself"
		if u := m.Host(req.Name).URL; u != "" {
			at = "at " + strings.TrimPrefix(u, "ssh://")
		}
		return res, fmt.Errorf("%s is another machine here already (%s): give this one another name, or, if %s has moved, set url: ssh://%s in hosts.%s in %s and run this again", req.Name, at, req.Name, req.Target, req.Name, config.AbbrevPath(meshFile, env.UserHome))
	default:
		was = m.Host(req.Name)
	}
	me, err := config.ID(env.dir())
	if err != nil {
		return res, fmt.Errorf("this computer's id: %w", err)
	}
	// Which folder there. An update never changes it by itself.
	switch {
	case req.Space == ownAgentyard:
	case req.Space != "":
		res.Space = req.Space
	case was != nil:
		res.Space = was.RemoteSpaceID()
	default:
		res.Space = me
	}
	moves := was != nil && res.Space != was.RemoteSpaceID()
	if moves {
		if as := env.agentsOn(req.Name); len(as) > 0 {
			return res, fmt.Errorf("%s has agents in the folder this computer uses there now (%s): remove the machine and add it again to use another", req.Name, strings.Join(as, ", "))
		}
	}

	// 1. Reach it, and learn its OS and CPU.
	f := newFar(ctx, req.Target, req.SSHArgs)
	if err := f.reach(rep); err != nil {
		return res, err
	}
	res.OS, res.Arch = f.goos, f.arch
	before := f.rem
	if was != nil && was.RemoteSpaceID() != "" {
		before = f.rem.in(config.SpaceName(was.RemoteSpaceID()))
	}
	if res.Space != "" {
		f.rem = f.rem.in(config.SpaceName(res.Space))
	}
	res.Home = f.rem.home()
	if res.Space != "" {
		is, err := f.look()
		switch {
		case err != nil:
			rep.Fail(stepCopy, "", err, "", nil)
			return res, fmt.Errorf("looking at %s on %s: %w", res.Home, req.Name, err)
		case is == "link":
			err := fmt.Errorf("%s on %s is a link or a file, not a folder of agentyard's: agentyard doesn't touch it. Move it away first", res.Home, req.Name)
			rep.Fail(stepCopy, "", err, "", nil)
			return res, err
		case is != "there" && res.Space != me && (was == nil || moves):
			err := fmt.Errorf("there's no %s on %s any more", res.Home, req.Name)
			rep.Fail(stepCopy, "", err, "", nil)
			return res, err
		}
	}

	// 2. This agentyard, built for it, into its bin there (and on
	// Windows, the Linux build its agents' VMs run, beside it).
	if err := f.copyAgentyard(env, req.Name, rep); err != nil {
		return res, err
	}
	if res.Space != "" {
		if err := f.join(env, &res, me, res.Space != me && (was == nil || moves), rep); err != nil {
			return res, err
		}
	}

	// 3. agentyard setup there, as its user: its steps show here.
	if err := f.stream(rep, req.Name, "setup", "--json"); err != nil {
		return res, fmt.Errorf("agentyard setup on %s: %w", req.Name, err)
	}
	manifest, err := f.out(f.rem.cat("runtime/manifest.json"))
	if err != nil || json.Unmarshal([]byte(manifest[max(0, strings.IndexByte(manifest, '{')):]), &res.Manifest) != nil {
		return res, fmt.Errorf("agentyard setup on %s left no manifest (%v)", req.Name, err)
	}
	if res.Space == "" { // else it's the owner's, and no agent of ours uses it by itself
		_, err = f.out(f.rem.exists(loginHarness().UI().LoginFile))
		res.HasLogin = err == nil
	}

	// An update: a daemon there still runs the build before it, which knows
	// nothing of what this one asks of it. Its agents keep running.
	rep.Start(stepDaemon, "checking the daemon on "+req.Name, nil)
	if told, err := f.out(f.rem.agentyard("daemon", "restart", "--if-older")); err != nil {
		rep.Warn(stepDaemon, "couldn't restart the daemon on "+req.Name+": "+err.Error()+" (ssh "+req.Target+" '"+f.rem.agentyard("daemon", "restart")+"' does it)", nil)
	} else {
		rep.OK(stepDaemon, req.Name+": "+oneLineOf(lastLine(told)), nil)
	}

	// 4. Each side's mesh.yaml: there, this machine may link in (under the
	// name it gives itself, or another if that's taken there); here, the
	// host to dial.
	self := "this machine"
	if m, err := config.LoadMesh(meshFile, env.UserHome); err == nil {
		self = m.SelfName()
	}
	if err := config.ValidName(self); err != nil {
		return res, fmt.Errorf("this machine's name %q can't be a host name there: set self: in mesh.yaml", self)
	}
	allow := []string{"host", "allow", self, "--id", me}
	if was != nil && !moves {
		allow = append(allow, "--known")
	}
	var ok hostAllowed
	if err := f.ask(&ok, allow...); err != nil {
		rep.Fail(stepMesh, "", err, "", nil)
		return res, fmt.Errorf("letting %s accept links from %s: %w", req.Name, self, err)
	}
	if config.ValidName(ok.As) != nil {
		return res, fmt.Errorf("%s calls this machine %q, which isn't a name", req.Name, oneLineOf(ok.As))
	}
	h := config.Host{Name: req.Name, URL: "ssh://" + req.Target, Agentyard: f.rem.bin(), SSHArgs: req.SSHArgs}
	if was != nil { // an update: what host add doesn't ask about stays
		h.Home, h.NoAutostart, h.ID, res.Forward, res.Known = was.Home, was.NoAutostart, was.ID, was.ForwardLogin, true
	}
	switch {
	case res.Space != "":
		h.Home = res.Home
	case moves:
		h.Home = ""
	}
	if ok.As != self {
		h.As = ok.As
	}
	switch {
	case req.Forward != nil:
		res.Forward = req.Forward(res)
	case res.Space != "" && !res.Known:
		res.Forward = true
	}
	h.ForwardLogin = res.Forward
	if err := config.SetHost(meshFile, env.UserHome, h); err != nil {
		rep.Fail(stepMesh, "", err, "", nil)
		return res, err
	}
	listed, unlisted, err := listAgentsOf(meshFile, env.UserHome, req.Name, ok.Agents, was == nil || moves)
	if err != nil {
		rep.Fail(stepMesh, "", err, "", nil)
		return res, err
	}
	res.Listed = listed
	msg := "added hosts." + req.Name + " to " + config.AbbrevPath(meshFile, env.UserHome) + ", and " + ok.As + " to " + req.Name + "'s: the daemon links to it"
	if len(res.Listed) > 0 {
		msg += ". Its agents are listed here: " + strings.Join(res.Listed, ", ")
	}
	if len(unlisted) > 0 {
		msg += ". Not listed here: " + strings.Join(unlisted, "; ")
	}
	rep.OK(stepMesh, msg, nil)
	env.forgetLeft(req.Target, res.Space)

	// The folder it had until now: no agent listed here is in it.
	switch f.rem = before; {
	case !moves:
	case was.RemoteSpaceID() == "":
		_ = f.run(f.rem.agentyard("host", "disallow", "--id", me), nil, io.Discard)
	default:
		if err := f.stream(rep, req.Name, "space", "remove", "--for", me); err == nil {
			_ = f.run(f.rem.wipe(), nil, io.Discard)
		}
	}
	return res, nil
}

// hostAllowed is what host allow answers.
type hostAllowed struct {
	As     string   `json:"as"`     // what it calls the machine
	Agents []string `json:"agents"` // that it has
}

// agentsOn are the agents listed here that run on host.
func (env Env) agentsOn(host string) []string {
	m, err := config.LoadMesh(config.MeshFile(env.dir()), env.UserHome)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range m.Projects {
		if p.Host == host {
			out = append(out, p.Name)
		}
	}
	return out
}

// copyAgentyard puts this agentyard, built for it, on the machine.
func (f *far) copyAgentyard(env Env, name string, rep *progress.Reporter) error {
	rep.Start(stepCopy, "copying agentyard to "+f.rem.bin()+" on "+name, nil)
	fail := func(err error) error {
		rep.Fail(stepCopy, "", err, "", nil)
		return err
	}
	var copies [][2]string
	bin, err := binaryFor(env.Exe, f.goos, f.arch)
	var none noBuild
	if err == nil {
		copies = append(copies, [2]string{bin, f.rem.bin()})
	} else if errors.As(err, &none) {
		// Unless the user put this version there, as the error says to.
		if v, _ := f.out(f.rem.agentyard("version")); !lineIs(v, "agentyard "+Version) {
			return fail(fmt.Errorf("%w: put agentyard %s for it at %s on that machine, then add it again", err, Version, f.rem.bin()))
		}
	} else {
		return fail(err)
	}
	if g := f.rem.guest(); g != "" {
		gb, err := binaryFor(env.Exe, "linux", f.arch)
		if err != nil {
			return fail(err)
		}
		copies = append(copies, [2]string{gb, g})
	}
	var copied []string
	for _, c := range copies {
		data, err := os.ReadFile(c[0])
		if err != nil {
			return fail(err)
		}
		sum := sha256.Sum256(data)
		want := hex.EncodeToString(sum[:])
		if have, _ := f.out(f.rem.sum(c[1])); lineWith(have, want) {
			continue
		}
		var got said
		var stdin io.Reader = bytes.NewReader(data)
		if up := f.rem.upload(c[1]); up != "" {
			stdin = nil
			err := f.run(f.rem.mkdir(c[1]), nil, io.Discard)
			if err == nil {
				err = scpRun(f.started, scpArgs(f.base), c[0], f.target+":"+up)
			}
			if err != nil {
				rep.Fail(stepCopy, "", err, "", nil)
				return fmt.Errorf("copying agentyard to %s: %w", name, err)
			}
		}
		if err := f.run(f.rem.write(c[1], want), stdin, &got); err != nil {
			rep.Fail(stepCopy, "", err, "", nil)
			return fmt.Errorf("copying agentyard to %s: %w", name, err)
		}
		if !lineWith(string(got), want) {
			return fail(fmt.Errorf("the copy on %s doesn't match (sha256 %q, want %s)", name, oneLineOf(lastLine(string(got))), want[:12]))
		}
		copied = append(copied, fmt.Sprintf("%s (%d MB)", c[1], len(data)>>20))
	}
	if len(copied) == 0 {
		rep.OK(stepCopy, "agentyard on "+name+" is already this build", nil)
	} else {
		rep.OK(stepCopy, "copied agentyard to "+strings.Join(copied, " and ")+" on "+name+"; checksums match", nil)
	}
	return nil
}

// join makes the space there ours to use, once a removal that was cut has
// been finished. exists: only one that's there.
func (f *far) join(env Env, res *hostAddResult, me string, exists bool, rep *progress.Reporter) error {
	args := []string{"space", "join", "--for", me, "--name", word(computerName())}
	if exists {
		args = append(args, "--exists")
	}
	var j spaceJoined
	err := f.ask(&j, args...)
	if err != nil && strings.Contains(err.Error(), config.ErrLeaving.Error()) && !exists {
		rep.Info(stepSpace, "an earlier removal of "+res.Home+" there didn't finish: finishing it", nil)
		if err := f.removeSpace(res.Name, me, rep); err != nil {
			return err
		}
		if err := f.copyAgentyard(env, res.Name, rep); err != nil {
			return err
		}
		err = f.ask(&j, args...)
	}
	if err != nil {
		rep.Fail(stepSpace, "", err, "", nil)
		return fmt.Errorf("%s on %s: %w", res.Home, res.Name, err)
	}
	res.Others, res.Owner = j.Others, j.Owner
	switch {
	case j.New && j.Owner:
		rep.OK(stepSpace, "everything of yours there goes in "+res.Home+"; the agentyard that's on "+res.Name+" already isn't touched", nil)
	case j.New:
		rep.OK(stepSpace, "everything of yours there goes in "+res.Home, nil)
	default:
		msg := "uses " + res.Home + ", which was there"
		if len(j.Agents) > 0 {
			msg += " with " + strings.Join(j.Agents, ", ")
		}
		rep.OK(stepSpace, msg, nil)
	}
	return nil
}

// relayEvents passes the progress events a machine's agentyard prints on to rep.
func relayEvents(r io.Reader, name string, rep *progress.Reporter) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e progress.Event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Step == "" {
			continue
		}
		e.Agent = name
		rep.Relay(e)
	}
	io.Copy(io.Discard, r)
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

// noBuild: no agentyard carries a build for that kind of machine.
type noBuild struct{ platform string }

func (e noBuild) Error() string {
	return "this agentyard has no build for " + e.platform + " to copy there"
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
		return "", noBuild{platformName(goos, arch)}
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

// runHostAllow is what host add and host remove run on the other machine:
// whether the computer that asks may link to it (hosts.<name> there).
func runHostAllow(env Env, what string, args []string) error {
	fs := newFlagSet("host "+what, "host "+what+" [name] --id ID", env)
	id := fs.String("id", "", "that computer's id")
	known := fs.Bool("known", false, "it linked as name before")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	mesh := config.MeshFile(env.dir())
	if what == "disallow" {
		m, err := config.LoadMesh(mesh, env.UserHome)
		if err != nil {
			return err
		}
		for _, h := range m.Hosts {
			if *id != "" && h.ID == *id && h.URL == "" {
				_, err := config.RemoveHost(mesh, env.UserHome, h.Name)
				return err
			}
		}
		return nil
	}
	if len(pos) != 1 || *id != "" && !config.ValidID(*id) {
		return usagef("usage: agentyard host allow <name> [--id ID]")
	}
	as, err := config.AllowHost(mesh, env.UserHome, pos[0], *id, *known)
	if err != nil {
		return err
	}
	if *id != "" {
		return json.NewEncoder(env.Stdout).Encode(hostAllowed{As: as, Agents: env.localAgents()})
	}
	fmt.Fprintf(env.Stdout, "%s may link to this machine now\n", as)
	return nil
}

// runHostForward turns forward_login on or off for a host in mesh.yaml, or
// has its agents use this machine's logins, not another computer's.
func runHostForward(ctx context.Context, env Env, args []string) error {
	if len(args) != 2 || !slices.Contains([]string{"on", "off", "switch"}, args[1]) {
		return usagef("usage: agentyard host forward <name> on|off|switch\n\nWhen several computers lend a machine their logins, its agents use those of the first, until\nswitch on another has them use that one's.")
	}
	if args[1] == "switch" {
		if err := newUIBackend(env).UseLogins(ctx, args[0]); err != nil {
			return err
		}
		fmt.Fprintf(env.Stdout, "agents on %s use this machine's logins from now on, where it has one\n", args[0])
		return nil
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
