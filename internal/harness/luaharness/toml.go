package luaharness

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/luavm"
)

// tomlOnly is a value of TOML's that Lua has none of (a date, nan, inf): a
// script can only put it back.
type tomlOnly struct{ v any }

// tomlLib reads and writes TOML as jsonLib does JSON: what may be a secret in
// a sealed text comes sealed, and what has something sealed in it is.
func (x *instance) tomlLib(lib addLib, str giveText, raise func(error) error) {
	lib("toml", map[string]func([]rt.Value) ([]rt.Value, error){
		// object reads all of it as it is, raising Go's own error.
		"object": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			v := map[string]any{}
			if _, err := toml.Decode(string(b), &v); err != nil {
				return nil, raise(tomlError(err, s))
			}
			got := fromTOML(v)
			if s != nil {
				got = x.cover(got, s.from, s.hide)
			}
			return []rt.Value{x.vm.ToLuaWith(got, x.tomlHooks(nil))}, nil
		},
		// read gives what fits the shape (json.shape), and the error there was.
		"read": func(args []rt.Value) ([]rt.Value, error) {
			b, sl, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			s, err := x.shapeArg(arg(args, 1))
			if err != nil {
				return nil, err
			}
			if s.kind != "object" && s.kind != "map" || s.hasJSON() {
				return nil, errors.New("TOML is read as a table of names, with no \"any\" or \"raw\" in it: toml.object gives all there is")
			}
			if sl != nil {
				if err := s.guard(); err != nil {
					return nil, err
				}
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			p := reflect.New(s.typ)
			if s.kind == "object" {
				p.Elem().Set(reflect.New(s.typ.Elem()))
			}
			_, err = toml.Decode(string(b), p.Interface())
			v := x.giveShape(s, p.Elem(), sl)
			if err != nil {
				return []rt.Value{v, x.hold(&failure{tomlError(err, sl)})}, nil
			}
			return []rt.Value{v}, nil
		},
		// encode writes a table, its names sorted.
		"encode": func(args []rt.Value) ([]rt.Value, error) {
			from := ""
			got, n, err := luavm.ToGoWith(arg(args, 0), x.tomlHooks(func(s *sealed) (any, error) {
				if s.in != x.call {
					return nil, errOld
				}
				from = both(from, s.from)
				return string(s.b), nil
			}))
			x.vm.R.RequireCPU(uint64(n))
			if err != nil {
				return nil, raise(err)
			}
			m, ok := got.(map[string]any)
			if !ok {
				return nil, errors.New("TOML is a table with names")
			}
			var b bytes.Buffer
			if err := toml.NewEncoder(&b).Encode(m); err != nil {
				return nil, raise(err)
			}
			if from == "" {
				return str(b.String()), nil
			}
			x.vm.R.RequireBytes(b.Len())
			s := x.call.seal(b.Bytes(), from)
			s.made = true
			return []rt.Value{x.hold(s)}, nil
		},
	})
}

// tomlHooks are how what's only TOML's, and sealed texts, cross.
func (x *instance) tomlHooks(open func(*sealed) (any, error)) *luavm.Hooks {
	in := x.hooks(open).In
	return &luavm.Hooks{
		Out: func(v any) (rt.Value, bool) {
			switch v.(type) {
			case *sealed, tomlOnly:
				return x.hold(v), true
			}
			return rt.NilValue, false
		},
		In: func(v any) (any, error) {
			if t, ok := v.(tomlOnly); ok {
				return t.v, nil
			}
			return in(v)
		},
	}
}

// fromTOML is a value as it was read, of plain values and tomlOnly.
func fromTOML(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k := range v {
			v[k] = fromTOML(v[k])
		}
	case []any:
		for i := range v {
			v[i] = fromTOML(v[i])
		}
	case []map[string]any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = fromTOML(v[i])
		}
		return out
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return tomlOnly{v}
		}
	case time.Time:
		return tomlOnly{v}
	}
	return v
}

// hasJSON reports whether some of s is of a kind only JSON is read as.
func (s *shape) hasJSON() bool {
	for _, f := range s.fields {
		if f.of.hasJSON() {
			return true
		}
	}
	return s.kind == "any" || s.kind == "raw" || s.elem != nil && s.elem.hasJSON()
}

var (
	ourStruct = regexp.MustCompile(`type mismatch for .*: expected table`)
	inQuotes  = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'[^']*'`)
	outOf     = regexp.MustCompile(`^\S+( is out of )`)
)

// tomlError is an error of reading TOML, for s (nil: it wasn't sealed). One may
// quote the value it's about, which is left out where the script wouldn't get
// that value as text either.
func tomlError(err error, s *sealed) error {
	var pe toml.ParseError
	if !errors.As(err, &pe) {
		if said := err.Error(); ourStruct.MatchString(said) { // a type of ours, and nothing to show
			return errors.New(ourStruct.ReplaceAllLiteralString(said, "type mismatch for an object: expected table"))
		}
		return err
	}
	if s == nil {
		return err
	}
	private := s.hide
	for _, k := range strings.FieldsFunc(pe.LastKey, func(r rune) bool { return r == '.' || r == '"' }) {
		private = private || secretName(k) || secretsUnder(k)
	}
	said := pe.Message
	if !strings.HasPrefix(said, "Key '") { // names are no secret
		said = inQuotes.ReplaceAllStringFunc(said, func(q string) string {
			w, err := strconv.Unquote(q)
			if err != nil {
				w = strings.Trim(q, `'"`)
			}
			if utf8.RuneCountInString(w) > 1 && strings.Trim(w, `'"`) != "" && (private || looksSecret(w)) {
				return `"[hidden]"`
			}
			return q
		})
		if private {
			said = outOf.ReplaceAllString(said, "[hidden]$1")
		}
	}
	pe.Message = said
	return errors.New(pe.Error()) // without the text that it holds
}
