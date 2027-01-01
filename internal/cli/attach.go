package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/guptap504/agentyard/internal/attachui"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/ui"
)

// runAttach is `agentyard attach <project> [--window W] [--shell]
// [--read-only] [--detach-key K] [--prefix-key K]`: the agent's window in
// this terminal, as tmux attach shows a session, without Rex.app (P12).
// The agent starts first if it's stopped. Rex keeps running the session;
// detaching (ctrl-\) leaves it exactly as it was.
//
// While attached, the prefix (ctrl-]) and a key switch to another window
// of the agent, another agent, a new shell, or the go-to picker, without
// detaching (attachui.AttachKeys).
func runAttach(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("attach", `attach [--window W | --shell] [--read-only] [--detach-key ctrl-\] [--prefix-key ctrl-]] [--home DIR] <project>`, env)
	window := fs.String("window", "", "the window to show, by label or Rex ID (default: the agent's)")
	shell := fs.Bool("shell", false, "open a new shell window in the agent's VM and show it (as agentyard shell does, in this terminal)")
	readOnly := fs.Bool("read-only", false, "watch only: take no keys but the detach and prefix keys, leave the size alone")
	detachKey := fs.String("detach-key", `ctrl-\`, "the key that detaches: ctrl-<key>")
	prefixKey := fs.String("prefix-key", "ctrl-]", "the key before a switch key (n/p window, j/k agent, c shell, g go to; twice types it): ctrl-<key>, or none")
	home := fs.String("home", "", "the agentyard home (default $AGENTYARD_HOME, else ~/.agentyard); other hosts use it over ssh")
	var pf progressFlags
	pf.register(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usagef(`usage: agentyard attach <project> [--window W | --shell] [--read-only] [--detach-key ctrl-\] [--prefix-key ctrl-]]`)
	}
	if *shell && *window != "" {
		return usagef("attach: --shell opens a new window; --window picks one: not both")
	}
	key, err := rexattach.ParseDetachKey(*detachKey)
	if err != nil {
		return usagef("%v", err)
	}
	var prefix rexattach.DetachKey
	if p := strings.ToLower(*prefixKey); p != "none" && p != "off" && p != "" {
		if prefix, err = rexattach.ParseDetachKey(*prefixKey); err != nil {
			return usagef("prefix: %v", err)
		}
		if prefix.Name == key.Name {
			return usagef("the prefix key and the detach key are both %s: pick another (--prefix-key ctrl-<key>, or none)", key.Name)
		}
	}
	if *home != "" {
		get := env.Getenv
		env.Getenv = func(k string) string {
			if k == "AGENTYARD_HOME" {
				return *home
			}
			return get(k)
		}
	}
	in, out, ok := env.terminal()
	if !ok {
		return errors.New("attach needs a terminal: run it in kitty, Ghostty, iTerm… (to read a screen from a script: rex capture)")
	}
	agent := pos[0]
	if err := env.checkAgents(agent); err != nil {
		return err
	}
	lc, src, err := env.daemon(ctx)
	if err != nil {
		return err
	}
	winch := make(chan os.Signal, 1)
	notifyResize(winch)
	resized := make(chan struct{}, 1)
	go func() {
		for range winch {
			select {
			case resized <- struct{}{}:
			default:
			}
		}
	}()
	defer func() { signal.Stop(winch); close(winch) }()
	n := &attachNav{
		env: env, lc: lc, src: src, pf: pf, in: in, out: out,
		detach: key, prefix: prefix, readOnly: *readOnly, resized: resized,
		size: func() (int, int, error) { return term.GetSize(int(out.Fd())) },
		raw: func() (func(), error) {
			old, err := term.MakeRaw(int(in.Fd()))
			if err != nil {
				return nil, fmt.Errorf("attach: %w", err)
			}
			return func() { term.Restore(int(in.Fd()), old) }, nil
		},
	}
	_, err = n.run(ctx, attachui.Spot{Agent: agent, Window: *window}, *shell)
	return err
}

// attachNav is one agentyard attach: an attach, and every switch the user
// makes from it with the prefix keys, until they detach.
type attachNav struct {
	env      Env
	lc       lifecycler
	src      registry.Source
	pf       progressFlags
	in       io.Reader
	out      io.Writer
	raw      func() (restore func(), err error) // the terminal in raw mode
	size     func() (int, int, error)
	resized  <-chan struct{}
	detach   rexattach.DetachKey
	prefix   rexattach.DetachKey // no Name: no switch keys
	readOnly bool

	rex  string // the daemon's Rex server, once asked
	sess map[string]control.OpenResult
}

// session is the agent's Rex session, the agent started first if it's
// stopped (with its progress on the terminal).
func (n *attachNav) session(ctx context.Context, agent string) (control.OpenResult, error) {
	if res, ok := n.sess[agent]; ok {
		return res, nil
	}
	res, _, err := openAgent(ctx, n.env, n.lc, n.src, agent, n.pf)
	if err != nil {
		return res, err
	}
	if res.RemoteHost == "" && res.RexServer == "" { // an older daemon: its own server
		if n.rex == "" {
			n.rex = n.env.daemonRex(ctx, n.src)
		}
		res.RexServer = n.rex
	}
	if n.sess == nil {
		n.sess = map[string]control.OpenResult{}
	}
	n.sess[agent] = res
	return res, nil
}

func (n *attachNav) look(ctx context.Context, o rexattach.LookOptions) (rexattach.Peek, error) {
	o.Version = Version
	if n.env.Look != nil {
		return n.env.Look(ctx, o)
	}
	return rexattach.Look(ctx, o)
}

// windows lists the agent's windows, the agent's own first.
func (n *attachNav) windows(ctx context.Context, res control.OpenResult) []rexattach.Window {
	p, err := n.look(ctx, rexattach.LookOptions{Addr: res.RexServer, SessionID: res.SessionID, Session: res.Session})
	if err != nil {
		return nil
	}
	return p.Windows
}

// run attaches at a spot, then wherever the user switches to, until they
// detach or the window's program ends. It returns where they left.
func (n *attachNav) run(ctx context.Context, at attachui.Spot, shell bool) (attachui.Spot, error) {
	var last attachui.Spot
	note := ""
	first, retried := true, false
	for {
		res, err := n.session(ctx, at.Agent)
		if err != nil {
			return at, err
		}
		if res.RemoteHost != "" {
			return at, n.env.attachRemote(ctx, at.Agent, res.RemoteHost, at.Window, n.readOnly, n.detach.Name)
		}
		if shell {
			shell = false
			w, err := n.openShell(ctx, at.Agent)
			if err != nil {
				if first {
					return at, err
				}
				note = err.Error()
			} else {
				at.Window = w
			}
		}
		wins := n.windows(ctx, res)
		if at.Window == "" {
			at.Window = ownWindow(wins, res)
		}
		at.Window = resolveWindow(wins, at.Window, res.Windows)
		label, idx := at.Window, 0
		for i, w := range wins {
			if w.ID == at.Window {
				label, idx = w.Label, i+1
			}
		}
		if label == "" && len(res.Windows) > 0 {
			label = res.Windows[0]
		}
		title := fmt.Sprintf("agentyard: %s · %s", at.Agent, label)
		if len(wins) > 1 {
			title += fmt.Sprintf(" (%d/%d)", idx, len(wins))
		}
		title += " · " + n.detach.Name + " detaches"
		if n.prefix.Name != "" {
			title += " · " + n.prefix.Name + " then n/p window, j/k agent, g go to"
		}
		if note != "" {
			title = "agentyard: " + note + " · " + strings.TrimPrefix(title, "agentyard: ")
			note = ""
		}
		own := at.Window == ownWindow(wins, res) // the agent's own window
		r, err := n.attachOnce(ctx, at.Agent, res, at.Window, own, title, !first)
		if err != nil && !first && !retried {
			// The agent may have restarted since its session was read:
			// ask again, once.
			delete(n.sess, at.Agent)
			retried = true
			continue
		}
		first, retried = false, false
		if err != nil {
			return at, fmt.Errorf("%s: %w", at.Agent, err)
		}
		// Only a key ends an attach with an action, so its input loop is
		// done. An attach that ended any other way (the program exited)
		// may still be reading the terminal: the run ends there.
		if r.Action == "" || r.Action == attachui.ActDetach {
			if r.Detached || r.Action == attachui.ActDetach {
				fmt.Fprintf(n.env.Stderr, "%s: detached; the agent keeps running (agentyard attach %s to come back)\n", at.Agent, at.Agent)
			} else {
				fmt.Fprintf(n.env.Stderr, "%s: %s\n", at.Agent, r.Reason)
			}
			return at, nil
		}
		next, sh, why, err := n.navigate(ctx, r.Action, at, last)
		if err != nil {
			return at, err
		}
		if next.Agent == "" { // detach from the picker
			fmt.Fprintf(n.env.Stderr, "%s: detached; the agent keeps running (agentyard attach %s to come back)\n", at.Agent, at.Agent)
			return at, nil
		}
		note, shell = why, sh
		if next != at {
			last, at = at, next
		}
	}
}

// attachOnce is one attach, the terminal raw meanwhile. In the agent's own
// window (own), your keys are reported to the daemon: how it knows you're
// at the pane (it never reads the screen).
func (n *attachNav) attachOnce(ctx context.Context, agent string, res control.OpenResult, window string, own bool, title string, clear bool) (rexattach.Result, error) {
	restore, err := n.raw()
	if err != nil {
		return rexattach.Result{}, err
	}
	defer restore()
	attach := n.env.Attach
	if attach == nil {
		attach = rexattach.Attach
	}
	o := rexattach.Options{
		Addr: res.RexServer, SessionID: res.SessionID, Session: res.Session, Window: window,
		ReadOnly: n.readOnly, Detach: n.detach, Version: Version, Title: title, Clear: clear,
		In: n.in, Out: n.out, Resized: n.resized, Size: n.size,
	}
	if n.prefix.Name != "" {
		o.Prefix, o.Bind, o.PrefixTitle = n.prefix, attachui.AttachBindings(), attachui.PrefixTitle(n.prefix.Name)
	}
	if k, ok := n.src.(interface {
		Keys(ctx context.Context, p control.KeysParams) error
	}); ok && own && !n.readOnly {
		ty := rexattach.NewTyping(func(ended bool) {
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = k.Keys(c, control.KeysParams{Agent: agent, Ended: ended})
		}, 0)
		defer ty.Close()
		o.Typed = ty.Keys
	}
	return attach(ctx, o)
}

// ownWindow is the agent's own window: the one the daemon started it in,
// whatever else in the session has its label.
func ownWindow(wins []rexattach.Window, res control.OpenResult) string {
	if slices.ContainsFunc(wins, func(w rexattach.Window) bool { return w.ID == res.AgentWindow }) {
		return res.AgentWindow
	}
	return resolveWindow(wins, "", res.Windows)
}

// resolveWindow is the window to attach to, by ID: the one asked for (by
// ID or label), else the agent's own (labels lists the session's windows
// the daemon opened, the agent's first). Unknown windows are left as asked,
// for attach to say so.
func resolveWindow(wins []rexattach.Window, want string, labels []string) string {
	if want == "" {
		if len(labels) > 0 {
			want = labels[0]
		} else if len(wins) > 0 {
			return wins[0].ID
		}
	}
	for _, w := range wins {
		if w.ID == want {
			return w.ID
		}
	}
	for _, w := range wins {
		if w.Label == want {
			return w.ID
		}
	}
	return want
}

// openShell opens a new VM shell window in the agent's session (as
// agentyard shell --no-focus does) and returns its ID.
func (n *attachNav) openShell(ctx context.Context, agent string) (string, error) {
	sh, ok := n.src.(sheller)
	if !ok {
		return "", errors.New("this daemon can't open shells; restart it (agentyard down, then agentyard up)")
	}
	if err := n.env.checkOlder(ctx, n.src, false, agent); err != nil {
		return "", err
	}
	res, err := sh.Shell(ctx, control.ShellParams{Agent: agent, NoFocus: true})
	if err != nil {
		return "", fmt.Errorf("a shell in %s: %w", agent, err)
	}
	return res.WindowID, nil
}

// lookAgent reads an agent's windows: from the session attach already
// has for it, else from Rex (uiBackend.Look).
func (n *attachNav) lookAgent(ctx context.Context, b *uiBackend, agent, window string, lines int) (ui.Look, error) {
	res, ok := n.sess[agent]
	if !ok {
		return b.Look(ctx, agent, window, lines)
	}
	p, err := n.look(ctx, rexattach.LookOptions{Addr: res.RexServer, SessionID: res.SessionID, Session: res.Session, Window: window, Lines: lines})
	if err != nil {
		return ui.Look{}, err
	}
	out := ui.Look{Window: p.Window, Lines: p.Lines}
	for _, w := range p.Windows {
		out.Windows = append(out.Windows, ui.Window{ID: w.ID, Label: w.Label, Active: w.Active})
	}
	return out, nil
}

// cards is every agent of the mesh with its live state, in mesh order.
func (n *attachNav) cards(ctx context.Context) []registry.Card {
	return newUIBackend(n.env).Snapshot(ctx).Cards
}

// switchable reports whether j/k and a may switch to the agent: a local,
// running agent of the mesh (workers live in their project's session).
func switchable(c registry.Card) bool {
	return c.Kind != spec.KindWorker && (c.Host == nil || *c.Host == "") && ui.Running(c)
}

// navigate works out where an action after the prefix goes: the next spot,
// whether to open a shell there, and a note for the title when it can't
// go anywhere new. A zero spot means detach.
func (n *attachNav) navigate(ctx context.Context, action string, at, last attachui.Spot) (attachui.Spot, bool, string, error) {
	switch {
	case action == attachui.ActNextWindow || action == attachui.ActPrevWindow || strings.HasPrefix(action, attachui.ActWindowN):
		res, err := n.session(ctx, at.Agent)
		if err != nil {
			return at, false, "", err
		}
		wins := n.windows(ctx, res)
		if len(wins) == 0 {
			return at, false, "no windows to switch to", nil
		}
		cur := 0
		for i, w := range wins {
			if w.ID == at.Window {
				cur = i
			}
		}
		var next int
		switch action {
		case attachui.ActNextWindow:
			next = (cur + 1) % len(wins)
		case attachui.ActPrevWindow:
			next = (cur + len(wins) - 1) % len(wins)
		default:
			k, _ := strconv.Atoi(strings.TrimPrefix(action, attachui.ActWindowN))
			if k < 1 || k > len(wins) {
				return at, false, fmt.Sprintf("%s has %d window(s)", at.Agent, len(wins)), nil
			}
			next = k - 1
		}
		if len(wins) == 1 {
			return at, false, at.Agent + " has one window (" + n.prefix.Name + " c opens a shell)", nil
		}
		return attachui.Spot{Agent: at.Agent, Window: wins[next].ID}, false, "", nil
	case action == attachui.ActShell:
		return attachui.Spot{Agent: at.Agent}, true, "", nil
	case action == attachui.ActNextAgent || action == attachui.ActPrevAgent || action == attachui.ActAttention:
		cards := n.cards(ctx)
		cur := -1
		for i, c := range cards {
			if c.Address == at.Agent {
				cur = i
			}
		}
		d := 1
		if action == attachui.ActPrevAgent {
			d = len(cards) - 1
		}
		for k := 1; k < len(cards); k++ {
			c := cards[(max(cur, 0)+k*d)%len(cards)]
			if c.Address == at.Agent || !switchable(c) {
				continue
			}
			if action == attachui.ActAttention && !ui.NeedsYou(c) {
				continue
			}
			return attachui.Spot{Agent: c.Address}, false, "", nil
		}
		if action == attachui.ActAttention {
			return at, false, "no other agent needs you", nil
		}
		return at, false, "no other agent is running (" + n.prefix.Name + " g starts one)", nil
	case action == attachui.ActLast:
		if last.Agent == "" {
			return at, false, "nowhere to go back to yet", nil
		}
		return last, false, "", nil
	case action == attachui.ActPick:
		return n.pick(ctx, at)
	}
	return at, false, "", nil
}

// pick runs the go-to picker: every agent, with the windows of the
// running ones and a preview. Other agents' windows are read from Rex as
// the app's backend reads them (uiBackend.Look), without agentyard open (which would bring back
// windows the user closed).
func (n *attachNav) pick(ctx context.Context, at attachui.Spot) (attachui.Spot, bool, string, error) {
	req := attachui.PickRequest{Here: at, Prefix: n.prefix.Name, Detach: n.detach.Name}
	b := newUIBackend(n.env)
	for _, c := range b.Snapshot(ctx).Cards {
		if c.Kind == spec.KindWorker {
			continue
		}
		pa := attachui.PickAgent{Card: c}
		if switchable(c) {
			if l, err := n.lookAgent(ctx, b, c.Address, "", 0); err == nil {
				pa.Windows = l.Windows
			}
		}
		req.Agents = append(req.Agents, pa)
	}
	req.Peek = func(ctx context.Context, s attachui.Spot, lines int) ([]string, error) {
		l, err := n.lookAgent(ctx, b, s.Agent, s.Window, lines)
		return l.Lines, err
	}
	restore, err := n.raw()
	if err != nil {
		return at, false, "", err
	}
	pick := n.env.Pick
	if pick == nil {
		pick = func(ctx context.Context, req attachui.PickRequest) (attachui.PickResult, error) {
			return attachui.Pick(ctx, req, n.in, n.out, n.size)
		}
	}
	r, err := pick(ctx, req)
	restore()
	switch {
	case err != nil:
		return at, false, "", err
	case r.Detach:
		return attachui.Spot{}, false, "", nil
	case r.Cancel || r.Agent == "":
		return at, false, "", nil
	}
	return r.Spot, r.Shell, "", nil
}

// terminal is stdin and stdout when both are terminals.
func (env Env) terminal() (in, out *os.File, ok bool) {
	in, ok1 := env.Stdin.(*os.File)
	out, ok2 := env.Stdout.(*os.File)
	if !ok1 || !ok2 || !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) {
		return nil, nil, false
	}
	return in, out, true
}

// daemonRex is the Rex server the daemon uses, else the one this run
// would (rexAddr).
func (env Env) daemonRex(ctx context.Context, src any) string {
	if s, ok := src.(statuser); ok {
		if st, err := s.Status(ctx); err == nil && st.Daemon != nil && st.Daemon.Rex != "" {
			return st.Daemon.Rex
		}
	}
	return env.rexAddr()
}

// attachRemote runs attach on the agent's host over ssh -t: that host's
// agentyard attaches to its own Rex server, and ssh carries the terminal.
func (env Env) attachRemote(ctx context.Context, agent, host, window string, readOnly bool, detachKey string) error {
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	var h config.Host
	ok := false
	for _, x := range m.Hosts {
		if x.Name == host {
			h, ok = x, true
		}
	}
	if !ok || !h.Dials() {
		return fmt.Errorf("%s runs on host %s, which has no ssh url in hosts: (add one to attach from here, or run agentyard attach on %s)", agent, host, host)
	}
	argv, err := link.AttachSSHArgs(h, bareName(agent), window, readOnly, detachKey)
	if err != nil {
		return err
	}
	run := env.Exec
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) error {
			c := sys.CommandContext(ctx, name, args...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		}
	}
	fmt.Fprintf(env.Stderr, "%s runs on %s: attaching over ssh\n", agent, host)
	return run(ctx, "ssh", argv...)
}

// bareName is the agent's name on its own host: name@host → name.
func bareName(agent string) string {
	if i := strings.LastIndexByte(agent, '@'); i > 0 {
		return agent[:i]
	}
	return agent
}
