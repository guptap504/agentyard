package luaharness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/luavm"
)

// shape is what a script expects of a JSON text, read as Go reads it into a
// struct: names in any case, fields it doesn't know left alone, a field of
// another type an error that leaves the rest. A field is
//
//	"string", "integer", "number", "boolean"
//	"time"    an RFC 3339 time, in milliseconds since 1970
//	"secret"  a text that comes sealed
//	"name"    what its user is called, such as an account: a text also when
//	          it's as long as a key, up to 64 characters
//	"any"     whatever it is
//	"raw"     its JSON
//	{ name = … }, { ["*"] = … }, { … }   an object, one with any names, a list
//
// and nil when it isn't there.
type shape struct {
	typ    reflect.Type
	kind   string
	fields []shapeField // an object's
	elem   *shape       // a list's or a map's
}

type shapeField struct {
	name string
	of   *shape
}

var shapeTypes = map[string]reflect.Type{
	"string": reflect.TypeFor[*string](), "secret": reflect.TypeFor[*string](), "name": reflect.TypeFor[*string](),
	"integer": reflect.TypeFor[*int64](), "number": reflect.TypeFor[*float64](),
	"boolean": reflect.TypeFor[*bool](), "time": reflect.TypeFor[*time.Time](),
	"any": reflect.TypeFor[any](), "raw": reflect.TypeFor[json.RawMessage](),
}

func shapeOf(v any, at string) (*shape, error) {
	switch v := v.(type) {
	case string:
		t, ok := shapeTypes[v]
		if !ok {
			return nil, fmt.Errorf("%s: %q is no kind: %s", at, v, strings.Join(slices.Sorted(maps.Keys(shapeTypes)), ", "))
		}
		return &shape{typ: t, kind: v}, nil
	case []any:
		if len(v) != 1 {
			return nil, fmt.Errorf("%s: a list has one kind: { \"string\" }", at)
		}
		e, err := shapeOf(v[0], at+"[]")
		if err != nil {
			return nil, err
		}
		return &shape{typ: reflect.SliceOf(plainType(e)), kind: "list", elem: e}, nil
	case map[string]any:
		if e, ok := v["*"]; ok && len(v) == 1 {
			s, err := shapeOf(e, at+".*")
			if err != nil {
				return nil, err
			}
			return &shape{typ: reflect.MapOf(reflect.TypeFor[string](), plainType(s)), kind: "map", elem: s}, nil
		}
		s := &shape{kind: "object"}
		var fs []reflect.StructField
		for i, name := range slices.Sorted(maps.Keys(v)) {
			if name == "" || name == "-" || strings.ContainsAny(name, "\",\\`") {
				return nil, fmt.Errorf("%s: %q is no name", at, name)
			}
			f, err := shapeOf(v[name], at+"."+name)
			if err != nil {
				return nil, err
			}
			s.fields = append(s.fields, shapeField{name, f})
			fs = append(fs, reflect.StructField{Name: fmt.Sprintf("F%d", i), Type: f.typ, Tag: reflect.StructTag(fmt.Sprintf(`json:"%[1]s" toml:"%[1]s"`, name))})
		}
		s.typ = reflect.PointerTo(reflect.StructOf(fs))
		return s, nil
	}
	return nil, fmt.Errorf("%s: a kind, such as \"string\", or a table of them", at)
}

// plainType is s's without the pointer that tells a field that isn't there.
func plainType(s *shape) reflect.Type {
	if s.typ.Kind() == reflect.Pointer && s.kind != "object" {
		return s.typ.Elem()
	}
	return s.typ
}

// guard refuses a shape that would have a secret come as text.
func (s *shape) guard() error {
	for _, f := range s.fields {
		if (f.of.kind == "string" || f.of.kind == "name" || f.of.kind == "any") && secretName(f.name) {
			return fmt.Errorf("%s may be a login: its kind is \"secret\"", f.name)
		}
		if err := f.of.guard(); err != nil {
			return err
		}
	}
	if s.elem != nil {
		return s.elem.guard()
	}
	return nil
}

// read reads b, that of the sealed text in (nil: it wasn't), as s: what there
// is of it also with an error.
func (x *instance) read(s *shape, b []byte, in *sealed) (rt.Value, error) {
	return x.readBy(s, b, in, json.Unmarshal)
}

func (x *instance) readBy(s *shape, b []byte, in *sealed, unmarshal func([]byte, any) error) (rt.Value, error) {
	x.vm.R.RequireCPU(uint64(len(b)))
	p := reflect.New(s.typ)
	err := unmarshal(b, p.Interface())
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) && strings.Contains(wrong.Type.String(), "struct {") { // ours, and nothing to show
		at := "an object"
		if wrong.Field != "" {
			at = wrong.Field + ", an object"
		}
		err = fmt.Errorf("json: cannot unmarshal %s into %s", wrong.Value, at)
	}
	if in != nil {
		err = withoutValue(err)
	}
	return x.giveShape(s, p.Elem(), in), err
}

// withoutValue is an error of reading a sealed text that says nothing of what
// stands in it: a login may stand where a time or a number belongs.
func withoutValue(err error) error {
	if _, ok := errors.AsType[*time.ParseError](err); ok {
		return errors.New("json: what should be a time isn't one")
	}
	if wrong, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		said := *wrong
		said.Value, _, _ = strings.Cut(said.Value, " ") // "number 12"
		return &said
	}
	return err
}

// named is in for what's under name in it.
func (s *sealed) named(name string) *sealed {
	if s == nil || s.hide || !secretName(name) && !secretsUnder(name) {
		return s
	}
	return &sealed{in: s.in, from: s.from, hide: true, made: s.made}
}

func (x *instance) giveShape(s *shape, v reflect.Value, in *sealed) rt.Value {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return rt.NilValue
		}
		v = v.Elem()
	}
	switch s.kind {
	case "secret":
		from := fromInput
		if in != nil {
			from = in.from
		}
		return x.hold(x.call.seal([]byte(v.String()), from))
	case "string", "name":
		if t := v.String(); in != nil && (in.hide || looksSecret(t) && (s.kind != "name" || secretAsName(t))) {
			return x.hold(in.part([]byte(v.String())))
		}
		x.vm.R.RequireBytes(v.Len())
		return rt.StringValue(v.String())
	case "integer":
		return rt.IntValue(v.Int())
	case "number":
		return rt.FloatValue(v.Float())
	case "boolean":
		return rt.BoolValue(v.Bool())
	case "time":
		if v.Interface().(time.Time).IsZero() {
			return rt.NilValue
		}
		return x.give(v, false)
	case "raw":
		if v.IsNil() {
			return rt.NilValue
		}
		if in != nil {
			return x.hold(in.part(v.Bytes()))
		}
		x.vm.R.RequireBytes(v.Len())
		return rt.StringValue(string(v.Bytes()))
	case "any":
		if v.IsNil() {
			return rt.NilValue
		}
		got := v.Interface()
		if in != nil {
			got = x.cover(got, in.from, in.hide)
		}
		return x.vm.ToLuaWith(got, x.exact())
	case "list", "map":
		if v.IsNil() {
			return rt.NilValue
		}
		x.vm.R.RequireBytes(64 + 64*v.Len())
		t := rt.NewTable()
		if s.kind == "map" {
			for it := v.MapRange(); it.Next(); {
				if in != nil && secretAsName(it.Key().String()) {
					continue
				}
				t.Set(rt.StringValue(it.Key().String()), x.orNull(s.elem, x.giveShape(s.elem, it.Value(), in.named(it.Key().String()))))
			}
			return rt.TableValue(t)
		}
		x.vm.List(t)
		for i := range v.Len() {
			t.Set(rt.IntValue(int64(i+1)), x.orNull(s.elem, x.giveShape(s.elem, v.Index(i), in)))
		}
		return rt.TableValue(t)
	}
	x.vm.R.RequireBytes(64 + 64*len(s.fields))
	t := rt.NewTable()
	for i, f := range s.fields {
		under := in
		if f.of.kind != "object" || secretsUnder(f.name) { // an object's own names say what each is
			under = in.named(f.name)
		}
		if y := x.giveShape(f.of, v.Field(i), under); !y.IsNil() {
			t.Set(rt.StringValue(f.name), y)
		}
	}
	return rt.TableValue(t)
}

// orNull is v, an item of a list or a map, where Lua would have none for nil:
// an object with nothing in it, or JSON's null.
func (x *instance) orNull(s *shape, v rt.Value) rt.Value {
	if !v.IsNil() {
		return v
	}
	if s.kind == "object" {
		return rt.TableValue(rt.NewTable())
	}
	return x.nullValue
}

// exact has JSON cross as it is: null is json.null, and a number Lua would
// write another way keeps its own.
func (x *instance) exact() *luavm.Hooks {
	return &luavm.Hooks{Out: func(v any) (rt.Value, bool) {
		switch v := v.(type) {
		case nil:
			return x.nullValue, true
		case json.Number:
			if i, err := v.Int64(); err == nil && fmt.Sprint(i) == v.String() {
				return rt.IntValue(i), true
			}
			return x.hold(v), true
		case *sealed:
			return x.hold(v), true
		}
		return rt.NilValue, false
	}}
}

// both is where a text is from that has some from each. What came with the
// input may go in any file, so it's as if it came from the other.
func both(a, b string) string {
	switch {
	case a == b || b == "" || b == fromInput && strings.HasPrefix(a, fromHome):
		return a
	case a == "" || a == fromInput && strings.HasPrefix(b, fromHome):
		return b
	}
	if isLogin(a) && isLogin(b) {
		return fromReply
	}
	if to, ok := beside(a, b); ok {
		return to
	}
	return fromMixed
}

// write is v as JSON, with the names in order before the others, which are
// sorted. from is where the sealed texts in it are from ("": there are none).
func (x *instance) write(v rt.Value, order []string, file bool) (b []byte, from string, err error) {
	got, n, err := luavm.ToGoWith(v, x.hooks(func(s *sealed) (any, error) {
		if s.in != x.call {
			return nil, errOld
		}
		from = both(from, s.from)
		return string(s.b), nil
	}))
	x.vm.R.RequireCPU(uint64(n))
	if err != nil {
		return nil, "", err
	}
	if len(order) > 0 {
		got = ordered(got, order)
	}
	if file {
		if b, err = json.MarshalIndent(got, "", "  "); err == nil {
			b = append(b, '\n')
		}
	} else {
		b, err = json.Marshal(got)
	}
	x.vm.R.RequireBytes(len(b))
	return b, from, err
}

// inOrder is an object whose names are written in an order of its own.
type inOrder struct {
	names []string
	of    map[string]any
}

func (o inOrder) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, n := range o.names {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(n)
		v, err := json.Marshal(o.of[n])
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func ordered(v any, order []string) any {
	switch v := v.(type) {
	case []any:
		for i := range v {
			v[i] = ordered(v[i], order)
		}
	case map[string]any:
		o := inOrder{of: v}
		for _, n := range order {
			if _, ok := v[n]; ok {
				o.names = append(o.names, n)
			}
		}
		for _, n := range slices.Sorted(maps.Keys(v)) {
			v[n] = ordered(v[n], order)
			if !slices.Contains(order, n) {
				o.names = append(o.names, n)
			}
		}
		return o
	}
	return v
}

// object reads an object as it is, or nil for null.
func object(b []byte) (map[string]any, error) {
	var v map[string]any
	err := json.Unmarshal(b, &v)
	return v, err
}

var errText = errors.New("it takes a text")
