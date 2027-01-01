package luavm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"

	rt "github.com/arnodel/golua/runtime"
)

const (
	maxDepth = 60       // of tables in tables
	maxValue = 32 << 20 // of one value a script gives us
)

// Arg is the i-th argument (nil: there is none).
func Arg(in []any, i int) any {
	if i < len(in) {
		return in[i]
	}
	return nil
}

// TextArg is the i-th argument, which has to be a text.
func TextArg(in []any, i int) (string, error) {
	switch v := Arg(in, i).(type) {
	case nil, map[string]any, []any:
		return "", errors.New("it takes a text")
	default:
		return Str(v), nil
	}
}

// Str is a plain value as text ("" for a table).
func Str(v any) string {
	switch v := v.(type) {
	case nil, map[string]any, []any:
		return ""
	case string:
		return v
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
			return fmt.Sprint(int64(v))
		}
	}
	return fmt.Sprint(v)
}

// Strs are a list's texts, or the one there is.
func Strs(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, len(v))
		for i := range v {
			out[i] = Str(v[i])
		}
		return out
	}
	return nil
}

// DecodeJSON reads JSON, its numbers as they are written.
func DecodeJSON(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, errors.New("that isn't JSON")
	}
	return v, nil
}

// listKey marks a list that's empty, which in Lua is any empty table.
var listKey = rt.StringValue("__list")

// ToGo is a Lua value: a table with 1, 2, 3… is a list, any other a map.
func ToGo(v rt.Value) (any, error) {
	got, _, err := ToGoSized(v)
	return got, err
}

// ToGoSized also says how much it is.
func ToGoSized(v rt.Value) (any, int, error) {
	var w walk
	got, err := w.value(v, 0)
	return got, w.size, err
}

// Hooks are how values that Lua has none of cross, for a kind of plugin that
// has such.
type Hooks struct {
	// Out gives Lua a nil, a number, a text or what isn't a plain value its
	// own way (ok false: the usual one).
	Out func(x any) (v rt.Value, ok bool)
	// In takes a Go value that the script holds.
	In func(held any) (any, error)
}

// ToGoWith is ToGoSized with h.
func ToGoWith(v rt.Value, h *Hooks) (any, int, error) {
	w := walk{hooks: h}
	got, err := w.value(v, 0)
	return got, w.size, err
}

// ToLuaWith is ToLua with h. Each list stays one when it's emptied.
func (v *VM) ToLuaWith(x any, h *Hooks) rt.Value {
	return (&giver{r: v.R, lists: v.lists, hooks: h}).value(x)
}

// walk is one value read. A few tables that hold each other twice are, read
// out, more than there's memory for, so what's read is counted.
type walk struct {
	size  int
	hooks *Hooks
}

func (w *walk) value(v rt.Value, depth int) (any, error) {
	if depth > maxDepth {
		return nil, errors.New("tables in tables too deep, or a table in itself")
	}
	if w.size += 16; w.size > maxValue {
		return nil, errors.New("that's too much at once")
	}
	if v.IsNil() {
		return nil, nil
	}
	if b, ok := v.TryBool(); ok {
		return b, nil
	}
	if n, ok := v.TryInt(); ok {
		return n, nil
	}
	if f, ok := v.TryFloat(); ok {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, errors.New("a number that isn't one")
		}
		return f, nil
	}
	if s, ok := v.TryString(); ok {
		if w.size += len(s); w.size > maxValue {
			return nil, errors.New("that's too much at once")
		}
		return s, nil
	}
	if u, ok := v.TryUserData(); ok && w.hooks != nil {
		return w.hooks.In(u.Value())
	}
	t, ok := v.TryTable()
	if !ok {
		return nil, fmt.Errorf("a %s can't leave the script", v.TypeName())
	}
	if n := t.Len(); n > 0 {
		out := make([]any, 0, min(n, 1<<16))
		for i := int64(1); i <= n; i++ {
			x, err := w.value(t.Get(rt.IntValue(i)), depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, nil
	}
	if m := t.Metatable(); m != nil && !m.Get(listKey).IsNil() {
		return []any{}, nil
	}
	out := map[string]any{}
	for k, x, ok := t.Next(rt.NilValue); ok && !k.IsNil(); k, x, ok = t.Next(k) {
		name, isName := k.TryString()
		if !isName {
			return nil, errors.New("a table has names, or 1, 2, 3…, not other keys")
		}
		y, err := w.value(x, depth+1)
		if err != nil {
			return nil, err
		}
		out[name] = y
	}
	return out, nil
}

// ToLua gives the script a value, out of its memory.
func (v *VM) ToLua(x any) rt.Value { return (&giver{r: v.R, lists: v.lists}).value(x) }

// PlainLua is ToLua for a value made before there's a script to charge.
func PlainLua(x any) rt.Value { return (&giver{lists: listMeta()}).value(x) }

// List makes t a list, also when it's empty.
func (v *VM) List(t *rt.Table) { t.SetMetatable(v.lists) }

// IsList reports whether t is a list that's empty, and not just an empty table.
func IsList(t *rt.Table) bool { m := t.Metatable(); return m != nil && !m.Get(listKey).IsNil() }

func listMeta() *rt.Table {
	m := rt.NewTable()
	m.Set(listKey, rt.BoolValue(true))
	return m
}

// giver gives a script one value.
type giver struct {
	r     *rt.Runtime // whose memory it takes (nil: nobody's)
	lists *rt.Table
	hooks *Hooks
}

func (g *giver) take(n int) {
	if g.r != nil {
		g.r.RequireCPU(1)
		g.r.RequireBytes(n)
	}
}

func (g *giver) value(v any) rt.Value {
	if g.hooks != nil {
		switch v.(type) {
		case bool, int64, float64, []any, map[string]any:
		default:
			if x, ok := g.hooks.Out(v); ok {
				g.take(64)
				return x
			}
		}
	}
	switch v := v.(type) {
	case nil:
		return rt.NilValue
	case bool:
		return rt.BoolValue(v)
	case int64:
		return rt.IntValue(v)
	case float64:
		return rt.FloatValue(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return rt.IntValue(i)
		}
		f, _ := v.Float64()
		return rt.FloatValue(f)
	case string:
		g.take(len(v))
		return rt.StringValue(v)
	case []any:
		g.take(64 + 32*len(v))
		t := rt.NewTable()
		n := int64(0)
		for _, y := range v {
			x := g.value(y)
			if x.IsNil() {
				continue // a hole would end the list
			}
			n++
			t.Set(rt.IntValue(n), x)
		}
		if n == 0 || g.hooks != nil {
			t.SetMetatable(g.lists)
		}
		return rt.TableValue(t)
	case map[string]any:
		g.take(64 + 64*len(v))
		t := rt.NewTable()
		for k, y := range v {
			if x := g.value(y); !x.IsNil() {
				g.take(len(k))
				t.Set(rt.StringValue(k), x)
			}
		}
		return rt.TableValue(t)
	}
	return rt.StringValue(fmt.Sprint(v))
}

// Fields is what a table given to one of the functions above has, which may
// be only these: a misspelt one is an error, not something left out.
func Fields(what string, args []rt.Value, names ...string) (map[string]any, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("%s { … } takes a table", what)
	}
	v, err := ToGo(args[0])
	if err != nil {
		return nil, fmt.Errorf("%s: %v", what, err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s { … } takes a table with %s", what, strings.Join(names, ", "))
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(names, k) {
			return nil, fmt.Errorf("%s has no %q: it has %s", what, k, strings.Join(names, ", "))
		}
	}
	return m, nil
}

// ---- html

var (
	unseen  = regexp.MustCompile(`(?is)<!--.*?-->|<(script|style|head|title)\b.*?</(script|style|head|title)\s*>`)
	breaks  = regexp.MustCompile(`(?i)<\s*(br|/p|/div|/tr|/li|/h[1-6]|/table|hr)\b[^>]*>`)
	tags    = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces  = regexp.MustCompile(`[ \t\r\x{a0}]+`)
	paraGap = regexp.MustCompile(`\n\s*\n\s*`)
)

// HTMLText is what a page or a mail says, without its looks.
func HTMLText(s string) string {
	s = unseen.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = breaks.ReplaceAllString(s, "\n")
	s = html.UnescapeString(tags.ReplaceAllString(s, ""))
	s = spaces.ReplaceAllString(s, " ")
	return strings.TrimSpace(paraGap.ReplaceAllString(strings.ReplaceAll(s, "\n ", "\n"), "\n\n"))
}
