// Package container is the driver for isolation: devcontainer (P17):
// driver.VM and the template builder's runner over Docker or Podman, the
// devcontainer CLI for creates, and the relay that gives each running
// container its hooks, egress and ports (package relay).
//
// The relay is the daemon's: `<engine> exec -i -u root <container>
// smolmesh guest relay` with yamux on its stdio. Machine, Start and the
// startup sweep bring it up for every running container of this home,
// and a supervisor restarts it while the container runs.
package container

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/smolmesh/smolmesh/internal/clean"
	"github.com/smolmesh/smolmesh/internal/driver"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/relay"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// Egress is the daemon's swap proxy, as the relay serves it.
type Egress interface {
	ServeConn(c net.Conn, allow []string)
}

// CLI drives one engine.
type CLI struct {
	Home   string
	Engine string // the docker or podman binary
	// Node and Script run the devcontainer CLI (setup installs it).
	Node, Script string
	// Egress is the swap proxy the relays serve egress with.
	Egress func(ctx context.Context) (Egress, error)
	Log    *slog.Logger
	// Ctx bounds the relays (the daemon's lifetime).
	Ctx context.Context

	mu     sync.Mutex
	relays map[string]*relayProc
}

var _ driver.VM = (*CLI)(nil)

type relayProc struct {
	cancel context.CancelFunc
	up     chan struct{} // closed once the guest end listens
	done   chan struct{}
}

func (c *CLI) log() *slog.Logger {
	if c.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Log
}

func (c *CLI) ctx() context.Context {
	if c.Ctx == nil {
		return context.Background()
	}
	return c.Ctx
}

// run runs the engine, returning stdout; an error carries stderr's gist.
func (c *CLI) run(ctx context.Context, args ...string) ([]byte, error) {
	return c.runArgv(ctx, append([]string{c.Engine}, args...), nil)
}

func (c *CLI) runArgv(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	if len(argv) > 0 && argv[0] == "devcontainer" {
		if c.Node == "" || c.Script == "" {
			return nil, errors.New("the devcontainer CLI isn't installed: run smolmesh setup (it needs Node.js and npm)")
		}
		argv = append([]string{c.Node, c.Script}, argv[1:]...)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if line != nil {
		lw := &lineWriter{line: line}
		cmd.Stdout = io.MultiWriter(&out, lw)
		cmd.Stderr = io.MultiWriter(&errb, lw)
		defer lw.flush()
	}
	err := cmd.Run()
	if err != nil {
		return out.Bytes(), fmt.Errorf("%s %s: %w: %s", filepath.Base(argv[0]), first(argv[1:], 2), err, tail(errb.String()+out.String(), 6))
	}
	return out.Bytes(), nil
}

// Command runs a build or fill step (the template builder's runner).
func (c *CLI) Command(ctx context.Context, argv []string) ([]byte, error) {
	return c.runArgv(ctx, argv, nil)
}

// CommandLines is Command, handing over each output line as it prints.
func (c *CLI) CommandLines(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	return c.runArgv(ctx, argv, line)
}

// HaveImage reports whether the engine has an image.
func (c *CLI) HaveImage(ctx context.Context, tag string) bool {
	_, err := c.run(ctx, "image", "inspect", "--format", "{{.Id}}", tag)
	return err == nil
}

type inspect struct {
	Name   string
	Config struct{ Labels map[string]string }
	State  struct{ Running bool }
	Mounts []struct{ Source, Destination string }
}

func (i inspect) machine() driver.Machine {
	m := driver.Machine{Name: strings.TrimPrefix(i.Name, "/"), Exists: true, Running: i.State.Running, Labels: i.Config.Labels, Mounts: []driver.Mount{}}
	for _, mt := range i.Mounts {
		m.Mounts = append(m.Mounts, driver.Mount{Host: mt.Source, Guest: mt.Destination})
	}
	return m
}

func noSuch(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no such") || strings.Contains(s, "not found")
}

// Machine looks a container up. A running one of this home's gets its
// relay (after a daemon restart, the first look brings it back).
func (c *CLI) Machine(ctx context.Context, name string) (driver.Machine, error) {
	out, err := c.run(ctx, "inspect", "--type", "container", name)
	if err != nil {
		if noSuch(err) {
			return driver.Machine{Name: name}, nil
		}
		return driver.Machine{}, err
	}
	var is []inspect
	if err := json.Unmarshal(out, &is); err != nil || len(is) == 0 {
		return driver.Machine{}, fmt.Errorf("%s inspect %s: %v", filepath.Base(c.Engine), name, err)
	}
	m := is[0].machine()
	if m.Running && m.Labels[spec.LabelHome] == spec.HomeID(c.Home) {
		c.ensureRelay(name, m.Labels[spec.LabelAgent])
	}
	return m, nil
}

// List is every container smolmesh made, of any home.
func (c *CLI) List(ctx context.Context) ([]driver.Machine, error) {
	out, err := c.run(ctx, "ps", "-a", "--filter", "label="+spec.LabelAgent, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var ms []driver.Machine
	for _, n := range strings.Fields(string(out)) {
		if m, err := c.Machine(ctx, n); err == nil && m.Exists {
			ms = append(ms, m)
		}
	}
	return ms, nil
}

// Create runs `devcontainer up` (spec.PlanContainer's create), after
// making the mount sources it needs: the engine would make a missing
// one as root, or refuse.
func (c *CLI) Create(ctx context.Context, argv []string) error {
	cfg := flagValue(argv, "--config")
	ws := flagValue(argv, "--workspace-folder")
	for _, d := range []string{ws, spec.ContainerTrustDir(c.Home), filepath.Join(c.Home, "layers")} {
		if d != "" {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
	}
	if _, err := os.Stat(cfg); err != nil {
		return fmt.Errorf("devcontainer up: no %s", cfg)
	}
	rep := progress.From(ctx)
	out, err := c.runArgv(ctx, argv, func(l string) {
		if msg := logText(l); msg != "" {
			rep.Info(progress.StepTemplateOutput, msg, nil)
		}
	})
	if err != nil {
		return err
	}
	var res struct {
		Outcome     string `json:"outcome"`
		ContainerID string `json:"containerId"`
		Message     string `json:"message"`
		Description string `json:"description"`
	}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.Contains(l, `"outcome"`) {
			_ = json.Unmarshal([]byte(l), &res)
		}
	}
	if res.Outcome != "success" {
		return fmt.Errorf("devcontainer up: %s %s", res.Message, res.Description)
	}
	return nil
}

// Start starts a container and its relay, and waits for the relay.
func (c *CLI) Start(ctx context.Context, name string) error {
	if _, err := c.run(ctx, "start", name); err != nil {
		return err
	}
	out, err := c.run(ctx, "inspect", "--type", "container", "--format", "{{index .Config.Labels \""+spec.LabelAgent+"\"}}", name)
	if err != nil {
		return err
	}
	r := c.ensureRelay(name, strings.TrimSpace(string(out)))
	select {
	case <-r.up:
		return nil
	case <-r.done:
		return fmt.Errorf("the relay into %s stopped as it started (see the daemon log)", name)
	case <-time.After(20 * time.Second):
		return fmt.Errorf("the relay into %s didn't come up in 20s", name)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *CLI) Stop(ctx context.Context, name string) error {
	c.stopRelay(name)
	_, err := c.run(ctx, "stop", "-t", "10", name)
	if err != nil && noSuch(err) {
		return nil
	}
	return err
}

func (c *CLI) Delete(ctx context.Context, name string) error {
	c.stopRelay(name)
	_, err := c.run(ctx, "rm", "-f", name)
	if err != nil && noSuch(err) {
		return nil
	}
	return err
}

// Exec runs a command in a running container, as agent.
func (c *CLI) Exec(ctx context.Context, name string, argv []string) error {
	_, err := c.run(ctx, append([]string{"exec", "-u", "agent", name}, argv...)...)
	return err
}

// ensureRelay starts the relay of a container if it has none running.
func (c *CLI) ensureRelay(name, agent string) *relayProc {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.relays[name]; r != nil {
		select {
		case <-r.done:
		default:
			return r
		}
	}
	if c.relays == nil {
		c.relays = map[string]*relayProc{}
	}
	ctx, cancel := context.WithCancel(c.ctx())
	r := &relayProc{cancel: cancel, up: make(chan struct{}), done: make(chan struct{})}
	c.relays[name] = r
	go c.superviseRelay(ctx, r, name, agent)
	return r
}

func (c *CLI) stopRelay(name string) {
	c.mu.Lock()
	r := c.relays[name]
	delete(c.relays, name)
	c.mu.Unlock()
	if r != nil {
		r.cancel()
		<-r.done
	}
}

// superviseRelay keeps a container's relay up while the container runs.
func (c *CLI) superviseRelay(ctx context.Context, r *relayProc, name, agent string) {
	defer close(r.done)
	var once sync.Once
	up := func() { once.Do(func() { close(r.up) }) }
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		cfg, err := readRelay(c.Home, agent)
		if err != nil {
			c.log().Warn("relay: no relay.json for the container", "container", name, "error", err)
			return
		}
		started := time.Now()
		err = c.relayOnce(ctx, cfg, up)
		if ctx.Err() != nil {
			return
		}
		ictx, cancel := context.WithTimeout(ctx, 10*time.Second)
		out, ierr := c.run(ictx, "inspect", "--type", "container", "--format", "{{.State.Running}}", name)
		cancel()
		if ierr != nil || strings.TrimSpace(string(out)) != "true" {
			return // the container stopped: the next start brings the relay back
		}
		c.log().Warn("relay into the container ended; restarting it", "container", name, "error", err)
		if time.Since(started) > time.Minute {
			backoff = 500 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 30*time.Second)
	}
}

// relayOnce runs one relay process until it ends.
func (c *CLI) relayOnce(ctx context.Context, cfg spec.Relay, up func()) error {
	cmd := exec.CommandContext(ctx, c.Engine, "exec", "-i", "-u", "root", cfg.Container,
		spec.GuestMount+"/smolmesh", "guest", "relay", "--proxy-port", fmt.Sprint(cfg.ProxyPort))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		return err
	}
	var ports [][2]int
	for _, p := range cfg.Ports {
		ports = append(ports, [2]int{p.Host, p.Guest})
	}
	h := relay.Host{
		Hook: func() (net.Conn, error) { return net.Dial("unix", cfg.Socket) },
		Egress: func(conn net.Conn) {
			px, err := c.Egress(ctx)
			if err != nil {
				c.log().Warn("relay: no swap proxy for egress", "error", err)
				conn.Close()
				return
			}
			px.ServeConn(conn, cfg.Allow)
		},
		Ports: ports, Log: c.log(),
	}
	served := make(chan error, 1)
	go func() { served <- h.Serve(ctx, relay.Stdio{Reader: stdout, WriteCloser: stdin}) }()
	// Up once the guest end listens: its socket answers in the container.
	go func() {
		for i := 0; i < 100 && ctx.Err() == nil; i++ {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, err := c.run(pctx, "exec", "-u", "agent", cfg.Container, "test", "-S", "/run/smolmesh.sock")
			cancel()
			if err == nil {
				up()
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	err = <-served
	_ = stdin.Close()
	werr := cmd.Wait()
	if err == nil && werr != nil && ctx.Err() == nil {
		err = fmt.Errorf("%w: %s", werr, tail(errb.String(), 3))
	}
	return err
}

func readRelay(home, agent string) (spec.Relay, error) {
	var r spec.Relay
	b, err := os.ReadFile(filepath.Join(spec.ContainerDir(home, agent), "relay.json"))
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// RestoreRelays brings up the relay of every running container of this
// home (the daemon's startup).
func (c *CLI) RestoreRelays(ctx context.Context) {
	out, err := c.run(ctx, "ps", "--filter", "label="+spec.LabelHome+"="+spec.HomeID(c.Home), "--format", "{{.Names}}")
	if err != nil {
		return
	}
	for _, n := range strings.Fields(string(out)) {
		_, _ = c.Machine(ctx, n)
	}
}

// logText is a devcontainer --log-format json line's text, "" for one
// not worth showing.
func logText(l string) string {
	var e struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(l), &e) != nil {
		return strings.TrimSpace(l)
	}
	if e.Type != "text" && e.Type != "start" {
		return ""
	}
	return strings.TrimSpace(e.Text)
}

func flagValue(argv []string, name string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == name {
			return argv[i+1]
		}
	}
	return ""
}

func first(s []string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.Join(s, " ")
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

// Images are this home's template images (clean).
func (c *CLI) Images(ctx context.Context) ([]clean.Image, error) {
	out, err := c.run(ctx, "images", "--filter", "label="+spec.LabelHome+"="+spec.HomeID(c.Home), "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		return nil, err
	}
	var ims []clean.Image
	for _, tag := range strings.Fields(string(out)) {
		hash, ok := strings.CutPrefix(tag, spec.ContainerImage(""))
		if !ok {
			// The devcontainer CLI's own image on Linux (vsc-<folder>-…-uid:
			// the template with agent's uid changed) carries the template's
			// labels: it goes with its template.
			if !strings.HasPrefix(tag, "vsc-") {
				continue
			}
			b, err := c.run(ctx, "image", "inspect", "--format", "{{index .Config.Labels \""+spec.LabelTemplate+"\"}}", tag)
			if hash = strings.TrimSpace(string(b)); err != nil || hash == "" {
				continue
			}
		}
		im := clean.Image{Tag: tag, Hash: hash}
		if b, err := c.run(ctx, "image", "inspect", "--format", "{{.Size}}", tag); err == nil {
			fmt.Sscan(strings.TrimSpace(string(b)), &im.Bytes)
		}
		ims = append(ims, im)
	}
	return ims, nil
}

// RemoveImage removes a template image.
func (c *CLI) RemoveImage(ctx context.Context, tag string) error {
	_, err := c.run(ctx, "rmi", tag)
	if err != nil && noSuch(err) {
		return nil
	}
	return err
}

// List is only this home's containers, for clean: another home's are
// neither listed nor touched.
var _ clean.Containers = (*homeContainers)(nil)

type homeContainers struct{ *CLI }

// ForClean is the CLI as clean sees it: only this home's containers.
func (c *CLI) ForClean() clean.Containers { return homeContainers{c} }

func (h homeContainers) List(ctx context.Context) ([]driver.Machine, error) {
	out, err := h.run(ctx, "ps", "-a", "--filter", "label="+spec.LabelHome+"="+spec.HomeID(h.Home), "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var ms []driver.Machine
	for _, n := range strings.Fields(string(out)) {
		o, err := h.run(ctx, "inspect", "--type", "container", n)
		if err != nil {
			continue
		}
		var is []inspect
		if json.Unmarshal(o, &is) == nil && len(is) > 0 {
			ms = append(ms, is[0].machine())
		}
	}
	return ms, nil
}
