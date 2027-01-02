// Package gvisor is the driver for isolation: gvisor (P16): rootless
// runsc sandboxes as driver.VM, the template builder's runner (gvisor
// pull, run and commit), and the same relay as dev containers for each
// sandbox's hooks, egress and ports, through `runsc exec`.
//
// A sandbox has no stopped state in rootless runsc (there is no create
// without run), so "made" is a marker in its bundle dir: Create writes
// it, Start runs the bundle, Stop ends the sandbox and keeps the marker,
// Delete removes it. The sandbox's root overlay doesn't outlive a stop;
// /workspace and /state do, as host folders.
package gvisor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/relay"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
)

// CLI drives runsc for one agentyard home.
type CLI struct {
	Home string
	Env  *spec.GVisorEnv
	// Egress is the swap proxy the relays serve egress with. Only the
	// daemon's driver has one, and only it brings a running sandbox's
	// relay up: a command's own (status, build, clean) leaves it to the
	// daemon, since a second relay can't share the first one's socket.
	Egress func(ctx context.Context) (relay.Egress, error)
	Log    *slog.Logger
	// Ctx bounds the relays (the daemon's lifetime).
	Ctx context.Context

	once   sync.Once
	relays *relay.Supervisor
	news   relay.PortsNews
}

var (
	_ driver.VM           = (*CLI)(nil)
	_ driver.SandboxPorts = (*CLI)(nil)
)

// OnPorts sets what takes the sandboxes' news of what listens in them,
// from their relays.
func (c *CLI) OnPorts(fn func(name string, ports []driver.ListenPort)) { c.news.Set(fn) }

// DialPort connects to 127.0.0.1:port in the running sandbox, through its
// relay: no published port needed.
func (c *CLI) DialPort(ctx context.Context, name string, port int) (net.Conn, error) {
	return c.sup().Dial(ctx, name, port)
}

const madeFile = "made"

func (c *CLI) log() *slog.Logger {
	if c.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Log
}

// runsc runs sandbox name's runsc with this home's global flags, returning
// stdout.
func (c *CLI) runsc(ctx context.Context, name string, args ...string) ([]byte, error) {
	return run(ctx, append(spec.RunscGlobal(c.Env, name), args...), nil, nil)
}

func run(ctx context.Context, argv []string, stdin io.Reader, line func(string)) ([]byte, error) {
	cmd := sys.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = 10 * time.Second // what it started may outlive it, and hold its output
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	// Pipes, never files: the sentry writes at its own offset (P16).
	cmd.Stdout, cmd.Stderr = &out, &errb
	if line != nil {
		lw := &lineWriter{line: line}
		cmd.Stdout = io.MultiWriter(&out, lw)
		cmd.Stderr = io.MultiWriter(&errb, lw)
		defer lw.flush()
	}
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("%s %s: %w: %s", filepath.Base(argv[0]), cmdName(argv), err, tail(errb.String()+out.String(), 6))
	}
	return out.Bytes(), nil
}

// cmdName is runsc's command in argv (past the global flags).
func cmdName(argv []string) string {
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if a == "--root" {
			i++
			continue
		}
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

type state struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Pid    int    `json:"pid"`
}

// status is runsc's view of a sandbox: "running", "stopped", "created",
// or "" when runsc doesn't know it.
func (c *CLI) status(ctx context.Context, name string) (string, error) {
	st, err := c.state(ctx, name)
	return st.Status, err
}

func (c *CLI) state(ctx context.Context, name string) (state, error) {
	out, err := c.runsc(ctx, name, "state", name)
	if err != nil {
		if notExist(err) {
			return state{}, nil
		}
		return state{}, err
	}
	var st state
	if err := json.Unmarshal(out, &st); err != nil {
		return state{}, fmt.Errorf("runsc state %s: %w", name, err)
	}
	return st, nil
}

func notExist(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "does not exist") || strings.Contains(s, "no such") || strings.Contains(s, "not found")
}

type bundle struct {
	Annotations map[string]string `json:"annotations"`
	Mounts      []struct {
		Destination string `json:"destination"`
		Type        string `json:"type"`
		Source      string `json:"source"`
	} `json:"mounts"`
}

func readBundle(dir string) (bundle, error) {
	var b bundle
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return b, err
	}
	return b, json.Unmarshal(data, &b)
}

// Machine looks a sandbox up. A running one of this home's gets its
// relay from the daemon's driver (after a daemon restart, the first look
// brings it back).
func (c *CLI) Machine(ctx context.Context, name string) (driver.Machine, error) {
	dir := spec.GVisorDir(c.Home, name)
	m := driver.Machine{Name: name}
	if _, err := os.Stat(filepath.Join(dir, madeFile)); err != nil {
		return m, nil
	}
	b, err := readBundle(dir)
	if err != nil {
		return m, nil // made, but its bundle is gone: recreate it
	}
	m.Exists, m.Labels, m.Mounts = true, b.Annotations, []driver.Mount{}
	if m.Labels == nil {
		m.Labels = map[string]string{}
	}
	for _, mt := range b.Mounts {
		if mt.Type == "bind" {
			m.Mounts = append(m.Mounts, driver.Mount{Host: mt.Source, Guest: mt.Destination})
		}
	}
	st, err := c.status(ctx, name)
	if err != nil {
		return driver.Machine{}, err
	}
	m.Running = st == "running"
	if m.Running && c.Egress != nil {
		c.sup().Ensure(name, name)
	}
	return m, nil
}

// List is every sandbox this home made.
func (c *CLI) List(ctx context.Context) ([]driver.Machine, error) {
	ents, err := os.ReadDir(filepath.Join(c.Home, "sandboxes"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var ms []driver.Machine
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if m, err := c.Machine(ctx, e.Name()); err == nil && m.Exists {
			ms = append(ms, m)
		}
	}
	return ms, nil
}

// Create makes a sandbox from its bundle dir (written by the broker):
// the mount sources it needs, then the made marker.
func (c *CLI) Create(ctx context.Context, argv []string) error {
	dir, ok := spec.GVisorCreate(argv)
	if !ok {
		return fmt.Errorf("gvisor: not a create: %v", argv)
	}
	b, err := readBundle(dir)
	if err != nil {
		return fmt.Errorf("gvisor create: %w", err)
	}
	for _, mt := range b.Mounts {
		if mt.Type == "bind" && strings.HasPrefix(mt.Source, c.Home+string(filepath.Separator)) {
			if err := os.MkdirAll(mt.Source, 0o755); err != nil {
				return err
			}
		}
	}
	return os.WriteFile(filepath.Join(dir, madeFile), nil, 0o644)
}

// Start runs a made sandbox, detached (it outlives the daemon), then its
// relay, and waits for the relay.
func (c *CLI) Start(ctx context.Context, name string) error {
	dir := spec.GVisorDir(c.Home, name)
	if _, err := os.Stat(filepath.Join(dir, madeFile)); err != nil {
		return fmt.Errorf("gvisor: sandbox %s isn't made", name)
	}
	was := ""
	switch st, err := c.status(ctx, name); {
	case err != nil:
		return err
	case st == "running":
		was = st
	default:
		if st != "" {
			_, _ = c.runsc(ctx, name, "delete", "--force", name) // a stopped one's leftovers
		}
		if err := c.runDetached(ctx, dir, name); err != nil {
			return err
		}
	}
	err := c.sup().Ensure(name, name).Wait(ctx, name, 20*time.Second)
	if err != nil && was == "" {
		// The next try starts it anew, maybe with another gVisor.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_ = c.Stop(sctx, name)
	}
	return err
}

// runDetached starts a sandbox that outlives this process. Its stdio is a
// log file, not pipes: the sandbox inherits them and would hold them open.
func (c *CLI) runDetached(ctx context.Context, dir, name string) error {
	logf := filepath.Join(dir, "runsc.log")
	f, err := os.OpenFile(logf, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	bin, global := c.Env.Bin(), spec.RunscGlobal(c.Env, name)[1:] // one runsc, whichever is in use meanwhile
	cmd := sys.CommandContext(ctx, bin, append(slices.Clone(global), "--network=none", "run", "--detach", "--bundle", dir, name)...)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Run(); err != nil {
		b, _ := os.ReadFile(logf)
		return fmt.Errorf("runsc run %s: %w: %s", name, err, tail(string(b), 6))
	}
	st, err := run(ctx, slices.Concat([]string{bin}, global, []string{"state", name}), nil, nil)
	var s state
	if err == nil {
		err = json.Unmarshal(st, &s)
	}
	if err == nil {
		err = c.Env.Started(name, bin, s.Pid)
	}
	if err != nil {
		c.log().Warn("couldn't note which gVisor a sandbox runs under", "sandbox", name, "error", err)
	}
	return nil
}

// Stop ends a sandbox: TERM to every process, then the sandbox.
func (c *CLI) Stop(ctx context.Context, name string) error {
	c.sup().Stop(name)
	st, err := c.status(ctx, name)
	if err != nil || st == "" {
		return err
	}
	if st == "running" {
		_, _ = c.runsc(ctx, name, "kill", "--all", name, "TERM")
		for range 50 {
			if st, _ := c.status(ctx, name); st != "running" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	_, err = c.runsc(ctx, name, "delete", "--force", name)
	if err != nil && notExist(err) {
		return nil
	}
	return err
}

// Delete ends a sandbox and unmakes it; its bundle files stay for the
// next create to replace.
func (c *CLI) Delete(ctx context.Context, name string) error {
	if err := c.Stop(ctx, name); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(spec.GVisorDir(c.Home, name), madeFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Exec runs a command in a running sandbox (as its root: the agent).
func (c *CLI) Exec(ctx context.Context, name string, argv []string) error {
	_, err := c.runsc(ctx, name, append([]string{"exec", "--cwd", "/workspace", name}, argv...)...)
	return err
}

// RestoreRelays brings up the relay of every running sandbox of this
// home (the daemon's startup).
func (c *CLI) RestoreRelays(ctx context.Context) { _, _ = c.List(ctx) }

func (c *CLI) sup() *relay.Supervisor {
	c.once.Do(func() {
		c.relays = &relay.Supervisor{
			Cmd: func(ctx context.Context, cfg spec.Relay) *exec.Cmd {
				argv := append(spec.RunscGlobal(c.Env, cfg.Container), "exec", cfg.Container, spec.GuestMount+"/agentyard", "guest", "relay", "--proxy-port", fmt.Sprint(cfg.ProxyPort))
				return sys.CommandContext(ctx, argv[0], argv[1:]...)
			},
			Probe: func(ctx context.Context, cfg spec.Relay) error {
				_, err := c.runsc(ctx, cfg.Container, "exec", cfg.Container, "test", "-S", "/run/agentyard.sock")
				return err
			},
			Running: func(ctx context.Context, name string) bool {
				st, err := c.status(ctx, name)
				return err == nil && st == "running"
			},
			Config: func(name string) (spec.Relay, error) {
				var r spec.Relay
				b, err := os.ReadFile(filepath.Join(spec.GVisorDir(c.Home, name), "relay.json"))
				if err != nil {
					return r, err
				}
				return r, json.Unmarshal(b, &r)
			},
			Egress: c.Egress, Log: c.log(), Ctx: c.Ctx, OnPorts: c.news.Send,
		}
	})
	return c.relays
}

// Command runs a template build or layer fill step: `gvisor pull|run|
// commit …` (spec.PlanGVisor), anything else as it is.
func (c *CLI) Command(ctx context.Context, argv []string) ([]byte, error) {
	return c.CommandLines(ctx, argv, nil)
}

// CommandLines is Command, handing over each output line as it prints.
func (c *CLI) CommandLines(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	if len(argv) < 2 || argv[0] != "gvisor" {
		return run(ctx, argv, nil, line)
	}
	say := func(s string) {
		if line != nil {
			line(s)
		}
	}
	switch argv[1] {
	case "pull":
		if len(argv) != 4 {
			return nil, errors.New("gvisor pull IMAGE DIR")
		}
		arch := c.Env.Arch
		if arch == "" {
			arch = runtime.GOARCH
		}
		return nil, Pull(ctx, argv[2], arch, argv[3], say)
	case "commit":
		if len(argv) < 4 {
			return nil, errors.New("gvisor commit FROM TO [REMOVE…]")
		}
		if err := setAside(argv[3]); err != nil {
			return nil, err
		}
		if err := os.Rename(argv[2], argv[3]); err != nil {
			return nil, err
		}
		for _, d := range argv[4:] {
			if err := os.RemoveAll(d); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case "run":
		r, err := spec.ParseGVisorRun(argv[2:])
		if err != nil {
			return nil, err
		}
		return c.runOnce(ctx, r, line)
	}
	return nil, fmt.Errorf("gvisor: unknown step %q", argv[1])
}

// runOnce runs a one-off sandbox (a build or a fill) to completion.
func (c *CLI) runOnce(ctx context.Context, r spec.GVisorRun, line func(string)) ([]byte, error) {
	var rb [6]byte
	_, _ = rand.Read(rb[:])
	id := "agentyard-run-" + hex.EncodeToString(rb[:])
	tmp := filepath.Join(c.Home, "runtime", "gvisor", "run", id)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	binds := r.Binds
	for _, b := range binds {
		if err := os.MkdirAll(b[0], 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	if r.Net == "host" {
		// The host's resolver config, as the host's network needs it.
		if rc := resolvConf(); rc != "" {
			binds = append(binds, [3]string{rc, "/etc/resolv.conf", "ro"})
		}
	}
	env := map[string]string{"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/root"}
	maps.Copy(env, r.Env)
	cfg, err := spec.Bundle{Rootfs: r.Rootfs, Args: r.Argv, Env: env, Cwd: "/", Hostname: "agentyard-build", Binds: binds, HostNet: r.Net == "host"}.JSON()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "config.json"), []byte(cfg), 0o600); err != nil {
		return nil, err
	}
	net := "--network=none"
	if r.Net == "host" {
		net = "--network=host"
	}
	// The root's writes go to an overlay file beside the rootfs (on disk,
	// not memory: a build installs hundreds of MB), gone when it ends.
	overlay := "--overlay2=root:self"
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = c.runsc(dctx, id, "delete", "--force", id)
	}()
	return run(ctx, append(spec.RunscGlobal(c.Env, id), net, overlay, "run", "--bundle", tmp, id), nil, line)
}

// resolvConf is the host's resolver config for a sandbox on the host's
// network: systemd-resolved's list of real servers when the host's own
// file names only its loopback stub, which gVisor's netstack doesn't
// reach the way the host does.
func resolvConf() string {
	rc, err := filepath.EvalSymlinks("/etc/resolv.conf")
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(rc)
	if err != nil {
		return ""
	}
	loopOnly, any := true, false
	for l := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 && f[0] == "nameserver" {
			any = true
			loopOnly = loopOnly && (strings.HasPrefix(f[1], "127.") || f[1] == "::1")
		}
	}
	if any && loopOnly {
		if up := "/run/systemd/resolve/resolv.conf"; fileExists(up) {
			return up
		}
	}
	return rc
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// oldSuffix ends the name of the folder a rebuilt template's rootfs had
// before: sandboxes started from it still run on it.
const oldSuffix = ".old"

// setAside makes room for a new rootfs, keeping the one there. Its time is
// from then on when that was.
func setAside(rootfs string) error {
	if _, err := os.Stat(rootfs); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	old := rootfs + oldSuffix
	if _, err := os.Stat(old); err == nil {
		return os.RemoveAll(rootfs) // it was damaged, or it wouldn't be built again (DropOld)
	}
	now := time.Now()
	if err := os.Chtimes(rootfs, now, now); err != nil {
		return err
	}
	return os.Rename(rootfs, old)
}

// startTime is more than a sandbox takes from opening its rootfs to being
// noted as started.
const startTime = 5 * time.Minute

// DropOld removes the rootfs a rebuild of t replaced, unless a sandbox or a
// build that may have started from it still runs (held).
func (c *CLI) DropOld(ctx context.Context, t spec.TemplatePlan) (held bool, err error) {
	old := t.Image + oldSuffix
	fi, err := os.Stat(old)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	until := fi.ModTime().Add(startTime)
	if time.Now().Before(until) {
		return true, nil
	}
	ms, err := c.List(ctx)
	if err != nil {
		return true, err
	}
	for _, m := range ms {
		if !m.Running || m.Labels[spec.LabelTemplate] != t.Hash {
			continue
		}
		if at, ok := c.Env.StartedAt(m.Name); !ok || at.Before(until) {
			return true, nil
		}
	}
	runs, _ := os.ReadDir(filepath.Join(c.Home, "runtime", "gvisor", "run"))
	for _, r := range runs {
		// One a crash left behind doesn't count for ever.
		if fi, err := r.Info(); err == nil && fi.ModTime().Before(until) && time.Since(fi.ModTime()) < 24*time.Hour {
			return true, nil
		}
	}
	return false, os.RemoveAll(old)
}

// HaveImage reports whether a template rootfs is there.
func (c *CLI) HaveImage(_ context.Context, rootfs string) bool {
	_, err := os.Lstat(filepath.Join(rootfs, "bin", "sh"))
	if err != nil {
		_, err = os.Lstat(filepath.Join(rootfs, "usr", "bin", "sh"))
	}
	return err == nil
}

// ForClean is the CLI as clean sees it.
func (c *CLI) ForClean() clean.Containers { return forClean{c} }

type forClean struct{ *CLI }

func (f forClean) Kinds() (string, string) { return clean.KindSandbox, clean.KindRootfs }

// Images are this home's template rootfs folders.
func (f forClean) Images(context.Context) ([]clean.Image, error) {
	ds, _ := filepath.Glob(filepath.Join(f.Home, "templates", "*.rootfs"))
	var out []clean.Image
	for _, d := range ds {
		hash := strings.TrimSuffix(filepath.Base(d), ".rootfs")
		out = append(out, clean.Image{Tag: d, Hash: hash, Bytes: dirSize(d)})
	}
	return out, nil
}

// RemoveImage removes a template rootfs and its marker.
func (f forClean) RemoveImage(_ context.Context, rootfs string) error {
	if err := errors.Join(os.RemoveAll(rootfs), os.RemoveAll(rootfs+oldSuffix)); err != nil {
		return err
	}
	_ = os.Remove(strings.TrimSuffix(rootfs, ".rootfs") + ".gvisor")
	return nil
}

func dirSize(d string) int64 {
	var n int64
	_ = filepath.WalkDir(d, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}

// lineWriter is stdout's and stderr's at once, so it locks.
type lineWriter struct {
	mu   sync.Mutex
	line func(string)
	buf  []byte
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
		w.line(string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.line(string(w.buf))
		w.buf = nil
	}
}
