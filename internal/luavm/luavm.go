// Package luavm runs agentyard's plugins, which are Lua scripts: the
// interpreter with what every kind of plugin has, and nothing of the
// computer it runs on. What a kind of plugin can do beside that is its own
// package's (internal/connectors, internal/harness/luaharness).
package luavm

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arnodel/golua/code"
	"github.com/arnodel/golua/lib/base"
	"github.com/arnodel/golua/lib/mathlib"
	"github.com/arnodel/golua/lib/packagelib"
	"github.com/arnodel/golua/lib/stringlib"
	"github.com/arnodel/golua/lib/tablelib"
	"github.com/arnodel/golua/lib/utf8lib"
	rt "github.com/arnodel/golua/runtime"
)

// VM is one interpreter. It's for one goroutine at a time.
type VM struct {
	R *rt.Runtime
	// lists is the metatable of a list that came from Go: it stays a list
	// when it's empty.
	lists *rt.Table
}

// New is an interpreter with Lua's own string, table, math and utf8, and no
// files, programs, modules or load.
func New() *VM {
	v := &VM{R: rt.New(io.Discard), lists: listMeta()}
	for _, l := range []packagelib.Loader{packagelib.LibLoader, base.LibLoader, stringlib.LibLoader, tablelib.LibLoader, mathlib.LibLoader, utf8lib.LibLoader} {
		l.Run(v.R)
	}
	env := v.R.GlobalEnv()
	for _, name := range []string{"package", "require", "dofile", "loadfile", "load", "collectgarbage", "warn"} {
		v.R.SetEnv(env, name, rt.NilValue)
	}
	return v
}

// Limits are what a script may take each time it runs. The interpreter counts
// its steps and its memory, so that a script that never ends, by mistake or
// on purpose, is over in a moment, also inside a pattern search or a string
// that doubles.
type Limits struct {
	Steps, Memory uint64
	Time          time.Duration
}

// ErrStopped is a script that took more than its limits: its interpreter
// isn't used again.
var ErrStopped = errors.New("the script was stopped")

// Def gives the script a function of ours.
func (v *VM) Def(t *rt.Table, name string, fn func([]rt.Value) ([]rt.Value, error)) {
	v.R.SetEnv(t, name, v.Func(name, fn))
}

// Func is fn for the script. An error that isn't the interpreter's own is its
// text there.
func (v *VM) Func(name string, fn func([]rt.Value) ([]rt.Value, error)) rt.Value {
	f := rt.NewGoFunction(func(th *rt.Thread, c *rt.GoCont) (rt.Cont, error) {
		th.RequireCPU(100)
		out, err := fn(c.Etc())
		if err != nil {
			if le, ok := errors.AsType[*rt.Error](err); ok {
				return nil, le
			}
			return nil, rt.NewError(rt.StringValue(err.Error()))
		}
		return c.PushingNext(th.Runtime, out...), nil
	}, name, 0, true, rt.NoYieldAcross)
	// Ours take from the script's memory what they give it (ToLua), and reach
	// only what they say.
	rt.SolemnlyDeclareCompliance(rt.ComplyCpuSafe|rt.ComplyMemSafe|rt.ComplyIoSafe|rt.ComplyTimeSafe, f)
	return rt.FunctionValue(f)
}

// Lib gives the script a table of functions that take and give plain values.
func (v *VM) Lib(name string, fns map[string]func([]any) (any, error)) *rt.Table {
	t := rt.NewTable()
	for n, f := range fns {
		v.Def(t, n, func(args []rt.Value) ([]rt.Value, error) {
			in := make([]any, len(args))
			for i, a := range args {
				x, size, err := ToGoSized(a)
				if err != nil {
					return nil, err
				}
				v.R.RequireCPU(uint64(size)) // reading it takes as long as it is
				in[i] = x
			}
			out, err := f(in)
			if err != nil {
				return nil, err
			}
			return []rt.Value{v.ToLua(out)}, nil
		})
	}
	v.R.SetEnv(v.R.GlobalEnv(), name, rt.TableValue(t))
	return t
}

// Limited runs fn within the limits. Its error is fn's own, unless it was
// stopped or broke (ErrStopped).
func (v *VM) Limited(l Limits, fn func(*rt.Thread) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = broke(fmt.Sprintf("the script broke: %.300v", p))
		}
	}()
	th := v.R.MainThread()
	ctx, err := th.CallContext(rt.RuntimeContextDef{
		HardLimits:    rt.RuntimeResources{Cpu: l.Steps, Memory: l.Memory, Millis: uint64(l.Time / time.Millisecond)},
		RequiredFlags: rt.ComplyCpuSafe | rt.ComplyMemSafe | rt.ComplyIoSafe,
	}, func() error { return fn(th) })
	if ctx != nil && ctx.Status() == rt.StatusKilled {
		return broke(fmt.Sprintf("%v: %v", ErrStopped, err))
	}
	return err
}

type broke string

func (b broke) Error() string     { return string(b) }
func (b broke) Is(err error) bool { return err == ErrStopped }

// Text is what a script's error says, of an error Limited gave.
func Text(err error) error {
	if le, ok := errors.AsType[*rt.Error](err); ok {
		if s, ok := le.Value().ToString(); ok {
			return errors.New(s)
		}
	}
	return err
}

// Compile reads a script, which errors then call name. What comes of it can
// be loaded in every interpreter.
func (v *VM) Compile(name, source string) (*code.Unit, error) {
	u, _, err := v.R.CompileLuaChunk(name, []byte(source))
	return u, err
}

// Run runs a compiled script once, for what it declares.
func (v *VM) Run(th *rt.Thread, u *code.Unit) error {
	_, err := rt.Call1(th, rt.FunctionValue(v.R.LoadLuaUnit(u, rt.TableValue(v.R.GlobalEnv()))))
	return err
}

// Common gives the script json, base64, url, html and time.
func (v *VM) Common() {
	v.Lib("json", map[string]func([]any) (any, error){
		"encode": func(in []any) (any, error) {
			b, err := json.Marshal(Arg(in, 0))
			return string(b), err
		},
		"decode": func(in []any) (any, error) {
			s, err := TextArg(in, 0)
			if err != nil {
				return nil, err
			}
			return DecodeJSON([]byte(s))
		},
		"list": func(in []any) (any, error) { // an empty table is an object; this one's a list
			l, _ := Arg(in, 0).([]any)
			return slices.Concat([]any{}, l), nil
		},
	})
	v.Lib("base64", map[string]func([]any) (any, error){
		"encode": func(in []any) (any, error) {
			s, err := TextArg(in, 0)
			return base64.StdEncoding.EncodeToString([]byte(s)), err
		},
		"url": func(in []any) (any, error) {
			s, err := TextArg(in, 0)
			return base64.RawURLEncoding.EncodeToString([]byte(s)), err
		},
		"decode": func(in []any) (any, error) { // of either kind
			s, err := TextArg(in, 0)
			if err != nil {
				return nil, err
			}
			s = strings.TrimRight(strings.NewReplacer("-", "+", "_", "/", "\n", "", "\r", "").Replace(s), "=")
			b, err := base64.RawStdEncoding.DecodeString(s)
			return string(b), err
		},
	})
	v.Lib("url", map[string]func([]any) (any, error){
		"escape": func(in []any) (any, error) {
			s, err := TextArg(in, 0)
			return url.PathEscape(s), err
		},
	})
	v.Lib("html", map[string]func([]any) (any, error){
		"text": func(in []any) (any, error) {
			s, err := TextArg(in, 0)
			return HTMLText(s), err
		},
	})
	v.Lib("time", map[string]func([]any) (any, error){
		"now":  func([]any) (any, error) { return time.Now().Format(time.RFC3339), nil },
		"unix": func([]any) (any, error) { return time.Now().Unix(), nil },
		"parse": func(in []any) (any, error) { // in seconds too, of 2027-01-01T10:00:00Z or an answer's date header
			s, err := TextArg(in, 0)
			if err != nil {
				return nil, err
			}
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				if t, err = http.ParseTime(s); err != nil {
					return nil, errors.New("that's no time")
				}
			}
			return float64(t.UnixMilli()) / 1000, nil
		},
	})
}
