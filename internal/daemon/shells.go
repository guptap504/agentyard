package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/spec"
)

// A machine's own shells: the user's login shell, in their home folder,
// outside any sandbox. They're no agent's. They're windows of one session of
// agentyard's Rex server, which goes on when the app closes and the daemon
// restarts, and is found again by its label.
//
// Only the user gets to them: over the control socket, or from the machine
// they work at, which dials this one. No agent has a way to, no MCP tool
// names the session, and it's in no agent's tabs or ports. What's on their
// screens is never read, logged or kept: agentyard only asks Rex which
// program is in front, and in which folder.

// shells guards the session: it's made with its first shell and ended with
// its last, so that none that's empty keeps a newer Rex from being used.
type shells struct {
	mu       sync.Mutex
	followed map[string]bool // by session: followShells runs
}

var errShellEnded = errors.New("the shell ended as soon as it started: see that your account's login shell works there")

// MachineShells lists, opens or closes shells of this machine, or of one it
// dials (control.MachineSheller).
func (d *Daemon) MachineShells(ctx context.Context, p control.MachineShellsParams) (control.MachineShells, error) {
	host := p.Host
	if host == "" || host == d.Broker.Mesh().SelfName() {
		return d.machineShells(ctx, p)
	}
	h := d.Broker.Mesh().Host(host)
	switch {
	case h == nil:
		return control.MachineShells{}, fmt.Errorf("mesh.yaml has no host named %s", host)
	case !h.Dials():
		return control.MachineShells{}, fmt.Errorf("%s dials this computer, and only the one that dials opens a terminal on the other", host)
	}
	p.Host = ""
	var r control.MachineShells
	if err := d.control(ctx, host, control.MethodMachineShells, p, &r); err != nil {
		return r, olderShells(host, err)
	}
	r.Host = host
	return r, nil
}

// olderShells is err, or for a machine from before these shells what to do.
func olderShells(host string, err error) error {
	if strings.Contains(err.Error(), "unknown control method") {
		return fmt.Errorf("%s's agentyard is older than this one and opens no terminal from here: update it on its page", host)
	}
	return err
}

// shellsFromLink is MachineShells for the user of host, which dials this
// machine: the link takes it from no other.
func (d *Daemon) shellsFromLink(ctx context.Context, host string, params json.RawMessage) (control.MachineShells, error) {
	var p control.MachineShellsParams
	if err := json.Unmarshal(params, &p); err != nil {
		return control.MachineShells{}, err
	}
	if p.Host != "" {
		return control.MachineShells{}, errors.New("a terminal asked for from another host is on this one")
	}
	if p.Action == control.ShellsOpen {
		d.log.Info("links: "+host+"'s user opens a shell here", "host", host)
	}
	return d.machineShells(ctx, p)
}

func (d *Daemon) machineShells(ctx context.Context, p control.MachineShellsParams) (control.MachineShells, error) {
	d.shells.mu.Lock()
	defer d.shells.mu.Unlock()
	inst, err := d.rex.Instance(ctx)
	if err != nil {
		return control.MachineShells{}, fmt.Errorf("agentyard's Rex server doesn't answer: %w", err)
	}
	r := control.MachineShells{Session: rexhome.ShellsSession + inst, RexServer: cmp.Or(d.rexEndpoint(ctx), d.rexAddr)}
	sid, _, err := d.rex.FindSession(ctx, r.Session)
	if err != nil {
		return r, err
	}
	d.oldShells(ctx, sid)
	var wins []driver.Window
	if sid != "" {
		if wins, err = d.rex.Layout(ctx, sid); err != nil && !errors.Is(err, driver.ErrNoBlock) {
			return r, err
		}
	}
	switch p.Action {
	case control.ShellsList:
	case control.ShellsOpen:
		b, err := d.openShell(ctx, r.Session, sid, wins)
		if err != nil {
			return r, fmt.Errorf("opening a shell: %w", err)
		}
		sid = b.SessionID
		d.followShells(sid)
		if wins, err = d.rex.Layout(ctx, sid); err != nil && !errors.Is(err, driver.ErrNoBlock) {
			return r, err
		}
		if !slices.ContainsFunc(wins, func(w driver.Window) bool { return w.ID == b.Window }) {
			d.endIfEmpty(ctx, sid, len(wins))
			return r, errShellEnded
		}
		r.Opened = b.Window
		d.log.Info("the user opened a shell of this machine's", "window", b.Window)
	case control.ShellsClose:
		if i := slices.IndexFunc(wins, func(w driver.Window) bool { return w.ID == p.Window }); i >= 0 { // else it's closed already
			for _, b := range wins[i].Blocks {
				if err := d.rex.CloseBlock(ctx, sid, b); err != nil {
					return r, fmt.Errorf("closing the shell: %w", err)
				}
			}
			wins = slices.Delete(wins, i, i+1)
			d.log.Info("the user closed a shell of this machine's", "window", p.Window)
		}
	default:
		return r, fmt.Errorf("unknown shells action %q", p.Action)
	}
	r.Shells = d.namedShells(ctx, sid, wins)
	if !d.endIfEmpty(ctx, sid, len(r.Shells)) {
		r.SessionID = sid
	}
	return r, nil
}

// openShell runs the user's login shell in a window of its own, which goes
// once the shell ends.
func (d *Daemon) openShell(ctx context.Context, label, sid string, wins []driver.Window) (driver.Block, error) {
	name := ""
	for i := 1; name == ""; i++ {
		n := "shell"
		if i > 1 {
			n = fmt.Sprintf("shell %d", i)
		}
		if !slices.ContainsFunc(wins, func(w driver.Window) bool { return w.Label == n }) {
			name = n
		}
	}
	run := append([]string{"--json", "--cwd", d.o.UserHome, "--"}, spec.HostExec(d.o.UserHome, nil)...)
	if sid == "" {
		return d.rex.NewSession(ctx, append([]string{"rex", "new", label, "--window", name}, run...))
	}
	b, err := d.rex.NewWindow(ctx, append([]string{"rex", "window", "new", "-s", label, name}, run...))
	if errors.Is(err, driver.ErrWindowGone) {
		err = errShellEnded
	}
	return b, err
}

// namedShells are the windows with what runs in each. One that can't be told
// of, as its shell is about to start, has its label. One whose shell has ended
// is closed and left out: Rex keeps the window of a program that fails at once.
func (d *Daemon) namedShells(ctx context.Context, sid string, wins []driver.Window) []control.MachineShell {
	out := make([]control.MachineShell, len(wins))
	ended := make([]bool, len(wins))
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	few := make(chan struct{}, 6)
	for i, w := range wins {
		out[i] = control.MachineShell{Window: w.ID, Label: w.Label}
		if len(w.Blocks) == 0 {
			continue
		}
		wg.Go(func() {
			few <- struct{}{}
			defer func() { <-few }()
			p, err := d.rex.Process(ctx, sid, w.Blocks[0])
			switch {
			case err != nil:
				ended[i] = errors.Is(err, driver.ErrNoBlock)
				return
			case p.Exited && len(w.Blocks) == 1:
				ended[i] = d.rex.CloseBlock(ctx, sid, w.Blocks[0]) == nil
				return
			}
			if !p.ForegroundSelf {
				out[i].Program = p.Foreground
			}
			if p.Dir != "" && !sameDir(p.Dir, d.o.UserHome) {
				out[i].Dir = p.Dir
			}
		})
	}
	wg.Wait()
	left := []control.MachineShell{}
	for i, s := range out {
		if !ended[i] {
			left = append(left, s)
		}
	}
	return left
}

func sameDir(a, b string) bool {
	if r, err := filepath.EvalSymlinks(b); err == nil && filepath.Clean(a) == r {
		return true
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// endIfEmpty ends the session if it has no shell left, and says so.
func (d *Daemon) endIfEmpty(ctx context.Context, sid string, left int) bool {
	if left > 0 {
		return false
	}
	if sid != "" {
		if err := d.rex.DestroySession(ctx, sid); err != nil {
			d.log.Debug("ending the session of this machine's shells", "error", err.Error())
		}
	}
	return true
}

// followShells ends the session once its last shell has exited by itself, with
// nobody looking.
func (d *Daemon) followShells(sid string) {
	if d.shells.followed[sid] {
		return
	}
	if d.shells.followed == nil {
		d.shells.followed = map[string]bool{}
	}
	d.shells.followed[sid] = true
	ctx, cancel := context.WithCancel(d.ctx)
	changed := make(chan struct{}, 1)
	look := func(e driver.Event) {
		switch e.Kind {
		case driver.EventWindowClosed, driver.EventBlockClosed, driver.EventChildExited, driver.EventServerRestarted:
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	}
	crash.Go(func() {
		defer cancel()
		defer func() {
			d.shells.mu.Lock()
			defer d.shells.mu.Unlock()
			delete(d.shells.followed, sid)
		}()
		stop, err := d.rex.Watch(ctx, sid, look)
		if err != nil {
			return // gone already, or its end is seen at the next look
		}
		defer stop()
		if stop, err := d.rex.WatchServer(ctx, look); err == nil {
			defer stop()
		}
		for d.shellsLeft(ctx, sid) { // also at first: one may have ended before the watch began
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
		}
	})
}

// shellsLeft says whether the session still has shells; with none it's ended.
func (d *Daemon) shellsLeft(ctx context.Context, sid string) bool {
	r, err := d.machineShells(ctx, control.MachineShellsParams{Action: control.ShellsList})
	return err != nil || r.SessionID == sid // an error: the server is away, and it's looked at once more as it's back
}

// oldShells ends the sessions of shells but keep ("" for all): a Rex server
// that starts again has the windows of the one before it, without what ran in
// them.
func (d *Daemon) oldShells(ctx context.Context, keep string) {
	rd, ok := d.rex.(interface {
		Labelled(ctx context.Context, prefix string) ([]string, error)
	})
	if !ok {
		return
	}
	ids, _ := rd.Labelled(ctx, rexhome.ShellsSession)
	for _, id := range ids {
		if id != keep {
			_ = d.rex.DestroySession(ctx, id)
		}
	}
}

// findShells takes up the shells that go on from before this daemon.
func (d *Daemon) findShells(ctx context.Context) {
	r, err := d.MachineShells(ctx, control.MachineShellsParams{Action: control.ShellsList})
	if err != nil || r.SessionID == "" {
		return
	}
	d.shells.mu.Lock()
	defer d.shells.mu.Unlock()
	d.followShells(r.SessionID)
}

var _ control.MachineSheller = (*Daemon)(nil)
