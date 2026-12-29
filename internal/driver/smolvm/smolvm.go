// Package smolvm is the real driver.VM: it shells out to the smolvm CLI
// (1.41) with --error-format json, so failures carry a stable code
// (NOT_FOUND, CONFLICT, …) that maps onto the sentinel errors here.
package smolvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/spec"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
)

// Sentinel errors; match with errors.Is.
var (
	ErrNotFound   = errors.New("not found")         // NOT_FOUND: machine, file or image
	ErrConflict   = errors.New("conflict")          // CONFLICT: e.g. the machine already exists
	ErrNotRunning = errors.New("not running")       // exec on a stopped machine
	ErrBadArgv    = errors.New("not a smolvm argv") // Create or Command got something else
	// ErrNoSmolvm: the smolvm binary isn't there. Setup installs it when
	// an agent first starts in a microVM, so until then no machine exists:
	// it is also ErrNotFound, and a lookup, a list or a delete has nothing
	// to find.
	ErrNoSmolvm = fmt.Errorf("smolvm isn't installed (agentyard installs it when an agent first starts in a microVM): %w", ErrNotFound)
)

// Error is a failed smolvm command.
type Error struct {
	Args     []string // the smolvm arguments, without the binary
	Code     string   // smolvm's error code, "" if it printed none
	Message  string
	ExitCode int
}

func (e *Error) Error() string {
	op := strings.Join(first(e.Args, 2), " ")
	if e.Code != "" {
		return fmt.Sprintf("smolvm %s: %s (%s)", op, e.Message, e.Code)
	}
	return fmt.Sprintf("smolvm %s: %s (exit %d)", op, e.Message, e.ExitCode)
}

func (e *Error) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.Code == "NOT_FOUND"
	case ErrConflict:
		return e.Code == "CONFLICT"
	case ErrNotRunning:
		return e.Code == "INVALID_STATE" || strings.Contains(e.Message, "is not running")
	}
	return false
}

// ExitError is a command run by Exec or Run that ran and exited non-zero.
type ExitError struct {
	Name     string
	Argv     []string
	ExitCode int
	Stderr   string
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("in %s: %s exited %d", e.Name, filepath.Base(first(e.Argv, 1)[0]), e.ExitCode)
	if s := strings.TrimSpace(e.Stderr); s != "" {
		msg += ": " + lastLine(s)
	}
	return msg
}

// Runner runs the smolvm binary with args. It returns stdout, stderr and
// the exit code; err is set only when the binary couldn't run at all.
type Runner func(ctx context.Context, args []string, stdin []byte) (stdout, stderr []byte, code int, err error)

// CLI drives smolvm machines through the smolvm command.
type CLI struct {
	// Bin is the smolvm binary; default "smolvm" on PATH.
	Bin string
	// Home is the agentyard home. Create makes the host side of -v mounts
	// under it (the agent's state dir, the guest binary dir) if missing,
	// since smolvm refuses a missing mount source. Other mounts (the
	// project folder) must exist already.
	Home string
	// Env is what smolvm runs with; nil is this process's environment.
	Env []string
	// Try, if set, is how long a start or a pack may take before it counts as
	// stuck, where that's tried again (Windows).
	Try time.Duration
	// Run replaces the real process runner in tests.
	Run Runner
	// Disk, if set, is the free-space preflight Create runs first: too
	// little room fails it with a *disk.ErrNoSpace before smolvm runs.
	Disk *disk.Check
}

// CreateNeeds is the free space a VM create needs: its storage seed (on
// macOS, the first create from a template) and its own disk.
const CreateNeeds = 1 * disk.GB

// TestHook, set only by a test's build of the daemon (internal/daemon/e2e.go),
// changes what smolvm is run with, so that VMs reach its stand-in for the
// model providers and nothing else.
var TestHook func(args, env []string) (newArgs, newEnv []string)

// New returns a CLI for the smolvm on PATH.
func New(home string) *CLI { return &CLI{Home: home} }

var _ driver.VM = (*CLI)(nil)

// Available reports whether the smolvm binary can be found.
func (c *CLI) Available() bool {
	_, err := exec.LookPath(c.bin())
	return err == nil
}

func (c *CLI) bin() string {
	if c.Bin != "" {
		return c.Bin
	}
	return "smolvm"
}

// run runs `smolvm <args>` and turns a non-zero exit into an *Error.
func (c *CLI) run(ctx context.Context, nargs int, args []string, stdin []byte) ([]byte, error) {
	out, errOut, code, err := c.invoke(ctx, nargs, args, stdin)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return out, parseError(args, errOut, code)
	}
	return out, nil
}

// socketArgs fits --mount-socket (HOST:GUEST) and --expose-socket
// (GUEST:HOST) to smolvm on Windows, which splits them at their first
// colon, so a host path's drive letter breaks them. The host path loses
// its drive, and smolvm runs in that drive's root, where \x\a.sock is the
// same file (-v takes drive letters as they are). dir is "" when nothing
// changes; a socket on a second drive keeps its letter, and fails loudly.
func socketArgs(goos string, args []string) (out []string, dir string) {
	if goos != "windows" {
		return args, ""
	}
	out = append([]string(nil), args...)
	for i := 1; i < len(out); i++ {
		var guest, host string
		switch out[i-1] {
		case "--mount-socket":
			if len(out[i]) < 2 || out[i][1] != ':' {
				continue
			}
			c := strings.Index(out[i][2:], ":")
			if c < 0 {
				continue
			}
			host, guest = out[i][:2+c], out[i][3+c:]
		case "--expose-socket":
			var ok bool
			if guest, host, ok = strings.Cut(out[i], ":"); !ok || len(host) < 2 || host[1] != ':' {
				continue
			}
		default:
			continue
		}
		drive := strings.ToUpper(host[:2]) + `\`
		if dir == "" {
			dir = drive
		}
		if drive != dir {
			continue
		}
		if out[i-1] == "--mount-socket" {
			out[i] = host[2:] + ":" + guest
		} else {
			out[i] = guest + ":" + host[2:]
		}
	}
	return out, dir
}

// invoke runs `smolvm <args>` with --error-format json inserted after the
// subcommand (nargs words, e.g. 2 for "machine create"), so it lands
// before any `--` that ends the options.
func (c *CLI) invoke(ctx context.Context, nargs int, args []string, stdin []byte) (out, errOut []byte, code int, err error) {
	full := make([]string, 0, len(args)+2)
	full = append(full, args[:nargs]...)
	full = append(full, "--error-format", "json")
	full = append(full, args[nargs:]...)
	runner := c.Run
	if runner == nil {
		runner = c.exec
	}
	out, errOut, code, err = runner(ctx, full, stdin)
	if err != nil {
		err = fmt.Errorf("smolvm %s: %w", strings.Join(first(args, nargs), " "), err)
	}
	return out, errOut, code, err
}

func (c *CLI) exec(ctx context.Context, args []string, stdin []byte) ([]byte, []byte, int, error) {
	args, dir := socketArgs(runtime.GOOS, args)
	env := c.Env
	if TestHook != nil {
		args, env = TestHook(args, os.Environ())
	}
	cmd := sys.CommandContext(ctx, c.bin(), args...)
	if dir == "" && runtime.GOOS == "windows" && c.Home != "" {
		// A machine's own process opens its sockets, whose paths have no drive
		// (socketArgs), from where it was started.
		dir = filepath.VolumeName(c.Home) + `\`
	}
	cmd.Dir, cmd.Env = dir, env
	// A cancelled call (a stop during a start) kills smolvm; this bounds
	// the wait for its output pipes after that, which a VM it started may
	// still hold, so the cancel can't hang here.
	cmd.WaitDelay = 10 * time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if fn := linesFrom(ctx); fn != nil {
		lo, le := &lineWriter{fn: fn}, &lineWriter{fn: fn}
		defer lo.flush()
		defer le.flush()
		cmd.Stdout, cmd.Stderr = io.MultiWriter(&out, lo), io.MultiWriter(&errOut, le)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	// A pack's helper machine is no use without it; any other machine is to
	// run on.
	packs := len(args) > 1 && args[0] == "pack" && args[1] == "create"
	var err error
	if packs {
		cmd.Env = packEnv(runtime.GOOS, cmd.Environ())
		err = sys.RunWhole(cmd)
	} else {
		err = cmd.Run()
	}
	if packs && err != nil && cmd.Process != nil && runtime.GOOS == "windows" {
		dropScratch(c.cache(), cmd.Process.Pid)
	}
	var ee *exec.ExitError
	switch {
	case err != nil && cmd.Process == nil && (errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)):
		return nil, nil, -1, ErrNoSmolvm // it never started: no binary
	case errors.As(err, &ee) && ctx.Err() == nil:
		return out.Bytes(), errOut.Bytes(), ee.ExitCode(), nil
	case err != nil && ctx.Err() != nil:
		return out.Bytes(), errOut.Bytes(), -1, ctx.Err()
	case err != nil:
		return nil, nil, -1, err
	}
	return out.Bytes(), errOut.Bytes(), 0, nil
}

// parseError reads smolvm's {"error":{"code","message"}} line from stderr.
// Text before it (e.g. a command's own stderr under exec) is ignored.
func parseError(args []string, stderr []byte, code int) error {
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	for _, line := range slices.Backward(lines) {
		var v struct {
			Error *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &v) == nil && v.Error != nil {
			return &Error{Args: args, Code: v.Error.Code, Message: v.Error.Message, ExitCode: code}
		}
	}
	msg := lastLine(strings.TrimSpace(string(stderr)))
	if msg == "" {
		msg = "failed"
	}
	return &Error{Args: args, Message: msg, ExitCode: code}
}

// info is the part of `machine ls --json` / `status --json` we read.
type info struct {
	Name    string            `json:"name"`
	State   string            `json:"state"` // created | running | stopped | …
	Labels  map[string]string `json:"labels"`
	Folders []Folder          `json:"shared_folders"`
}

func (i info) machine() driver.Machine {
	m := driver.Machine{Name: i.Name, Exists: true, Running: i.State == "running", Labels: i.Labels}
	for _, f := range i.Folders {
		m.Mounts = append(m.Mounts, driver.Mount{Host: f.Host, Guest: f.Guest})
	}
	return m
}

// Machine looks a VM up by name. A missing VM is Exists=false, not an error.
func (c *CLI) Machine(ctx context.Context, name string) (driver.Machine, error) {
	out, err := c.ask(ctx, []string{"machine", "status", "--name", name, "--json"})
	if errors.Is(err, ErrNotFound) {
		return driver.Machine{Name: name}, nil
	}
	if err != nil {
		return driver.Machine{}, err
	}
	var i info
	if err := json.Unmarshal(out, &i); err != nil {
		return driver.Machine{}, fmt.Errorf("smolvm machine status %s: %w", name, err)
	}
	return i.machine(), nil
}

// askTimeout is how long smolvm may take to say what it has.
var askTimeout = 45 * time.Second

// ask runs a machine command that only reads, so a smolvm that hangs is an
// error and not a start that never ends.
func (c *CLI) ask(ctx context.Context, args []string) ([]byte, error) {
	actx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	out, err := c.run(actx, 2, args, nil)
	if err != nil && actx.Err() != nil && ctx.Err() == nil {
		return nil, fmt.Errorf("smolvm %s: it didn't answer in %s", strings.Join(first(args, 2), " "), askTimeout)
	}
	return out, err
}

// List returns every machine smolvm knows, with its labels.
func (c *CLI) List(ctx context.Context) ([]driver.Machine, error) {
	out, err := c.ask(ctx, []string{"machine", "ls", "--json"})
	if errors.Is(err, ErrNoSmolvm) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var infos []info
	if err := json.Unmarshal(out, &infos); err != nil {
		return nil, fmt.Errorf("smolvm machine ls: %w", err)
	}
	ms := make([]driver.Machine, len(infos))
	for i, in := range infos {
		ms[i] = in.machine()
	}
	return ms, nil
}

// Create runs a `smolvm machine create …` argv from spec.InstancePlan.
// Missing mount sources under Home are made first (0700).
func (c *CLI) Create(ctx context.Context, argv []string) error {
	if len(argv) < 3 || filepath.Base(argv[0]) != "smolvm" || argv[1] != "machine" || argv[2] != "create" {
		return fmt.Errorf("%w: want smolvm machine create …, got %q", ErrBadArgv, first(argv, 3))
	}
	what := "create VM " + flagValue(argv, "--name")
	warn, err := c.Disk.Need(ctx, what, CreateNeeds, CreateNeeds)
	if err != nil {
		return err
	}
	if warn != "" {
		progress.From(ctx).Info(progress.StepVM, warn, map[string]any{"low_disk": true})
	}
	if err := c.ensureMountDirs(argv); err != nil {
		return err
	}
	_, err = c.run(ctx, 2, argv[1:], nil)
	return err
}

func flagValue(argv []string, name string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == name {
			return argv[i+1]
		}
	}
	return ""
}

// Command runs a `smolvm <group> <verb> …` argv (a template build step,
// e.g. `smolvm pack create …`) and returns its stdout.
func (c *CLI) Command(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) < 3 || filepath.Base(argv[0]) != "smolvm" {
		return nil, fmt.Errorf("%w: %q", ErrBadArgv, first(argv, 3))
	}
	if argv[1] == "machine" && argv[2] == "create" {
		if err := c.ensureMountDirs(argv); err != nil {
			return nil, err
		}
	}
	switch {
	case argv[1] == "machine" && argv[2] == "start":
		return c.startTemplate(ctx, argv[1:], flagValue(argv, "--name"))
	case argv[1] == "pack" && argv[2] == "create":
		return c.again(ctx, c.tries(packTries), "packing the template", argv[1:], nil)
	}
	return c.run(ctx, 2, argv[1:], nil)
}

// CommandLines is Command, also handing each line the command prints
// (stdout and stderr, as it prints them) to line, which may be called from
// more than one goroutine.
func (c *CLI) CommandLines(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	if c.Run != nil { // a test runner: hand over the lines afterwards
		var once sync.Once
		inner := c.Run
		c2 := *c
		c2.Run = func(ctx context.Context, args []string, stdin []byte) ([]byte, []byte, int, error) {
			out, errOut, code, err := inner(ctx, args, stdin)
			once.Do(func() {
				for _, b := range [][]byte{out, errOut} {
					w := &lineWriter{fn: line}
					w.Write(b)
					w.flush()
				}
			})
			return out, errOut, code, err
		}
		return c2.Command(ctx, argv)
	}
	return c.Command(context.WithValue(ctx, linesKey{}, line), argv)
}

type linesKey struct{}

func linesFrom(ctx context.Context) func(string) {
	fn, _ := ctx.Value(linesKey{}).(func(string))
	return fn
}

// lineWriter calls fn with each complete line written to it (without the
// newline, trailing CR or ANSI colour), and the rest at flush.
type lineWriter struct {
	mu  sync.Mutex
	fn  func(string)
	buf []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.emit(w.buf[:i])
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.emit(w.buf)
		w.buf = nil
	}
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func (w *lineWriter) emit(b []byte) {
	s := strings.TrimRight(ansiRE.ReplaceAllString(string(b), ""), "\r \t")
	if s != "" {
		w.fn(s)
	}
}

// ensureMountDirs makes the host side of each -v HOST:GUEST mount that
// lies under Home.
func (c *CLI) ensureMountDirs(argv []string) error {
	if c.Home == "" {
		return nil
	}
	home := filepath.Clean(c.Home) + string(filepath.Separator)
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] != "-v" && argv[i] != "--volume" {
			continue
		}
		host, _, _, ok := spec.SplitVolume(argv[i+1])
		if !ok || !filepath.IsAbs(host) || !strings.HasPrefix(filepath.Clean(host)+string(filepath.Separator), home) {
			continue
		}
		if err := os.MkdirAll(host, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Start starts a machine; starting a running one is a no-op. One that takes
// longer than startTries fails, with what smolvm said last, and is stopped, so
// that the next start is a whole one.
func (c *CLI) Start(ctx context.Context, name string) error {
	_, err := c.again(ctx, c.tries(startTries), "starting the microVM "+name, []string{"machine", "start", "--name", name}, func() error {
		kctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return c.Stop(kctx, name)
	})
	return err
}

// lastSaid is the last line smolvm printed, without colours.
func lastSaid(outs ...[]byte) (last string) {
	for _, b := range outs {
		w := &lineWriter{fn: func(s string) { last = strings.TrimSpace(s[strings.LastIndexByte(s, '\r')+1:]) }}
		_, _ = w.Write(b)
		w.flush()
		if last != "" {
			break
		}
	}
	return last
}

// Stop stops a machine gracefully; stopping a stopped one is a no-op.
func (c *CLI) Stop(ctx context.Context, name string) error {
	_, err := c.run(ctx, 2, []string{"machine", "stop", "--name", name}, nil)
	return err
}

// Delete deletes a machine, running or not. Deleting a missing machine is
// a no-op.
func (c *CLI) Delete(ctx context.Context, name string) error {
	_, err := c.run(ctx, 2, []string{"machine", "delete", "--name", name, "-f"}, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// ExecOpts are the options of one non-interactive exec.
type ExecOpts struct {
	User  string   // "" is the machine's configured user (-u at create)
	Env   []string // KEY=VALUE
	Stdin []byte
}

// Exec runs a non-interactive command in a running VM as the agent user,
// discarding its output (badge writes).
func (c *CLI) Exec(ctx context.Context, name string, argv []string) error {
	_, err := c.Output(ctx, name, ExecOpts{User: "agent"}, argv)
	return err
}

// ExecRoot runs a non-interactive command in a running VM as root: only
// the broker's own commands (spec.WorkerChown), never an agent's.
func (c *CLI) ExecRoot(ctx context.Context, name string, argv []string) error {
	_, err := c.Output(ctx, name, ExecOpts{User: "root"}, argv)
	return err
}

// Output runs a non-interactive command in a running VM and returns its
// stdout. A command that ran and failed is an *ExitError; a stopped
// machine is ErrNotRunning.
func (c *CLI) Output(ctx context.Context, name string, o ExecOpts, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("smolvm exec: empty command")
	}
	args := []string{"machine", "exec", "--name", name}
	if o.User != "" {
		args = append(args, "-u", o.User)
	}
	for _, e := range o.Env {
		args = append(args, "-e", e)
	}
	if o.Stdin != nil {
		args = append(args, "-i")
	}
	args = append(append(args, "--"), argv...)
	out, errOut, code, err := c.invoke(ctx, 2, args, o.Stdin)
	if err != nil {
		return nil, err
	}
	if code == 0 {
		return out, nil
	}
	// smolvm's own failures (no such machine, not running) end stderr with
	// its JSON error; otherwise the command itself failed.
	if e, ok := parseError(args, errOut, code).(*Error); ok && e.Code != "" {
		return out, e
	}
	return out, &ExitError{Name: name, Argv: argv, ExitCode: code, Stderr: string(errOut)}
}

func first(s []string, n int) []string {
	if len(s) < n {
		n = len(s)
	}
	if n == 0 {
		return []string{""}
	}
	return s[:n]
}

func lastLine(s string) string {
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
