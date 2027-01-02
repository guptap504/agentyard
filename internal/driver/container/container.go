// Package container is the driver for isolation: devcontainer (P17):
// driver.VM and the template builder's runner over Docker or Podman, the
// devcontainer CLI for creates, and the relay that gives each running
// container its hooks, egress and ports (package relay).
//
// The relay is the daemon's: `<engine> exec -i -u root <container>
// agentyard guest relay` with yamux on its stdio. Machine, Start and the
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

	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/relay"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/userns"
)

// CLI drives one engine.
type CLI struct {
	Home   string
	Engine string // the docker or podman binary
	// Node and Script run the devcontainer CLI (setup installs it; Use has
	// another version of it used).
	Node, Script string
	tool         sync.Mutex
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

// Egress is the daemon's swap proxy, as the relay serves it.
type Egress = relay.Egress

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

func (c *CLI) log() *slog.Logger {
	if c.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Log
}

// Use has the next containers made with this devcontainer CLI.
func (c *CLI) Use(node, script string) {
	c.tool.Lock()
	defer c.tool.Unlock()
	c.Node, c.Script = node, script
}

// run runs the engine, returning stdout; an error carries stderr's gist.
func (c *CLI) run(ctx context.Context, args ...string) ([]byte, error) {
	return c.runArgv(ctx, append([]string{c.Engine}, args...), nil)
}

func (c *CLI) runArgv(ctx context.Context, argv []string, line func(string)) ([]byte, error) {
	if len(argv) > 0 && argv[0] == "devcontainer" {
		c.tool.Lock()
		node, script := c.Node, c.Script
		c.tool.Unlock()
		if node == "" || script == "" {
			return nil, errors.New("the devcontainer CLI isn't installed: run agentyard setup (it needs Node.js and npm)")
		}
		argv = append([]string{node, script}, argv[1:]...)
	}
	cmd := sys.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = 10 * time.Second // the docker commands devcontainer runs outlive it, and hold its output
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
// relay from the daemon's driver (after a daemon restart, the first look
// brings it back).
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
	if m.Running && c.Egress != nil && m.Labels[spec.LabelHome] == spec.HomeID(c.Home) {
		c.ensureRelay(name, m.Labels[spec.LabelAgent])
	}
	return m, nil
}

// List is every container agentyard made, of any home.
func (c *CLI) List(ctx context.Context) ([]driver.Machine, error) {
	out, err := c.run(ctx, "ps", "-a", "--filter", "label="+spec.LabelAgent, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var ms []driver.Machine
	for n := range strings.FieldsSeq(string(out)) {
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
	if err := share(ctx, readShared(filepath.Dir(cfg))); err != nil {
		return err
	}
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
	for l := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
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
	agent, err := c.StartAlone(ctx, name)
	if err != nil {
		return err
	}
	return c.ensureRelay(name, agent).Wait(ctx, name, 20*time.Second)
}

// StartAlone starts a container without its relay, and returns its agent.
func (c *CLI) StartAlone(ctx context.Context, name string) (agent string, err error) {
	out, err := c.run(ctx, "inspect", "--type", "container", "--format", "{{index .Config.Labels \""+spec.LabelAgent+"\"}}", name)
	if err != nil {
		return "", err
	}
	if agent = strings.TrimSpace(string(out)); agent != "" {
		// Rootless Docker: what came into its folders since is shared too.
		if err := share(ctx, readShared(spec.ContainerDir(c.Home, agent))); err != nil {
			return "", err
		}
	}
	_, err = c.run(ctx, "start", name)
	return agent, err
}

// share gives a rootless Docker agent's uid its folders (sh nil: none).
func share(ctx context.Context, sh *spec.Shared) error {
	if sh == nil {
		return nil
	}
	start := time.Now()
	for _, d := range sh.Dirs {
		if err := os.MkdirAll(d.Path, 0o755); err != nil {
			return err
		}
		if err := userns.Share(d.Path, sh.UID, d.Write); err != nil {
			return err
		}
	}
	progress.From(ctx).Info(progress.StepVM, fmt.Sprintf("shared its folders with uid %d, the agent under rootless Docker (ACLs)  %s", sh.UID, time.Since(start).Round(time.Millisecond)), map[string]any{"uid": sh.UID})
	return nil
}

func (c *CLI) Stop(ctx context.Context, name string) error {
	c.stopRelay(name)
	agent := c.agentOf(ctx, name)
	_, err := c.run(ctx, "stop", "-t", "10", name)
	if err != nil && noSuch(err) {
		err = nil
	}
	if err == nil {
		err = c.giveBack(ctx, agent)
	}
	return err
}

func (c *CLI) Delete(ctx context.Context, name string) error {
	c.stopRelay(name)
	agent := c.agentOf(ctx, name)
	_, err := c.run(ctx, "rm", "-f", name)
	if err != nil && noSuch(err) {
		err = nil
	}
	if err == nil {
		err = c.giveBack(ctx, agent)
	}
	return err
}

// agentOf is a container's agent, from its label ("" if it has none).
func (c *CLI) agentOf(ctx context.Context, name string) string {
	out, err := c.run(ctx, "inspect", "--type", "container", "--format", "{{index .Config.Labels \""+spec.LabelAgent+"\"}}", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// giveBack gives a stopped agent's files back to this user, under
// rootless Docker (nothing otherwise).
func (c *CLI) giveBack(ctx context.Context, agent string) error {
	if agent == "" {
		return nil
	}
	sh := readShared(spec.ContainerDir(c.Home, agent))
	if sh == nil {
		return nil
	}
	var dirs []string
	for _, d := range sh.Dirs {
		if d.Write {
			dirs = append(dirs, d.Path)
		}
	}
	return userns.Reclaim(ctx, dirs)
}

// readShared is a container's share.json (nil: nothing is shared).
func readShared(dir string) *spec.Shared {
	b, err := os.ReadFile(filepath.Join(dir, "share.json"))
	if err != nil {
		return nil
	}
	var sh spec.Shared
	if json.Unmarshal(b, &sh) != nil || sh.UID <= 0 {
		return nil
	}
	return &sh
}

// Exec runs a command in a running container, as agent.
func (c *CLI) Exec(ctx context.Context, name string, argv []string) error {
	_, err := c.run(ctx, append([]string{"exec", "-u", "agent", name}, argv...)...)
	return err
}

// sup is the relay supervisor, made on first use.
func (c *CLI) sup() *relay.Supervisor {
	c.once.Do(func() {
		c.relays = &relay.Supervisor{
			Cmd: func(ctx context.Context, cfg spec.Relay) *exec.Cmd {
				return sys.CommandContext(ctx, c.Engine, "exec", "-i", "-u", "root", cfg.Container,
					spec.GuestMount+"/agentyard", "guest", "relay", "--proxy-port", fmt.Sprint(cfg.ProxyPort))
			},
			Probe: func(ctx context.Context, cfg spec.Relay) error {
				_, err := c.run(ctx, "exec", "-u", "agent", cfg.Container, "test", "-S", "/run/agentyard.sock")
				return err
			},
			Running: func(ctx context.Context, name string) bool {
				out, err := c.run(ctx, "inspect", "--type", "container", "--format", "{{.State.Running}}", name)
				return err == nil && strings.TrimSpace(string(out)) == "true"
			},
			Config: func(agent string) (spec.Relay, error) { return readRelay(c.Home, agent) },
			Egress: c.Egress, Log: c.log(), Ctx: c.Ctx, OnPorts: c.news.Send,
		}
	})
	return c.relays
}

func (c *CLI) ensureRelay(name, agent string) *relay.Proc { return c.sup().Ensure(name, agent) }

func (c *CLI) stopRelay(name string) { c.sup().Stop(name) }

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
	for n := range strings.FieldsSeq(string(out)) {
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
	for tag := range strings.FieldsSeq(string(out)) {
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

// DropOld removes the images rebuilds of this home's templates replaced.
// The engine keeps one a container was made from.
func (c *CLI) DropOld(ctx context.Context, _ spec.TemplatePlan) (held bool, err error) {
	out, err := c.run(ctx, "images", "-q", "--no-trunc", "--filter", "dangling=true", "--filter", "label="+spec.LabelHome+"="+spec.HomeID(c.Home))
	if err != nil {
		return false, err
	}
	for id := range strings.FieldsSeq(string(out)) {
		_, _ = c.run(ctx, "rmi", id)
	}
	return false, nil
}

// List is only this home's containers, for clean: another home's are
// neither listed nor touched.
var _ clean.Containers = (*homeContainers)(nil)

type homeContainers struct{ *CLI }

// ForClean is the CLI as clean sees it: only this home's containers.
func (c *CLI) ForClean() clean.Containers { return homeContainers{c} }

func (homeContainers) Kinds() (string, string) { return clean.KindContainer, clean.KindImage }

func (h homeContainers) List(ctx context.Context) ([]driver.Machine, error) {
	out, err := h.run(ctx, "ps", "-a", "--filter", "label="+spec.LabelHome+"="+spec.HomeID(h.Home), "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var ms []driver.Machine
	for n := range strings.FieldsSeq(string(out)) {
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
