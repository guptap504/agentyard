package luaharness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/luavm"
)

// The codec turns what the harness interface is made of into Lua and back, by
// each type's fields, so that a field added there is there for scripts too:
// OSCApp is osc_app. A duration is in seconds and a time in milliseconds since
// 1970 (the year 1 is no time). nil and an empty list stay apart: a field that's left out is nil, and
// {} is empty.

var (
	tDuration = reflect.TypeFor[time.Duration]()
	tTime     = reflect.TypeFor[time.Time]()
	tError    = reflect.TypeFor[error]()
	tContext  = reflect.TypeFor[context.Context]()
	tHostEnv  = reflect.TypeFor[harness.HostEnv]()
	tDir      = reflect.TypeFor[harness.Dir]()
	tServer   = reflect.TypeFor[harness.MCPServer]()
	tInput    = reflect.TypeFor[harness.Input]()
	tFile     = reflect.TypeFor[harness.File]()
)

// field is one of a struct's, those of an embedded struct among them.
type field struct {
	name  string // in Lua
	index []int
	typ   reflect.Type
}

var fieldsOf sync.Map // reflect.Type → []field

func structFields(t reflect.Type) []field {
	if f, ok := fieldsOf.Load(t); ok {
		return f.([]field)
	}
	var out []field
	for _, f := range reflect.VisibleFields(t) {
		if f.Anonymous && f.Type.Kind() == reflect.Struct || !f.IsExported() {
			continue
		}
		out = append(out, field{snake(f.Name), f.Index, f.Type})
	}
	fieldsOf.Store(t, out)
	return out
}

// snake is a field's name in Lua: HasConversation is has_conversation, and
// OSCApp osc_app.
func snake(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if unicode.IsUpper(c) && i > 0 && (!unicode.IsUpper(r[i-1]) || i+1 < len(r) && unicode.IsLower(r[i+1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

// held is the Go value a script holds.
func held[T any](v rt.Value) (T, bool) {
	if u, ok := v.TryUserData(); ok {
		x, ok := u.Value().(T)
		return x, ok
	}
	var none T
	return none, false
}

// ---- to Lua

// give is v for the script. secret: its bytes are sealed.
func (x *instance) give(v reflect.Value, secret bool) rt.Value {
	r := x.vm.R
	t := v.Type()
	switch t {
	case tDuration:
		return rt.FloatValue(time.Duration(v.Int()).Seconds())
	case tTime:
		return rt.IntValue(v.Interface().(time.Time).UnixMilli())
	}
	switch t.Kind() {
	case reflect.Bool:
		return rt.BoolValue(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rt.IntValue(v.Int())
	case reflect.Float32, reflect.Float64:
		return rt.FloatValue(v.Float())
	case reflect.String:
		r.RequireBytes(v.Len())
		return rt.StringValue(v.String())
	case reflect.Pointer:
		if v.IsNil() {
			return rt.NilValue
		}
		return x.give(v.Elem(), secret)
	case reflect.Slice:
		if v.IsNil() && !secret {
			return rt.NilValue
		}
		if t.Elem().Kind() == reflect.Uint8 {
			if secret {
				from := fromLogin
				if !x.call.logins {
					from = fromInput
				}
				return x.hold(x.call.seal(v.Bytes(), from))
			}
			r.RequireBytes(v.Len())
			return rt.StringValue(string(v.Bytes()))
		}
		r.RequireBytes(64 + 32*v.Len())
		out := rt.NewTable()
		x.vm.List(out)
		for i := range v.Len() {
			out.Set(rt.IntValue(int64(i+1)), x.giveItem(v.Index(i), secret))
		}
		return rt.TableValue(out)
	case reflect.Map:
		if v.IsNil() {
			return rt.NilValue
		}
		r.RequireBytes(64 + 64*v.Len())
		out := rt.NewTable()
		for it := v.MapRange(); it.Next(); {
			out.Set(rt.StringValue(it.Key().String()), x.giveItem(it.Value(), secret))
		}
		return rt.TableValue(out)
	case reflect.Struct:
		fs := structFields(t)
		r.RequireBytes(64 + 64*len(fs))
		out := rt.NewTable()
		for _, f := range fs {
			fv := v.FieldByIndex(f.index)
			if t == tServer && f.name != "name" {
				x.giveServer(out, f.name, fv)
				continue
			}
			if t == tFile && f.name == "content" { // what was sealed when it was planned may be in it
				out.Set(rt.StringValue(f.name), x.hold(x.call.seal([]byte(fv.String()), fromInput)))
				continue
			}
			if y := x.give(fv, secret); !y.IsNil() {
				out.Set(rt.StringValue(f.name), y)
			}
		}
		return rt.TableValue(out)
	case reflect.Func:
		if v.IsNil() {
			return rt.NilValue
		}
		return x.giveFunc(v, t)
	case reflect.Interface:
		if v.IsNil() {
			return rt.NilValue
		}
		switch t {
		case tError:
			return x.hold(&failure{v.Interface().(error)})
		case tHostEnv:
			return x.hostTable(v.Interface().(harness.HostEnv))
		case tDir:
			x.call.home = v.Interface().(harness.Dir)
			return x.homeTable
		}
		return x.give(v.Elem(), secret)
	}
	panic(fmt.Sprintf("luaharness: no Lua for a %s", t))
}

// giveItem is give for what's in a list or a map, where a plain value that's nil
// is JSON's null.
func (x *instance) giveItem(v reflect.Value, secret bool) rt.Value {
	if v.Kind() == reflect.Interface && v.NumMethod() == 0 && v.IsNil() {
		return x.nullValue
	}
	return x.give(v, secret)
}

// giveServer is a field of an MCP server the user set up. Its variables may
// be keys, and what looks like one in its command or address is sealed too:
// a script has only to pass them on.
func (x *instance) giveServer(out *rt.Table, name string, v reflect.Value) {
	guard := func(s string, always bool) rt.Value {
		if always || looksSecret(s) {
			return x.hold(x.call.seal([]byte(s), fromInput))
		}
		x.vm.R.RequireBytes(len(s))
		return rt.StringValue(s)
	}
	var y rt.Value
	switch v.Kind() {
	case reflect.String:
		y = guard(v.String(), false)
	case reflect.Slice:
		if v.IsNil() {
			return
		}
		t := rt.NewTable()
		x.vm.List(t)
		for i := range v.Len() {
			t.Set(rt.IntValue(int64(i+1)), guard(v.Index(i).String(), false))
		}
		y = rt.TableValue(t)
	case reflect.Map:
		if v.IsNil() {
			return
		}
		t := rt.NewTable()
		for it := v.MapRange(); it.Next(); {
			t.Set(rt.StringValue(it.Key().String()), guard(it.Value().String(), true))
		}
		y = rt.TableValue(t)
	}
	out.Set(rt.StringValue(name), y)
}

// giveFunc is a function that came with the input. What it gives comes back in
// the same order, an error last.
func (x *instance) giveFunc(v reflect.Value, t reflect.Type) rt.Value {
	c := x.call
	return x.vm.Func("input", func(args []rt.Value) ([]rt.Value, error) {
		if x.call != c {
			return nil, errors.New("a function of the input is good only for the call it was given in")
		}
		in := make([]reflect.Value, t.NumIn())
		n := 0
		for i := range in {
			if t.In(i) == tContext {
				in[i] = reflect.ValueOf(c.ctx)
				continue
			}
			arg := rt.NilValue
			if n < len(args) {
				arg = args[n]
			}
			n++
			var err error
			if in[i], err = x.take(arg, t.In(i), "its argument", nil); err != nil {
				return nil, err
			}
		}
		if err := x.a.checkCallback(c, t, in); err != nil {
			return nil, err
		}
		outs := v.Call(in)
		got := make([]rt.Value, len(outs))
		for i, o := range outs {
			got[i] = x.give(o, false)
		}
		if c.getenvSeen(t) && len(in) == 1 && len(outs) == 1 {
			y, err := x.envValue(in[0].String(), outs[0].String())
			return []rt.Value{y}, err
		}
		return got, nil
	})
}

// ---- from Lua

// later names a function of the script and what it gets first: how a function
// that's called after its maker has ended is given, for whichever interpreter
// is free then.
type later struct {
	name  string
	bound []any
	home  string
	roots []string
	// By where it's called from: it's about a login of the host's, or what
	// it's given may hold one.
	logins, sealed bool
}

// take is v as a t. at names it for errors; path is where a function in it is
// found in the script (nil: it isn't the script's own table).
func (x *instance) take(v rt.Value, t reflect.Type, at string, path []string) (reflect.Value, error) {
	out := reflect.New(t).Elem()
	bad := func(want string) (reflect.Value, error) {
		if _, ok := held[*sealed](v); ok {
			return out, fmt.Errorf("%s: %w", at, errSealed)
		}
		return out, fmt.Errorf("%s is %s, not a %s", at, want, v.TypeName())
	}
	if v.IsNil() {
		return out, nil
	}
	switch t {
	case tDuration:
		f, ok := v.TryFloat()
		if n, isInt := v.TryInt(); isInt {
			f, ok = float64(n), true
		}
		if !ok {
			return bad("a number of seconds")
		}
		out.SetInt(int64(math.Round(f * float64(time.Second))))
		return out, nil
	case tTime:
		n, ok := v.TryInt()
		if !ok {
			return bad("a time in milliseconds")
		}
		out.Set(reflect.ValueOf(time.UnixMilli(n)))
		return out, nil
	case tError:
		out.Set(reflect.ValueOf(asError(v)))
		return out, nil
	}
	if u, ok := v.TryUserData(); ok { // a Go value made for just this
		if g := reflect.ValueOf(u.Value()); g.IsValid() && g.Type() == t {
			return g, nil
		}
	}
	switch t.Kind() {
	case reflect.Bool:
		b, ok := v.TryBool()
		if !ok {
			return bad("true or false")
		}
		out.SetBool(b)
	case reflect.Int, reflect.Int64:
		n, ok := v.TryInt()
		if f, isF := v.TryFloat(); isF && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
			n, ok = int64(f), true
		}
		if !ok {
			return bad("a whole number")
		}
		out.SetInt(n)
	case reflect.String:
		s, ok := v.TryString()
		if !ok {
			if l, isSealed := held[*sealed](v); isSealed {
				s, err := x.call.open(l, mayGo(at))
				if err != nil {
					return out, fmt.Errorf("%s: %w", at, err)
				}
				out.SetString(s)
				return out, nil
			}
			return bad("a text")
		}
		out.SetString(s)
	case reflect.Pointer:
		e, err := x.take(v, t.Elem(), at, path)
		if err != nil {
			return out, err
		}
		p := reflect.New(t.Elem())
		p.Elem().Set(e)
		out.Set(p)
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			s, ok := v.TryString()
			if !ok {
				return bad("a text")
			}
			out.SetBytes([]byte(s))
			return out, nil
		}
		tb, ok := v.TryTable()
		if !ok {
			return bad("a list")
		}
		n := int(tb.Len())
		if k, _, more := tb.Next(rt.NilValue); n == 0 && more && !k.IsNil() {
			return out, fmt.Errorf("%s is a list, not a table with names", at)
		}
		x.vm.R.RequireBytes(n * int(t.Elem().Size()))
		l := reflect.MakeSlice(t, n, n)
		for i := range n {
			e, err := x.take(tb.Get(rt.IntValue(int64(i+1))), t.Elem(), fmt.Sprintf("%s[%d]", at, i+1), sub(path, fmt.Sprint(i+1)))
			if err != nil {
				return out, err
			}
			l.Index(i).Set(e)
		}
		out.Set(l)
	case reflect.Map:
		tb, ok := v.TryTable()
		if !ok {
			return bad("a table")
		}
		m := reflect.MakeMap(t)
		for k, y, ok := tb.Next(rt.NilValue); ok && !k.IsNil(); k, y, ok = tb.Next(k) {
			name, isName := k.TryString()
			if !isName {
				return out, fmt.Errorf("%s has names, not other keys", at)
			}
			e, err := x.take(y, t.Elem(), at+"."+name, sub(path, name))
			if err != nil {
				return out, err
			}
			m.SetMapIndex(reflect.ValueOf(name).Convert(t.Key()), e)
		}
		out.Set(m)
	case reflect.Struct:
		tb, ok := v.TryTable()
		if !ok {
			return bad("a table")
		}
		fs := structFields(t)
		known := 0
		for _, f := range fs {
			y := tb.Get(rt.StringValue(f.name))
			if y.IsNil() {
				continue
			}
			known++
			e, err := x.take(y, f.typ, at+"."+f.name, sub(path, f.name))
			if err != nil {
				return out, err
			}
			out.FieldByIndex(f.index).Set(e)
		}
		return out, checkNames(tb, fs, known, at)
	case reflect.Func:
		return x.takeFunc(v, t, at, path)
	case reflect.Interface:
		if t.NumMethod() > 0 {
			return out, fmt.Errorf("%s: a script can't give a %s", at, t)
		}
		got, n, err := luavm.ToGoWith(v, x.hooks(func(s *sealed) (any, error) { return nil, errSealed }))
		x.vm.R.RequireCPU(uint64(n))
		if err != nil {
			return out, fmt.Errorf("%s: %w", at, err)
		}
		if got != nil {
			out.Set(reflect.ValueOf(got))
		}
	default:
		return out, fmt.Errorf("%s: a script can't give a %s", at, t)
	}
	return out, nil
}

// checkNames is an error for a name that's none of fs: a misspelt one isn't
// just left out.
func checkNames(tb *rt.Table, fs []field, known int, at string) error {
	n := 0
	for k, _, ok := tb.Next(rt.NilValue); ok && !k.IsNil(); k, _, ok = tb.Next(k) {
		n++
	}
	if n == known {
		return nil
	}
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.name
	}
next:
	for k, _, ok := tb.Next(rt.NilValue); ok && !k.IsNil(); k, _, ok = tb.Next(k) {
		s, _ := k.ToString()
		for _, f := range names {
			if f == s {
				continue next
			}
		}
		return fmt.Errorf("%s has no %q: it has %s", at, s, strings.Join(names, ", "))
	}
	return nil
}

// mayGo says which sealed texts may be put in the field at.
func mayGo(at string) func(from string) bool {
	return func(from string) bool {
		switch {
		case strings.HasSuffix(at, ".access_token"):
			return from == fromLogin
		case strings.Contains(at, "().pass.headers."):
			return from == fromLogin
		case strings.HasSuffix(at, ".content"), strings.Contains(at, ".command["), strings.HasSuffix(at, ".url"), strings.Contains(at, ".env."):
			return from == fromInput
		}
		return false
	}
}

func sub(path []string, name string) []string {
	if path == nil {
		return nil
	}
	return append(path[:len(path):len(path)], name)
}

// takeFunc is a function of the script's for Go: one of its own table, by
// where it is there, or a later.
func (x *instance) takeFunc(v rt.Value, t reflect.Type, at string, path []string) (reflect.Value, error) {
	l, ok := held[*later](v)
	if !ok {
		if _, isFn := v.TryCallable(); !isFn {
			return reflect.Value{}, fmt.Errorf("%s is a function", at)
		}
		if path == nil {
			return reflect.Value{}, fmt.Errorf("%s: it's called after this has ended, so give it as later(\"name\", …), with the function in functions", at)
		}
		l = &later{}
	} else {
		path = []string{"functions", l.name}
		own := *l
		l = &own
	}
	l.logins, l.sealed = strings.HasPrefix(at, "auth.host.") || t == tServe, strings.HasPrefix(at, "context.project_mcp[")
	switch t {
	case tServe:
		return reflect.ValueOf(x.a.serve(path, l)), nil
	case tLookup:
		return reflect.ValueOf(x.a.lookup(path, l)), nil
	}
	for i := range t.NumIn() {
		if k := t.In(i); k.Kind() == reflect.Interface && k != tContext && k != tHostEnv && k != tDir {
			return reflect.Value{}, fmt.Errorf("%s: a script can't be asked that yet", at)
		}
	}
	return x.a.function(path, t, l), nil
}

// ---- errors

// failure is a Go error as a script has it.
type failure struct{ err error }

// asError is what a script gave or raised as an error.
func asError(v rt.Value) error {
	if f, ok := held[*failure](v); ok {
		return f.err
	}
	s, ok := v.ToString()
	if !ok {
		s = "an error that's a " + v.TypeName()
	}
	return errors.New(s)
}

// ---- plain values, as they are

// null is JSON's null, which in Lua would be a field that isn't there.
type null struct{}

// hooks are how JSON's null and numbers, and sealed texts, cross: open opens
// one.
func (x *instance) hooks(open func(*sealed) (any, error)) *luavm.Hooks {
	return &luavm.Hooks{In: func(v any) (any, error) {
		switch v := v.(type) {
		case null:
			return nil, nil
		case json.Number:
			return v, nil
		case *sealed:
			return open(v)
		case *rawJSON:
			s, err := open(v.s)
			if t, ok := s.(string); ok && err == nil {
				return json.RawMessage(t), nil
			}
			return nil, err
		}
		return nil, errors.New("that can't leave the script")
	}}
}
