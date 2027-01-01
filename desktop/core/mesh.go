package core

// The mesh's own things: tasks, adding projects, settings, peers and other
// machines. The request and answer types are internal/ui's, by the names
// below, so features needn't import it beside a package called ui.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sshagent"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

type (
	LogLine             = ui.LogLine
	Settings            = ui.Settings
	Subagent            = config.SubagentFields
	Mount               = ui.Mount
	MCPServer           = ui.MCPServer
	Machine             = ui.Machine
	Sandbox             = ui.Sandbox
	Upgrade             = ui.Upgrade
	Login               = ui.Login
	Choice              = ui.Choice
	Host                = ui.Host
	HostRemoval         = ui.HostRemoval
	RemovedAgent        = ui.RemovedAgent
	RemovedSandbox      = ui.RemovedSandbox
	OtherSpace          = ui.OtherSpace
	SSHTarget           = ui.SSHTarget
	Dirs                = ui.Dirs
	Dir                 = ui.Dir
	AddRequest          = ui.AddRequest
	RepoReview          = spec.RepoReview
	RepoChange          = spec.RepoChange
	OrchestratorRequest = ui.OrchestratorRequest
	SSHStatus           = sshagent.Status
	Toolchain           = detect.Found
	Task                = wire.Task
	Removal             = ui.Removal
	Purge               = ui.Purge
	Terminals           = wire.Terminals
)

// Log is audit entries after id (0: the latest limit), oldest first.
func (c *Core) Log(after int64, limit int) ([]LogLine, error) { return c.b.Log(c.ctx, after, limit) }

// ---- tasks and emergencies (trace "" = every trace)

func (c *Core) Accept(task string) error { defer c.forceRefresh(); return c.b.Accept(c.ctx, task) }
func (c *Core) Defer(task string) error  { defer c.forceRefresh(); return c.b.Defer(c.ctx, task) }
func (c *Core) SendNow(task string) (note string, err error) {
	defer c.forceRefresh()
	return c.b.SendNow(c.ctx, task)
}
func (c *Core) Approve(task string) error { defer c.forceRefresh(); return c.b.Approve(c.ctx, task) }
func (c *Core) Deny(task string) error    { defer c.forceRefresh(); return c.b.Deny(c.ctx, task) }

func (c *Core) Pause(trace string) ([]string, error) {
	defer c.forceRefresh()
	return c.b.Pause(c.ctx, trace)
}

func (c *Core) Resume(trace string) ([]string, error) {
	defer c.forceRefresh()
	return c.b.Resume(c.ctx, trace)
}

func (c *Core) Kill(trace string) ([]string, error) {
	defer c.forceRefresh()
	return c.b.Kill(c.ctx, trace)
}

// Task is one task in full: its whole message and reply.
func (c *Core) Task(id string) (Task, error) { return c.b.Task(c.ctx, id) }

// Forget removes finished tasks from Messages (none: every finished one);
// kept says why some stayed.
func (c *Core) Forget(ids ...string) (removed, kept []string, err error) {
	defer c.forceRefresh()
	return c.b.Forget(c.ctx, ids)
}

// Send gives a running agent a task from you; its reply shows in Messages.
func (c *Core) Send(to, message string) (Task, error) {
	defer c.forceRefresh()
	return c.b.Send(c.ctx, to, message)
}

// ---- adding and setting up

// Toolchains are the ones a folder's files show it uses (go.mod: Go…), on a
// machine ("" = this one).
func (c *Core) Toolchains(host, path string) ([]Toolchain, error) {
	return c.b.Toolchains(c.ctx, host, path)
}

// Dirs are a folder's subfolders on a machine ("" = this one; path "" = the
// home folder), to pick a project folder there.
func (c *Core) Dirs(host, path string) (Dirs, error) { return c.b.Dirs(c.ctx, host, path) }

// AddPlan is what adding a project will write. Token names it for Add.
type AddPlan struct {
	Token string
	ui.AddPlan
}

// PlanAdd works out what adding a folder writes (detecting its toolchain).
// It writes nothing; Add(plan.Token) does.
func (c *Core) PlanAdd(req AddRequest) (AddPlan, error) {
	p, err := c.b.PlanAdd(c.ctx, req)
	if err != nil {
		return AddPlan{}, err
	}
	tok := "p" + strconv.FormatInt(c.next.Add(1), 10)
	c.mu.Lock()
	if len(c.plans) > 50 { // looked at and left
		clear(c.plans)
	}
	c.plans[tok] = p
	c.mu.Unlock()
	return AddPlan{Token: tok, AddPlan: p}, nil
}

// Add writes a planned project into mesh.yaml.
func (c *Core) Add(token string) error {
	c.mu.Lock()
	p, ok := c.plans[token]
	c.mu.Unlock()
	if !ok {
		return errors.New("that plan is gone: work it out again")
	}
	defer c.forceRefresh()
	if err := c.b.Add(c.ctx, p); err != nil {
		return err // the plan stays, to try again
	}
	c.mu.Lock()
	delete(c.plans, token)
	c.mu.Unlock()
	return nil
}

// AddOrchestrator adds an orchestrator and starts it.
func (c *Core) AddOrchestrator(req OrchestratorRequest) error {
	defer c.forceRefresh()
	return c.b.AddOrchestrator(c.ctx, req)
}

// Machine is what a machine offers an agent ("" = this one): isolation
// levels, logins, harnesses and models, for the setup forms.
func (c *Core) Machine(host string) (Machine, error) { return c.b.Machine(c.ctx, host) }

// Models asks harness on host ("" = this machine) which models it can use
// now, with the login there: the model picker's last choice.
func (c *Core) Models(host, harness string) ([]Choice, error) {
	return c.b.Models(c.ctx, host, harness)
}

// InstallVersion gets version of harness ("": the newest that works) onto
// host ("" = this machine) before an agent there needs it; say gets how far
// it is, on another goroutine.
func (c *Core) InstallVersion(host, harness, version string, say func(string)) error {
	ctx, cancel := c.call(30 * time.Minute)
	defer cancel()
	defer c.forceRefresh()
	crash.Go(func() {
		for c.sleep(2*time.Second, nil); ctx.Err() == nil; c.sleep(2*time.Second, nil) {
			m, err := c.b.Machine(ctx, host)
			if err != nil {
				continue // the link may be down for a moment
			}
			for _, v := range slices.Concat(m.Versions, m.Available) {
				if v.Harness == harness && v.Doing != "" && ctx.Err() == nil {
					say(v.Doing)
				}
			}
		}
	})
	return c.b.InstallVersion(ctx, host, harness, version)
}

// RemoveVersion removes harness, which no agent uses, from host.
func (c *Core) RemoveVersion(host, harness string) error {
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	defer c.forceRefresh()
	return c.b.RemoveVersion(ctx, host, harness)
}

// CheckVersions has host ("" = this machine) look for newer versions of its
// agents' harnesses now and try them, and returns how that ended.
func (c *Core) CheckVersions(host string) ([]versions.Status, error) {
	ctx, cancel := c.call(30 * time.Minute)
	defer cancel()
	if err := c.b.CheckVersions(ctx, host); err != nil {
		return nil, err
	}
	for {
		m, err := c.b.Machine(ctx, host)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(m.Versions, func(v versions.Status) bool { return v.State == versions.Checking }) {
			c.forceRefresh()
			return m.Versions, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// UseVersion has the agents of host ("" = this machine) stay on version of
// harness from their next start ("": follow the newest that works).
func (c *Core) UseVersion(host, harness, version string) error {
	ctx, cancel := c.call(30 * time.Second)
	defer cancel()
	err := c.b.UseVersion(ctx, host, harness, version)
	c.forceRefresh()
	return err
}

// InstallBrowser downloads the browser pane's engine onto this machine and
// checks that it works here, unless that was done; say (or nil) gets each
// step in plain words, on another goroutine. It ends with ctx, or the app.
func (c *Core) InstallBrowser(ctx context.Context, say func(string)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.ctx, cancel)()
	defer c.forceRefresh() // Machines has its version now
	return c.b.InstallBrowser(ctx, say)
}

// Browse has do do the agents' browser tools from now on, each call in a
// goroutine of its own.
func (c *Core) Browse(do func(context.Context, wire.BrowseCall) wire.BrowseAnswer) {
	crash.Go(func() {
		for c.ctx.Err() == nil {
			_ = c.b.Browse(c.ctx, do) // the daemon went, or isn't there yet
			c.sleep(c.every.eventsRetry, nil)
		}
	})
}

// BrowserInstalled is the engine to start the browser with now: its folder,
// which holds browsercheck.Framework, and its version. It reads the disk,
// but is quick enough for the UI goroutine.
func (c *Core) BrowserInstalled() (dir, version string, ok bool) { return c.b.BrowserInstalled() }

// Fallback is what the forms offer while (or if) a machine can't say, from
// memory.
func (c *Core) Fallback() Machine { return cli.FallbackMachine() }

// HarnessChoices are the harnesses agentyard knows, installed or not.
func HarnessChoices() []Choice { return cli.FallbackMachine().Harnesses }

// ForwardLogin has agents on a host use this machine's logins where it has
// none of its own, or stops it.
func (c *Core) ForwardLogin(host string, on bool) error { return c.b.ForwardLogin(host, on) }

// DefaultIsolation chooses what agents on a machine ("" this one) run in whose
// own settings don't say, from their next start: "" is its best.
func (c *Core) DefaultIsolation(host, isolation string) error {
	ctx, cancel := c.call(30 * time.Second)
	defer cancel()
	return c.b.DefaultIsolation(ctx, host, isolation)
}

// UseLogins has agents on a host use this machine's logins, not those of the
// other computer that lends it its own (Login.LentBy).
func (c *Core) UseLogins(host string) error {
	ctx, cancel := c.call(30 * time.Second)
	defer cancel()
	return c.b.UseLogins(ctx, host)
}

func (c *Core) Settings(agent string) (Settings, error) { return c.b.Settings(agent) }

func (c *Core) SaveSettings(agent string, s Settings) error {
	defer c.forceRefresh()
	return c.b.SaveSettings(agent, s)
}

// Subagent is what the subagent at an address (web/review) has of its own: ""
// where it follows its agent. SaveSubagent writes it, for a new one with add.
func (c *Core) Subagent(agent string) (Subagent, error) { return c.b.Subagent(agent) }

func (c *Core) SaveSubagent(agent string, x Subagent, add bool) error {
	defer c.forceRefresh()
	return c.b.SaveSubagent(agent, x, add)
}

// SSHStatus is host's ("" this machine's) SSH agent and its keys, and
// whether hosts have known host keys: for an agent's SSH setting.
func (c *Core) SSHStatus(host string, hosts []string) (*SSHStatus, error) {
	return c.b.SSHStatus(c.ctx, host, hosts)
}

// Peer lets a and b message each other (oneWay: only a → b).
func (c *Core) Peer(a, b string, oneWay bool) error {
	defer c.forceRefresh()
	return c.b.Peer(a, b, oneWay)
}

func (c *Core) Unpeer(a, b string, oneWay bool) error {
	defer c.forceRefresh()
	return c.b.Unpeer(a, b, oneWay)
}

// AllowLinks has another machine allow links between its agents and this
// one's, which it knows as self.
func (c *Core) AllowLinks(host, self string, links [][2]string) error {
	defer c.forceRefresh()
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	return c.b.AllowLinks(ctx, host, self, links)
}

// ---- machines

// OwnAgentyard is ui.OwnAgentyard.
const OwnAgentyard = ui.OwnAgentyard

// Hosts are the other machines in mesh.yaml.
func (c *Core) Hosts() ([]Host, error) { return c.b.Hosts() }

// SSHTargets are the servers named in ~/.ssh/config, to choose from.
func (c *Core) SSHTargets() []SSHTarget { return c.b.SSHTargets() }

// AddHost sets up another machine over ssh, as the user there, and adds it
// to mesh.yaml (agentyard host add); again for one that's there updates it.
// Each step goes out as HostProgress as it happens. Ending ctx stops it.
// space is where agentyard goes there (HostRequest.Space).
func (c *Core) AddHost(ctx context.Context, name, target string, sshArgs []string, space string) (Machine, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.ctx, cancel)() // the app closing stops it too
	m, err := c.b.AddHost(ctx, ui.HostRequest{Name: name, Target: target, SSHArgs: sshArgs, Space: space}, func(e progress.Event) {
		c.emit(HostProgress{name, e})
	})
	c.forceRefresh()
	return m, err
}

// RemoveHost deletes this computer's space on a machine with all that's in
// it, and takes the machine out of mesh.yaml; here is only the latter, for one
// that can't be reached. Each step goes out as HostProgress.
func (c *Core) RemoveHost(name string, here bool) ([]string, error) {
	defer c.forceRefresh()
	return c.b.RemoveHost(c.ctx, name, here, func(e progress.Event) { c.emit(HostProgress{name, e}) })
}

// HostRemoval says what RemoveHost would delete. It asks the machine.
func (c *Core) HostRemoval(ctx context.Context, name string) (HostRemoval, error) {
	return c.b.HostRemoval(ctx, name)
}
