// Package luaharness is a coding harness written as a plugin: a folder with a
// Lua script, and the files it brings, that answers the whole of
// harness.Adapter. So what a harness changes is put right by a new script, and
// takes no new agentyard. It's the format of agentyard's other plugins
// (internal/connectors) with kind = "harness", run by the same interpreter
// (internal/luavm); HARNESSES.md in agentyard-harnesses is how to
// write one, and docs/harness-lua.md how they're run.
//
// A script says what a harness is and does, as plain values and functions.
// Everything that touches the computer is here, and is for any harness:
//
//   - A login, or a file that may hold one, reaches a script sealed
//     (sealed.go): it can pass it on, never read, print, send or write it.
//   - It reads only the files, variables and items it says it reads, none of
//     which may be another harness's (guard.go).
//   - The hosts that get a login, and those an agent may reach for it, are
//     ones it names, so the user can be told them.
//
// What's the same at each call (Info, Auth, Events, Status, Context, UI) is
// read once. Other calls run in one of a few interpreters kept ready, so
// several agents at once don't wait for each other, and nothing a script keeps
// in a variable can be counted on.
package luaharness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/arnodel/golua/code"
	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/luavm"
)

// API is what a harness's script can count on. Connectors are at 5; harnesses
// came with 6.
const API = 6

// What one call may take. A login can take as long as its user does to answer
// the system's question for it.
var (
	limits      = luavm.Limits{Steps: 100_000_000, Memory: 128 << 20, Time: 20 * time.Second}
	loginLimits = luavm.Limits{Steps: 100_000_000, Memory: 128 << 20, Time: 3 * time.Minute}
)

const (
	maxSource = 256 << 10
	maxIdle   = 4 // interpreters kept ready
)

var report atomic.Pointer[func(harness, function string, err error)]

// SetReport has fn told of an error that a script's function had and its caller
// can't be given (a status, a brief), which then is as if it said nothing. It
// gives back what was told before.
func SetReport(fn func(harness, function string, err error)) (before func(harness, function string, err error)) {
	if p := report.Swap(&fn); p != nil {
		before = *p
	}
	return before
}

func tell(harness, function string, err error) {
	if p := report.Load(); p != nil && *p != nil {
		(*p)(harness, function, err)
	}
}

// Adapter is a harness by its script. It's read when it's first asked for
// something.
type Adapter struct {
	name  string
	files fs.FS
	// Others are the harnesses whose logins and files this one may not name,
	// by name (nil: not checked). That's looked at once, when this one is
	// first to read something of the user's: so a hook, which is a program of
	// its own each time, doesn't read every other script too.
	Others func() map[string]harness.Adapter
	// Client is how what a script asks its service goes out (nil: directly).
	Client *http.Client

	reading sync.Once
	source  string
	unread  error
	saidOf  sync.Map // by what's looked for (said)

	declaring sync.Once
	unit      *code.Unit
	first     *instance // that it was declared in
	declared  Declared
	badly     error

	once   sync.Once
	err    error
	static static

	checking sync.Once
	shares   error

	which  sync.Once
	script string

	mu   sync.Mutex
	idle []*instance
}

// static is what a script says once.
type static struct {
	Info    harness.Info
	Auth    harness.Auth
	Events  harness.Events
	Status  harness.Status
	Context harness.Context
	UI      harness.UI
}

// Declared is what a script says of itself before all else, for the user.
type Declared struct {
	API int
	// Version goes up with each change of the plugin (0: it says none).
	Version     int
	Name, Title string
	About       string
	// Hosts are all that it, an agent's login and its installs go to.
	Hosts []string
	Reads Reads
}

var _ harness.Adapter = (*Adapter)(nil)

// New is the harness name, whose script is <name>.lua in files.
func New(name string, files fs.FS) *Adapter { return &Adapter{name: name, files: files} }

// Name is the harness's, without reading its script.
func (a *Adapter) Name() string { return a.name }

// Load reads the script, and says what's wrong with it.
func (a *Adapter) Load() error {
	a.once.Do(func() {
		if a.err = a.load(); a.err != nil {
			a.err = fmt.Errorf("the plugin of %s: %w", a.name, a.err)
			tell(a.name, "", a.err)
		}
	})
	return a.err
}

// Declared is what the script says of itself.
func (a *Adapter) Declared() (Declared, error) { err := a.declare(); return a.declared, err }

func (a *Adapter) declare() error {
	a.declaring.Do(func() { a.badly = a.readScript() })
	return a.badly
}

// alone is an error when it reads what's another harness's.
func (a *Adapter) alone() error {
	a.checking.Do(func() {
		if a.Others != nil {
			if a.shares = a.declared.apart(a.name, a.Others()); a.shares != nil {
				tell(a.name, "", a.shares)
			}
		}
	})
	return a.shares
}

// text is the script, as it's written.
func (a *Adapter) text() error {
	a.reading.Do(func() {
		src, err := fs.ReadFile(a.files, a.name+".lua")
		if err == nil && len(src) > maxSource {
			err = fmt.Errorf("the script is over %d KB", maxSource>>10)
		}
		a.source, a.unread = string(src), err
	})
	return a.unread
}

// What stands in a script's text is read from there, with nothing compiled or
// run; loading the script checks that it's what it gives.
var (
	rankRE    = regexp.MustCompile(`\brank = (\d{1,6}),`)
	apiRE     = regexp.MustCompile(`\bapi = (\d{1,6})\b`)
	versionRE = regexp.MustCompile(`\bversion = (\d{1,9})\b[^.]`)
)

// said is the first number in the script's text that re finds (-1: none).
func (a *Adapter) said(re *regexp.Regexp) int {
	if n, ok := a.saidOf.Load(re); ok { // all are sorted each time one's asked for
		return n.(int)
	}
	n := -1
	if a.text() == nil {
		if m := re.FindStringSubmatch(a.source); m != nil {
			n, _ = strconv.Atoi(m[1])
		}
	}
	a.saidOf.Store(re, n)
	return n
}

// Place is its rank and name.
func (a *Adapter) Place() (int, string) {
	if n := a.said(rankRE); n >= 0 {
		return n, a.name
	}
	return a.Info().Rank, a.name
}

func (a *Adapter) readScript() error {
	err := a.text()
	if err != nil {
		return err
	}
	if a.unit, err = luavm.New().Compile(a.name, a.source); err != nil {
		return err
	}
	x, err := a.start()
	if err != nil {
		return err
	}
	a.declared, a.first = *x.declared, x
	for _, n := range []struct {
		what      string
		re        *regexp.Regexp
		want, not int
	}{{"api", apiRE, a.declared.API, 1}, {"version", versionRE, a.declared.Version, 0}} {
		if got := a.said(n.re); n.want != n.not && got != n.want {
			return fmt.Errorf("its %s is %d, but the first %s in the script is %d: write it once, as a number", n.what, n.want, n.what, got)
		}
	}
	return a.declared.check(a.name)
}

func (a *Adapter) load() error {
	if err := a.declare(); err != nil {
		return err
	}
	x := a.first
	a.first = nil
	x.call = &call{a: a, ctx: context.Background()}
	err := x.vm.Limited(limits, func(*rt.Thread) error {
		for _, f := range structFields(reflect.TypeFor[static]()) {
			v := x.script.Get(rt.StringValue(f.name))
			if f.name == "info" { // what the plugin has said already
				if t, ok := v.TryTable(); ok {
					for k, s := range map[string]string{"name": a.declared.Name, "label": a.declared.Title} {
						if t.Get(rt.StringValue(k)).IsNil() {
							t.Set(rt.StringValue(k), rt.StringValue(s))
						}
					}
				}
			}
			got, err := x.take(v, f.typ, f.name, []string{f.name})
			if err != nil {
				return err
			}
			reflect.ValueOf(&a.static).Elem().FieldByIndex(f.index).Set(got)
		}
		for _, name := range []string{"install", "configure", "render", "has_conversation"} {
			if _, ok := x.script.Get(rt.StringValue(name)).TryCallable(); !ok {
				return fmt.Errorf("harness { … } has no function %s", name)
			}
		}
		return nil
	})
	if err != nil {
		return luavm.Text(err)
	}
	if err := a.declared.checkHosts(a.static.Auth); err != nil {
		return err
	}
	if n := a.said(rankRE); n >= 0 && n != a.static.Info.Rank {
		return fmt.Errorf("info.rank is %d, but the first rank in the script is %d: write it once, as a number", a.static.Info.Rank, n)
	}
	a.put(x)
	return nil
}

// ---- interpreters

// instance is the script loaded in an interpreter.
type instance struct {
	a         *Adapter
	vm        *luavm.VM
	declared  *Declared
	script    *rt.Table // harness { … }
	sealedOf  *rt.Table // the metatables of what a script holds
	failureOf *rt.Table
	nullValue rt.Value
	homeTable rt.Value
	hostFuncs map[string]rt.Value
	call      *call // what it's in now
}

// call is one call of a function of the script.
type call struct {
	a      *Adapter
	ctx    context.Context
	logins bool // it's about a login of the host's
	env    func(string) string
	user   string   // the user's home folder ("": not known here)
	roots  []string // folders and files it was given
	home   harness.Dir
	host   harness.HostEnv
	asked  map[string]bool // what sealed texts were searched for
	asks   int             // requests it made
}

func (a *Adapter) start() (*instance, error) {
	x := &instance{a: a, vm: luavm.New()}
	x.libs()
	err := x.vm.Limited(limits, func(th *rt.Thread) error { return x.vm.Run(th, a.unit) })
	if err != nil {
		return nil, luavm.Text(err)
	}
	if x.declared == nil || x.script == nil {
		return nil, errors.New("the script needs a connector { kind = \"harness\", … } and a harness { … }")
	}
	return x, nil
}

func (a *Adapter) get() (*instance, error) {
	a.mu.Lock()
	if n := len(a.idle); n > 0 {
		x := a.idle[n-1]
		a.idle = a.idle[:n-1]
		a.mu.Unlock()
		return x, nil
	}
	a.mu.Unlock()
	return a.start()
}

func (a *Adapter) put(x *instance) {
	x.call = nil
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.idle) < maxIdle {
		a.idle = append(a.idle, x)
	}
}

// fn is the function at path in the script.
func (x *instance) fn(path []string) rt.Value {
	v := rt.TableValue(x.script)
	for _, p := range path {
		t, ok := v.TryTable()
		if !ok {
			return rt.NilValue
		}
		if p[0] >= '0' && p[0] <= '9' {
			var n int64
			fmt.Sscan(p, &n)
			v = t.Get(rt.IntValue(n))
			continue
		}
		v = t.Get(rt.StringValue(p))
	}
	return v
}

// function is the script's function at path as a t. What it raises is its
// error, if it gives one; otherwise it gives nothing, and SetReport's is told.
func (a *Adapter) function(path []string, t reflect.Type, l *later) reflect.Value {
	return reflect.MakeFunc(t, func(in []reflect.Value) []reflect.Value {
		outs, _ := a.run(path, l, in, t)
		return outs
	})
}

// run calls the function at path. outs are always there, err among them where
// t has one.
func (a *Adapter) run(path []string, l *later, in []reflect.Value, t reflect.Type) (outs []reflect.Value, err error) {
	outs = make([]reflect.Value, t.NumOut())
	zero := func() {
		for i := range outs {
			outs[i] = reflect.New(t.Out(i)).Elem()
		}
	}
	zero()
	fails := len(outs) > 0 && t.Out(len(outs)-1) == tError
	defer func() {
		if err == nil {
			return
		}
		if fails {
			outs[len(outs)-1].Set(reflect.ValueOf(&err).Elem())
		} else {
			tell(a.name, strings.Join(path, "."), err)
		}
	}()
	x, err := a.get()
	if err != nil {
		return outs, err
	}
	name := strings.Join(path, ".")
	c := &call{a: a, ctx: context.Background(), logins: l.logins}
	lim := limits
	if c.logins {
		lim = loginLimits
	}
	c.given(name, l, in)
	x.call = c
	err = x.vm.Limited(lim, func(th *rt.Thread) error {
		args := make([]rt.Value, 0, len(l.bound)+len(in))
		for _, b := range l.bound {
			args = append(args, x.vm.ToLuaWith(b, x.exact()))
		}
		for _, v := range in {
			if v.Type() == tContext {
				if ctx, ok := v.Interface().(context.Context); ok {
					c.ctx = ctx
				}
				continue
			}
			args = append(args, x.give(v, c.logins || v.Type() == tBytes && l.sealed))
		}
		end := rt.NewTerminationWith(th.CurrentCont(), len(outs), false)
		if err := rt.Call(th, x.fn(path), args, end); err != nil {
			return err
		}
		for i := range outs {
			got, err := x.take(end.Get(i), t.Out(i), resultName(name, i, len(outs)), nil)
			if err != nil {
				zero()
				return fmt.Errorf("the plugin of %s: %s gave what it can't: %w", a.name, name, err)
			}
			outs[i].Set(got)
		}
		return nil
	})
	if errors.Is(err, luavm.ErrStopped) {
		return outs, err // and with it the interpreter
	}
	a.put(x)
	if le, ok := errors.AsType[*rt.Error](err); ok {
		err = asError(le.Value())
	}
	return outs, err
}

var tBytes = reflect.TypeFor[[]byte]()

func resultName(name string, i, n int) string {
	if n == 1 || i == 0 {
		return name + "()"
	}
	return fmt.Sprintf("%s() %d", name, i+1)
}

// call1 is run for a method of the adapter itself.
func (a *Adapter) method(name string, fn any, in ...reflect.Value) []reflect.Value {
	if err := a.Load(); err != nil {
		t := reflect.TypeOf(fn)
		outs := make([]reflect.Value, t.NumOut())
		for i := range outs {
			outs[i] = reflect.New(t.Out(i)).Elem()
			if t.Out(i) == tError {
				outs[i].Set(reflect.ValueOf(&err).Elem())
			}
		}
		return outs
	}
	outs, _ := a.run([]string{name}, &later{}, in, reflect.TypeOf(fn))
	return outs
}

func errOf(v reflect.Value) error { err, _ := v.Interface().(error); return err }

// ---- harness.Adapter

func (a *Adapter) Info() harness.Info {
	a.Load()
	in := a.static.Info
	if in.Name == "" { // its script can't be read: Load says why
		in = harness.Info{Name: a.name, Label: a.name, Short: a.name, Binary: a.name, Rank: 1 << 20} // never the default
	}
	return in
}

func (a *Adapter) Auth() harness.Auth {
	a.Load()
	au := a.static.Auth
	if au.Host != nil {
		h := *au.Host
		au.Host = &h
	}
	return au
}

func (a *Adapter) Events() harness.Events   { a.Load(); return a.static.Events }
func (a *Adapter) Status() harness.Status   { a.Load(); return a.static.Status }
func (a *Adapter) Context() harness.Context { a.Load(); return a.static.Context }
func (a *Adapter) UI() harness.UI           { a.Load(); return a.static.UI }

func (a *Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	o := a.method("install", (*Adapter)(nil).Install, reflect.ValueOf(in))
	i := o[0].Interface().(harness.Install)
	err := errOf(o[1])
	if err == nil && i.Layer != nil {
		err = a.declared.within("install: its layer's hosts", i.Layer.Hosts)
	}
	return i, err
}

func (a *Adapter) Configure(in harness.Input) (harness.Config, error) {
	o := a.method("configure", (*Adapter)(nil).Configure, reflect.ValueOf(in))
	c, err := o[0].Interface().(harness.Config), errOf(o[1])
	if err == nil {
		for _, cr := range c.Credentials {
			if err := a.declared.within("the hosts that get "+cr.Env, cr.Hosts); err != nil {
				return harness.Config{}, err
			}
		}
		err = a.declared.within("its egress", c.Egress)
	}
	return c, err
}

func (a *Adapter) Render(d harness.Dir, files []harness.File, in harness.RenderInput) error {
	return errOf(a.method("render", (*Adapter)(nil).Render, reflect.ValueOf(&d).Elem(), reflect.ValueOf(files), reflect.ValueOf(in))[0])
}

func (a *Adapter) HasConversation(stateDir, workdir string) bool {
	return a.method("has_conversation", (*Adapter)(nil).HasConversation, reflect.ValueOf(stateDir), reflect.ValueOf(workdir))[0].Bool()
}
