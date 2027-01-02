package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// Signing in. Before an agent starts, whatever its isolation, the daemon
// looks whether there's the login it's set to reuse (Login). With none the
// start waits, saying where was looked, and the user chooses: sign in on
// this computer, for every agent that reuses the login, or in the agent's
// own window, for it alone.
//
// A sign-in on this computer is the harness's own program, as the user, in
// a terminal session of its own on agentyard's Rex server. Only a user's
// own request starts one (the control socket, or the machine they work on
// over the link): no agent has a way to, and no MCP tool names its
// session. Its screen is never read, logged or kept: agentyard only looks
// at the harness's login again. An agent's own login is never copied out.

const (
	signInLease = 2 * time.Minute  // one nobody has looked at for this long is ended
	signInLimit = 30 * time.Minute // and any, by then
	signInEvery = 1500 * time.Millisecond
	// waitEvery is how often a login an agent waits for is looked for:
	// often while the user may be making it, then seldom.
	waitEvery, waitSeldom = 3 * time.Second, 30 * time.Second
	waitOften             = 10 * time.Minute
)

// opener is a Rex that can run a program of the user's (the real one).
type opener interface {
	OpenProgram(ctx context.Context, label, window, dir string, argv []string) (driver.Block, error)
	Process(ctx context.Context, sessionID, block string) (driver.Proc, error)
	DestroySession(ctx context.Context, sessionID string) error
	Labelled(ctx context.Context, prefix string) ([]string, error)
}

// signIns are the sign-ins under way, one per harness.
type signIns struct {
	start  sync.Mutex
	mu     sync.Mutex
	run    map[string]*signInRun
	places map[string][]harness.Place // where each harness's login was last looked for
}

type signInRun struct {
	control.SignInRun
	block  driver.Block
	began  time.Time
	seen   time.Time
	stays  bool
	before string // the login that was there (loginKey)
	stop   context.CancelFunc
}

// Login is broker.Config.Login: what's wrong with the login s would start
// with (nil: nothing, or nothing that signing in would mend).
func (d *Daemon) Login(ctx context.Context, s *spec.Spec, p *spec.Plan) *signin.Need {
	n, _ := d.agentNeed(ctx, s, p, false)
	return n
}

// ready reports whether the login a waiting agent needs is there, whole:
// not half written, nor locked away.
func (d *Daemon) ready(ctx context.Context, w broker.Waiting) bool {
	n, err := d.agentNeed(ctx, w.Spec, w.Plan, false)
	return n == nil && err == nil
}

// agentNeed is Login; its error is a login that's there and can't be read
// now. remote: the user is at another machine.

func (d *Daemon) agentNeed(ctx context.Context, s *spec.Spec, p *spec.Plan, remote bool) (*signin.Need, error) {
	a, ok := harness.Get(s.Harness)
	if !ok || a.Auth().Host == nil || s.Auth.Mode == spec.AuthAPIKey {
		return nil, nil
	}
	h, state := a.Auth().Host, s.StateDir(d.o.Dir)
	acct, reuses, fresh := "", false, time.Duration(0)
	for _, c := range p.Credentials {
		if c.HostLogin && !c.Extra {
			acct, reuses = c.Account, true
		}
	}
	src, probe := d.source(s.LoginName()), false
	switch {
	case p.AuthMode == spec.AuthLogin && s.Auth.Mode == spec.AuthReuse && h.NoLogin(s.Model):
		// It starts signed out, on a model that needs no login, or one that
		// its harness says does.
		if s.Model == "" || h.Own != nil && h.Own(state) || !d.needsLogin(ctx, a, s.Model) {
			return nil, nil
		}
	case p.AuthMode == harness.AuthHost:
		src, probe = d.here(a), true
	case reuses:
	case p.AuthMode == spec.AuthLogin && s.Auth.Default && h.Own != nil && !h.Own(state) && h.Accounts == nil:
		// Nobody chose this: its harness's default is the machine's login
		// when there's one, and it would come up at a sign-in screen.
		fresh = h.Fresh
	default:
		return nil, nil
	}
	if src == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(creds.WithAccount(ctx, acct), 30*time.Second)
	defer cancel()
	n, err := d.needOf(ctx, a, src, probe, fresh, remote)
	if n == nil {
		return nil, err
	}
	n.Agent, n.Forward = s.Address(), s.Auth.Forward
	if d.space() && !s.Auth.Machine {
		d.lent(a, n)
	}
	if h.InAgent != nil {
		in := d.inAgent(h, isolationOf(p))
		n.AgentHow, n.AgentWhy = in.How, in.Why
	}
	return n, nil
}

// lent is a need in a space of a login of the computer that dials it: it's
// that one that has none, or doesn't lend it, never this machine.
func (d *Daemon) lent(a harness.Adapter, n *signin.Need) {
	from, on := d.lender(a.Info().Name)
	n.Forward, n.On, n.Places = true, from, nil
	n.Argv, n.Command, n.Pick, n.Then, n.NotInstalled = nil, "", nil, "", false
	n.Instead = "sign in with " + a.Info().Binary + " on " + from + ", or choose this machine's own login in the agent's settings"
	if !on {
		n.Detail = from + " doesn't let agents here use its logins"
		n.Instead = "turn on its logins for this machine in Machines on " + from + ", or choose another login in the agent's settings"
	}
}

// inAgent is how a sign-in in an agent's own window goes here.
func (d *Daemon) inAgent(h *harness.HostLogin, isolation string) harness.AgentSignIn {
	if isolation == spec.IsolationNone && h.InApart != nil && d.space() {
		return h.InApart(runtime.GOOS)
	}
	return h.InAgent(isolation, runtime.GOOS)
}

// space: this daemon is a space's (config.Space), on an account that's
// someone else's or shared.
func (d *Daemon) space() bool { return config.SpaceID(d.o.Dir) != "" }

// needsLogin reports whether a's harness, asked for the models it can use
// as it's signed in here, leaves out model. One that isn't installed here,
// or can't say, doesn't hold a start up.
func (d *Daemon) needsLogin(ctx context.Context, a harness.Adapter, model string) bool {
	if a.Info().ListModels == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ms, err := setup.ListModels(ctx, setup.Options{Home: d.o.Dir, User: d.o.UserHome}, a.Info().Name)
	return err == nil && !slices.ContainsFunc(ms, func(m harness.Model) bool { return m.ID == model })
}

func isolationOf(p *spec.Plan) string {
	if p.Isolation == "" {
		return spec.IsolationVM
	}
	return p.Isolation
}

// labelOf names a in a sentence: its label, without the CLI at its end.
func labelOf(a harness.Adapter) string { return strings.TrimSuffix(a.Info().Label, " CLI") }

// needOf is what's wrong with the login src has of a (nil: nothing). probe:
// src only says whether there's one. fresh is how long it must still last.
func (d *Daemon) needOf(ctx context.Context, a harness.Adapter, src creds.Source, probe bool, fresh time.Duration, remote bool) (*signin.Need, error) {
	l, err := src.Login(ctx)
	defer func() { l.AccessToken = "" }()
	n := &signin.Need{Harness: a.Info().Name, Label: labelOf(a), State: signin.Missing, OS: runtime.GOOS}
	now := time.Now()
	switch {
	case err == nil && probe:
		return nil, nil
	case err == nil && !l.LoginEnds().IsZero() && l.LoginEnds().Before(now):
		n.State, n.Detail = signin.Expired, creds.ExpiryText(l.LoginEnds(), now)
	case err == nil && l.ExpiresAt > 0 && !l.Expires().After(now):
		n.State, n.Detail = signin.Expired, creds.ExpiryText(l.Expires(), now)
	case err == nil && l.ExpiresAt > 0 && l.Expires().Before(now.Add(fresh)):
		n.State, n.Detail = signin.Ending, creds.ExpiryText(l.Expires(), now)
	case err == nil:
		return nil, nil
	case errors.Is(err, harness.ErrNotReusable):
		if probe {
			return nil, nil // its harness uses it as it is
		}
		n.State, n.Detail = signin.Unusable, err.Error()
	case creds.IsMissing(err):
		n.Places = harness.PlacesOf(err)
		d.sought(n.Harness, n.Places)
	default:
		return nil, err // there, and unreadable now: the start says why
	}
	if err == nil && l.From != "" {
		n.Detail += ", from " + l.From
	}
	d.howTo(a, n, remote)
	return n, nil
}

// sought keeps where a harness's login was looked for (SignInSeen).
func (d *Daemon) sought(name string, ps []harness.Place) {
	d.signins.mu.Lock()
	defer d.signins.mu.Unlock()
	if d.signins.places == nil {
		d.signins.places = map[string][]harness.Place{}
	}
	d.signins.places[name] = ps
}

// howTo fills in how the user signs in to a on this machine.
// remote: they're at another one.
func (d *Daemon) howTo(a harness.Adapter, n *signin.Need, remote bool) {
	h := a.Auth().Host
	if d.space() { // agentyard makes no login in its owner's account
		n.Instead = "sign in with " + a.Info().Binary + " on " + n.Where() + " yourself, as its owner does"
		return
	}
	if h.SignIn == nil {
		n.Instead = "sign in with " + a.Info().Binary + " on " + n.Where()
		return
	}
	si := h.SignIn(d.hostEnv)
	n.Then, n.Pick, n.Instead = si.Then, si.Pick, si.Instead
	if n.State == signin.Unusable && !si.Adds && n.Instead == "" {
		n.Instead = "a new sign-in there wouldn't be used while that's set"
	}
	if bin, err := d.hostBinary(n.Harness); err == nil {
		n.Argv = append([]string{bin}, si.Argv(remote, "")...)
		n.Command = CommandLine(n.Argv)
	} else {
		n.NotInstalled = true
	}
}

func (d *Daemon) hostBinary(name string) (string, error) {
	return setup.HostBinary(setup.Options{Home: d.o.Dir, User: d.o.UserHome}, name)
}

// CommandLine is argv as the user would type it in their shell here.
func CommandLine(argv []string) string { return commandLine(runtime.GOOS, argv) }

func commandLine(goos string, argv []string) string {
	win := goos == "windows"
	out := make([]string, len(argv))
	for i, s := range argv {
		out[i] = s
		if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
			return !(r == '/' || r == '\\' && win || r == ':' || r == '.' || r == '-' || r == '_' || r == '=' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
		}) {
			continue
		}
		if win { // PowerShell: within single quotes nothing is special, not even $
			out[i] = "'" + psQuotes.Replace(s) + "'"
			if i == 0 {
				out[i] = "& " + out[i] // a quoted path is run only so
			}
			continue
		}
		out[i] = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return strings.Join(out, " ")
}

// psQuotes doubles what ends a single-quoted string in PowerShell, which
// takes the typographic ones for it too.
var psQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

// AtSignIn is broker.Config.AtSignIn: p's harness begins at its own
// sign-in screen, as it logs in itself and hasn't yet.
func (d *Daemon) AtSignIn(ctx context.Context, s *spec.Spec, p *spec.Plan) bool {
	a, ok := harness.Get(s.Harness)
	if !ok || a.Auth().Host == nil || p.AuthMode != spec.AuthLogin || a.Auth().Host.NoLogin(s.Model) {
		return false
	}
	if own := a.Auth().Host.Own; own != nil {
		return !own(s.StateDir(d.o.Dir))
	}
	if p.Isolation != spec.IsolationNone {
		return false
	}
	_, err := d.here(a).Login(ctx)
	return err != nil && creds.IsMissing(err)
}

// here is a source that says only whether a has a login on this machine
// for its own use, and gives nothing of it.
func (d *Daemon) here(a harness.Adapter) creds.Source {
	h := a.Auth().Host
	return creds.SourceFunc(func(ctx context.Context) (creds.Login, error) {
		if h.EnvFile != "" && d.o.Getenv != nil && d.o.Getenv(h.EnvFile) != "" {
			return creds.Login{}, nil
		}
		return creds.Login{}, creds.Here(ctx, h, d.o.Getenv, d.hostEnv)
	})
}

// SignIn looks at, starts, follows or ends a sign-in, on this machine or
// one it dials (control.SignInner).
func (d *Daemon) SignIn(ctx context.Context, p control.SignInParams) (control.SignInResult, error) {
	if host, name, ok := d.remoteAgent(p.Agent); ok {
		p.Host, p.Agent = host, name
	}
	if p.Host == "" || p.Host == d.Broker.Mesh().SelfName() {
		p.Host = ""
		return d.signIn(ctx, p)
	}
	host := p.Host
	h := d.Broker.Mesh().Host(host)
	if h == nil {
		return control.SignInResult{}, fmt.Errorf("mesh.yaml has no host named %s", host)
	}
	p.Host = ""
	var r control.SignInResult
	err := d.control(ctx, host, control.MethodSignIn, p, &r)
	if err != nil {
		if strings.Contains(err.Error(), "unknown control method") {
			return r, fmt.Errorf("%s's agentyard is older than this one and can't sign in from here: update it in Machines, or sign in there yourself", host)
		}
		return r, err
	}
	if r.Need != nil {
		if p.Agent != "" {
			r.Need.Agent = p.Agent + "@" + host
		}
		// A login forwarded from here is signed in here.
		if r.Need.Forward && h.ForwardLogin {
			if a, ok := harness.Get(r.Need.Harness); ok && d.ownLogin(r.Need.Harness) != nil {
				if own, _ := d.needOf(ctx, a, d.ownLogin(r.Need.Harness), false, 0, false); own != nil {
					own.Agent, own.AgentHow, own.AgentWhy = r.Need.Agent, r.Need.AgentHow, r.Need.AgentWhy
					r.Need = own
					return r, nil
				}
				if r.Need.On != "" {
					r.Need.Detail = "it's there now: " + host + " asks for it again by itself"
				}
			}
		}
		r.Need.Host = host
	}
	if r.Run != nil {
		r.Run.Host = host
	}
	return r, nil
}

func (d *Daemon) signIn(ctx context.Context, p control.SignInParams) (control.SignInResult, error) {
	name := p.Harness
	var r control.SignInResult
	if p.Agent != "" {
		s, err := d.specOf(p.Agent)
		if err != nil {
			return r, err
		}
		if name == "" {
			name = s.Harness
		}
		if p.Action == control.SignInLook {
			if w := d.waiting(p.Agent); w != nil {
				r.Need, _ = d.agentNeed(ctx, w.Spec, w.Plan, p.Remote)
			} else if plan, err := d.Broker.PlanOf(s); err == nil {
				r.Need, _ = d.agentNeed(ctx, s, plan, p.Remote)
			}
		}
	}
	a, ok := harness.Get(name)
	if !ok || a.Auth().Host == nil {
		return r, fmt.Errorf("no harness %q whose login agents reuse", name)
	}
	switch p.Action {
	case control.SignInLook:
		if p.Agent == "" {
			r.Need = d.harnessNeed(ctx, a, p.Remote)
			if r.Need == nil && p.Again {
				r.Need = &signin.Need{Harness: name, Label: labelOf(a), State: signin.Refused, OS: runtime.GOOS}
				if d.space() {
					d.lent(a, r.Need)
				} else if d.ownLogin(name) != nil {
					r.Need.Detail = d.foundText(ctx, a)
				}
				if !d.space() {
					d.howTo(a, r.Need, p.Remote)
				}
			}
		}
		d.signins.mu.Lock()
		if run := d.signins.run[name]; run != nil {
			c := run.SignInRun
			r.Run = &c
		}
		d.signins.mu.Unlock()
		return r, nil
	case control.SignInSeen:
		d.signins.mu.Lock()
		ps := d.signins.places[name]
		d.signins.mu.Unlock()
		r.Seen, _ = d.placesNow(ctx, ps)
		return r, nil
	case control.SignInInstall:
		_, err := d.signInProgram(ctx, a)
		return r, err
	case control.SignInStart:
		run, err := d.startSignIn(ctx, a, p)
		r.Run = run
		return r, err
	case control.SignInStatus:
		d.signins.mu.Lock()
		if run := d.signins.run[name]; run != nil {
			run.seen = time.Now()
			c := run.SignInRun
			r.Run = &c
		}
		d.signins.mu.Unlock()
		if r.Run == nil {
			return r, errors.New("that sign-in isn't running any more")
		}
		return r, nil
	case control.SignInEnd:
		d.endSignIn(name, true)
		return r, nil
	}
	return r, fmt.Errorf("unknown sign-in action %q", p.Action)
}

// harnessNeed is needOf for a harness by itself, as the machines page and
// the add form ask. One with a login per provider needs one of any.
func (d *Daemon) harnessNeed(ctx context.Context, a harness.Adapter, remote bool) (n *signin.Need) {
	src := d.ownLogin(a.Info().Name)
	if d.space() {
		src = d.source(a.Info().Name)
		defer func() {
			if n != nil {
				d.lent(a, n)
			}
		}()
	}
	if src == nil {
		return nil
	}
	if a.Auth().Host.Accounts != nil {
		ms, err := creds.AccountsOf(ctx, src)
		for _, m := range ms {
			if m.Unusable() == "" {
				return nil
			}
		}
		if err == nil || creds.IsMissing(err) {
			n := &signin.Need{Harness: a.Info().Name, Label: labelOf(a), State: signin.Missing, OS: runtime.GOOS, Places: harness.PlacesOf(err)}
			d.sought(n.Harness, n.Places)
			d.howTo(a, n, remote)
			return n
		}
		return nil
	}
	n, _ = d.needOf(ctx, a, src, false, 0, remote)
	return n
}

func (d *Daemon) waiting(agent string) *broker.Waiting {
	for _, w := range d.Broker.WaitingLogin() {
		if w.Agent == agent {
			return &w
		}
	}
	return nil
}

// startSignIn runs a's sign-in, or joins the one that runs.
func (d *Daemon) startSignIn(ctx context.Context, a harness.Adapter, p control.SignInParams) (*control.SignInRun, error) {
	rd, ok := d.rex.(opener)
	if !ok {
		return nil, errors.New("this daemon has no terminal to sign in from")
	}
	name, h := a.Info().Name, a.Auth().Host
	if d.space() {
		return nil, errors.New("this machine's own logins are its owner's: sign in on your own computer, whose logins your agents here use, or in the agent's own window")
	}
	if h.SignIn == nil {
		return nil, fmt.Errorf("agentyard can't run %s's sign-in: sign in with %s on %s", labelOf(a), a.Info().Binary, signin.Computer(runtime.GOOS))
	}
	si := h.SignIn(d.hostEnv)
	if si.Instead != "" {
		return nil, errors.New(si.Instead)
	}
	d.signins.start.Lock() // one at a time: two agents' askers join one
	defer d.signins.start.Unlock()
	d.signins.mu.Lock()
	if run := d.signins.run[name]; run != nil && !run.Exited && run.Found == "" {
		run.seen = time.Now()
		c := run.SignInRun
		d.signins.mu.Unlock()
		return &c, nil
	}
	d.signins.mu.Unlock()
	d.endSignIn(name, true)

	bin, err := d.signInProgram(ctx, a)
	if err != nil {
		return nil, err
	}
	argv := append([]string{bin}, si.Argv(p.Remote, p.Pick)...)
	before := d.loginKey(ctx, a)
	b, err := rd.OpenProgram(ctx, rexhome.SignInSession+name, "Sign in", d.o.UserHome, argv)
	if err != nil {
		return nil, fmt.Errorf("opening a terminal to sign in: %w", err)
	}
	rctx, cancel := context.WithTimeout(d.ctx, signInLimit)
	run := &signInRun{block: b, began: time.Now(), seen: time.Now(), stays: si.Stays, before: before, stop: cancel,
		Harness: name, Label: labelOf(a), Command: CommandLine(argv), Then: si.Then, SessionID: b.SessionID, Window: b.Window,
		Session: rexhome.SignInSession + name, RexServer: d.rexEndpoint(ctx)}
	d.signins.mu.Lock()
	if d.signins.run == nil {
		d.signins.run = map[string]*signInRun{}
	}
	d.signins.run[name] = run
	c := run.SignInRun
	d.signins.mu.Unlock()
	d.log.Info("the user signs in to "+labelOf(a)+" on this computer", "harness", name)
	go d.followSignIn(rctx, a, rd, run)
	return &c, nil
}

// signInProgram is a's program for the user here, installed if it isn't.
func (d *Daemon) signInProgram(ctx context.Context, a harness.Adapter) (string, error) {
	bin, err := d.hostBinary(a.Info().Name)
	if err != nil {
		rep := progress.NewReporter(d.hub, labelOf(a), progress.OpSetup, nil)
		if bin, err = d.ensureHostHarness(ctx, a.Info().Name, rep); err != nil {
			return "", fmt.Errorf("installing %s: %w", labelOf(a), err)
		}
	}
	return bin, nil
}

// followSignIn waits until the login is there, the program ends, or nobody
// looks any more.
func (d *Daemon) followSignIn(ctx context.Context, a harness.Adapter, rd opener, run *signInRun) {
	name := a.Info().Name
	over := func(found string, code int) {
		d.signins.mu.Lock()
		run.Found, run.Exited, run.Code = found, true, code
		run.EndedAt = time.Now()
		d.signins.mu.Unlock()
	}
	for {
		select {
		case <-ctx.Done():
			if d.ctx.Err() == nil && d.current(run) {
				d.log.Info("ended a sign-in that took too long", "harness", name)
				d.endSignIn(name, false)
			}
			return
		case <-time.After(signInEvery):
		}
		d.signins.mu.Lock()
		idle := time.Since(run.seen)
		d.signins.mu.Unlock()
		if idle > signInLease {
			d.log.Info("ended a sign-in nobody looks at", "harness", name)
			d.endSignIn(name, false)
			return
		}
		p, err := rd.Process(ctx, run.block.SessionID, run.block.ID)
		if ctx.Err() != nil {
			continue
		}
		gone := err != nil // its window was closed, or the server went
		key := d.loginKey(ctx, a)
		if key != "" && key != run.before {
			found := d.foundText(ctx, a)
			d.loginChanged()
			d.log.Info("signed in to "+labelOf(a)+" on this computer", "harness", name)
			if mgr := d.links.Load(); mgr != nil {
				go mgr.ForwardsChanged() // agents on other machines may wait for it
			}
			if !run.stays && !gone && !p.Exited {
				// It says so itself, and ends: a moment to be read.
				for i := 0; i < 6 && !p.Exited && err == nil; i++ {
					select {
					case <-ctx.Done():
						return
					case <-time.After(500 * time.Millisecond):
					}
					p, err = rd.Process(ctx, run.block.SessionID, run.block.ID)
				}
			}
			over(found, 0)
			d.closeSignIn(run)
			d.retryWaiting(d.ctx) // whoever ends this one meanwhile
			return
		}
		if gone || p.Exited {
			over("", p.Code) // its terminal stays, to be read
			if gone {
				d.closeSignIn(run)
			}
			// Kept until the app ends it, or the lease does.
			for ctx.Err() == nil && d.current(run) {
				d.signins.mu.Lock()
				idle := time.Since(run.seen)
				d.signins.mu.Unlock()
				if idle > signInLease {
					d.endSignIn(name, false)
					return
				}
				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
				}
			}
			return
		}
	}
}

func (d *Daemon) current(run *signInRun) bool {
	d.signins.mu.Lock()
	defer d.signins.mu.Unlock()
	return d.signins.run[run.Harness] == run
}

// endSignIn ends name's sign-in, and its terminal.
func (d *Daemon) endSignIn(name string, asked bool) {
	d.signins.mu.Lock()
	run := d.signins.run[name]
	delete(d.signins.run, name)
	d.signins.mu.Unlock()
	if run == nil {
		return
	}
	run.stop()
	d.closeSignIn(run)
	if asked && !run.Exited {
		d.log.Info("the user ended a sign-in", "harness", name)
	}
}

func (d *Daemon) closeSignIn(run *signInRun) {
	if rd, ok := d.rex.(opener); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := rd.DestroySession(ctx, run.block.SessionID); err != nil {
			d.log.Debug("closing a sign-in's terminal", "error", err.Error())
		}
	}
}

// oldSignIns closes the sign-in terminals a daemon that was killed left.
func (d *Daemon) oldSignIns(ctx context.Context) {
	rd, ok := d.rex.(opener)
	if !ok {
		return
	}
	ids, _ := rd.Labelled(ctx, rexhome.SignInSession)
	for _, id := range ids {
		_ = rd.DestroySession(ctx, id)
	}
}

// loginKey tells one login of a's from another ("" for none), without
// keeping any of it.
func (d *Daemon) loginKey(ctx context.Context, a harness.Adapter) string {
	src := d.ownLogin(a.Info().Name)
	if src == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sum := sha256.New()
	if a.Auth().Host.Accounts != nil {
		ms, err := creds.AccountsOf(ctx, src)
		if err != nil || len(ms) == 0 {
			return ""
		}
		some := false
		for _, m := range ms {
			if m.Unusable() != "" {
				continue
			}
			l, err := src.Login(creds.WithAccount(ctx, m.AuthMethod))
			if err != nil {
				continue
			}
			some = true
			fmt.Fprintf(sum, "%s %d %s\n", m.AuthMethod, l.ExpiresAt, l.AccessToken)
		}
		if !some {
			return ""
		}
		return string(sum.Sum(nil))
	}
	l, err := src.Login(ctx)
	if err != nil || l.ExpiresAt > 0 && !l.Expires().After(time.Now()) {
		return ""
	}
	fmt.Fprintf(sum, "%s %d %s", l.From, l.ExpiresAt, l.AccessToken)
	return string(sum.Sum(nil))
}

// foundText names the login a sign-in made, never any of it.
func (d *Daemon) foundText(ctx context.Context, a harness.Adapter) string {
	l := loginOf(ctx, a, a.Auth().Host, d.ownLogin(a.Info().Name))
	if s := strings.TrimPrefix(l.Detail, "reused: "); l.Here && s != "" {
		return s
	}
	return labelOf(a) + " login"
}

// loginChanged has every cached look at the logins look again.
func (d *Daemon) loginChanged() {
	d.hostLogin.mu.Lock()
	d.hostLogin.seen = nil
	d.hostLogin.mu.Unlock()
	if d.loginCheck != nil {
		d.loginCheck.Forget()
	}
}

// retryWaiting starts the agents that waited for a login that's there now.
func (d *Daemon) retryWaiting(ctx context.Context) {
	for _, w := range d.Broker.WaitingLogin() {
		if ctx.Err() != nil {
			return
		}
		if d.ready(ctx, w) {
			d.loginChanged()
			d.Broker.LoginFound([]string{w.Agent}, w.Need.Label)
		}
	}
}

// watchLogins notices a login that appears by itself (the user signed in
// in a terminal of their own), for the agents that wait for one, and one
// made inside the window of an agent that's set to reuse this machine's.
func (d *Daemon) watchLogins(ctx context.Context) {
	began := map[string]time.Time{} // waiting since
	looked := map[string]string{}   // the places, as last looked at
	next := time.Time{}
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(waitEvery):
		}
		if i%3 == 0 {
			d.ownLogins()
		}
		ws := d.Broker.WaitingLogin()
		now := time.Now()
		seldom := true
		for a := range began {
			if !slices.ContainsFunc(ws, func(w broker.Waiting) bool { return w.Agent == a }) {
				delete(began, a)
				delete(looked, a)
			}
		}
		for _, w := range ws {
			if began[w.Agent].IsZero() {
				began[w.Agent] = now
			}
			seldom = seldom && now.Sub(began[w.Agent]) > waitOften
		}
		if len(ws) == 0 || seldom && now.Before(next) {
			continue
		}
		next = now.Add(waitSeldom)
		for _, w := range ws {
			// A look at the places raises no dialog; the login itself is
			// read only once one of them changed, and now and then for
			// those that can't be told from outside.
			seen, all := d.placesNow(ctx, w.Need.Places)
			was, before := looked[w.Agent]
			looked[w.Agent] = seen
			if before && seen == was && ((all && !w.Need.Forward && !d.forwards()) || i%10 != 0) {
				continue
			}
			if d.ready(ctx, w) {
				d.loginChanged()
				d.Broker.LoginFound([]string{w.Agent}, w.Need.Label)
			}
		}
	}
}

// placesNow is what the places look like from outside, never what's in
// them; false when one can't be told so.
func (d *Daemon) placesNow(ctx context.Context, ps []harness.Place) (string, bool) {
	var b strings.Builder
	all, held := len(ps) > 0, false
	for _, p := range ps {
		switch {
		case p.Kind == harness.PlaceFile:
			for _, f := range []string{p.Name, p.Name + "-wal"} { // a database's newest rows are beside it
				if fi, err := os.Stat(f); err == nil {
					fmt.Fprintf(&b, "%d %d;", fi.ModTime().UnixNano(), fi.Size())
				} else {
					b.WriteString("-;")
				}
			}
		case p.Kind == harness.PlaceItem && runtime.GOOS == "darwin":
			at, there, _ := creds.ItemWritten(ctx, d.o.Run, p.Name)
			held = held || there
			fmt.Fprintf(&b, "%v %v;", there, at)
		case p.Kind == harness.PlaceEnv:
			fmt.Fprintf(&b, "%v;", d.hostEnv.Getenv(p.Name) != "")
		default:
			all = false
		}
	}
	// An item that's there and couldn't be read: reading it again by itself
	// would have macOS ask the user each time.
	return b.String(), all || held
}

// ownLogins says which running agents hold a login made in their window
// while they're set to reuse this machine's, and which lack the one of
// their own they're set to have.
func (d *Daemon) ownLogins() {
	live, _ := d.Live(d.ctx)
	for _, s := range d.local() {
		a, ok := harness.Get(s.Harness)
		if !ok || a.Auth().Host == nil {
			continue
		}
		h := a.Auth().Host
		if h.Own == nil { // nothing says when: what's sent to it goes in as it's up
			d.Broker.SignedIn(s.Address())
			continue
		}
		l := live[s.Address()]
		on, how := false, ""
		if l.State != "" && l.State != state.Stopped && !(l.State == state.Error && l.StateReason.StartFailed()) {
			own := h.Own(s.StateDir(d.o.Dir))
			if own {
				d.Broker.SignedIn(s.Address())
			}
			switch {
			case s.Auth.Mode == spec.AuthReuse:
				on = own
			case s.Auth.Mode == spec.AuthLogin && !own && h.InAgent != nil && !h.NoLogin(s.Model):
				how = d.inAgent(h, d.Broker.IsolationOf(s)).How
			}
		}
		d.Broker.SetOwnLogin(s.Address(), on, how)
	}
}

// ensureHostHarness installs a harness for the user here.
func (d *Daemon) ensureHostHarness(ctx context.Context, name string, rep *progress.Reporter) (string, error) {
	if d.o.Drivers != nil {
		return "", errors.New("it isn't installed")
	}
	t, err := setup.EnsureHostHarness(ctx, setup.Options{Home: d.o.Dir, User: d.o.UserHome}, rep, name)
	if err != nil {
		return "", err
	}
	return t.Path, nil
}
