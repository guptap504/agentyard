package luaharness

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"

	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"unicode"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/luavm"
)

type rtValue = rt.Value

var nilValue = rt.NilValue

func textValue(x *instance, s string) rt.Value {
	x.vm.R.RequireBytes(len(s))
	return rt.StringValue(s)
}

// hold is a Go value for the script to hold.
func (x *instance) hold(v any) rt.Value {
	x.vm.R.RequireBytes(64)
	var m *rt.Table
	switch v.(type) {
	case *sealed:
		m = x.sealedOf
	case *failure:
		m = x.failureOf
	}
	return rt.UserDataValue(rt.NewUserData(v, m))
}

// prelude is what's shorter in Lua.
const prelude = `
-- must gives all but the error that a function of the input gave last, and
-- raises that.
function must(v, err)
  if err ~= nil then error(err, 0) end
  return v
end
-- try gives what fn does, or nil and the error it raised.
function try(fn, ...)
  local r = table.pack(pcall(fn, ...))
  if r[1] then return table.unpack(r, 2, r.n) end
  return nil, r[2]
end
-- each goes through a list that may be nil.
function each(l) return ipairs(l or {}) end
-- has reports whether v is in the list.
function has(l, v)
  for _, x in each(l) do if x == v then return true end end
  return false
end
-- join is the lists as one.
function join(...)
  local out = json.list{}
  for i = 1, select("#", ...) do
    for _, v in each((select(i, ...))) do out[#out + 1] = v end
  end
  return out
end
-- from is the list from its i-th on.
function from(l, i) return json.list(table.move(l, i, #l, 1, {})) end
-- keys are a table's names, sorted.
function keys(t)
  local out = json.list{}
  for k in pairs(t or {}) do out[#out + 1] = k end
  table.sort(out)
  return out
end
-- is_text: a text, sealed or not. is_object: a table that's no list.
function is_text(v) return type(v) == "string" or is_sealed(v) end
function is_object(v) return type(v) == "table" and not is_list(v) end
-- first is the first that's neither nil nor "".
function first(...)
  for i = 1, select("#", ...) do
    local v = select(i, ...)
    if v ~= nil and v ~= "" then return v end
  end
  return ""
end
-- plain is v without what's sealed in it: for what's shown, and no login.
function plain(v)
  if is_sealed(v) then return nil end
  if type(v) ~= "table" then return v end
  local out = is_list(v) and json.list{} or {}
  for k, x in pairs(v) do
    if type(k) == "number" then table.insert(out, plain(x)) else out[k] = plain(x) end
  end
  return out
end
-- null_or is v, or JSON's null, which is there where nil would not be.
function null_or(v)
  if v == nil then return json.null end
  return v
end
-- store_name is what a system's own store of secrets is called.
function store_name(os)
  return ({ darwin = "macOS Keychain", windows = "Credential Manager" })[os] or "Secret Service"
end
-- env_place is where the user's variables are, for "X in ...".
function env_place(os)
  return os == "windows" and "your environment variables" or "your login shell"
end
-- place makes the places a login was looked for in (err.nowhere).
place = {
  file = function(path) return { { kind = "file", name = path } } end,
  command = function(line) return { { kind = "command", name = line } } end,
  item = function(name, store) return { { kind = "item", name = name, store = store } } end,
  env = function(...)
    local out = {}
    for _, k in ipairs({ ... }) do out[#out + 1] = { kind = "env", name = k } end
    return out
  end,
}
-- set has each of a list as true.
function set(l)
  local out = {}
  for _, v in each(l) do out[v] = true end
  return out
end
`

// libs gives the script what it has beside Lua's own.
func (x *instance) libs() {
	vm, env := x.vm, x.vm.R.GlobalEnv()
	vm.Common()
	str := func(s string) []rt.Value { return []rt.Value{textValue(x, s)} }
	raise := func(err error) error { return rt.NewError(x.hold(&failure{err})) }
	// lib adds to the table name (making it) functions of Lua values.
	lib := func(name string, fns map[string]func([]rt.Value) ([]rt.Value, error)) {
		t, ok := env.Get(rt.StringValue(name)).TryTable()
		if !ok {
			t = rt.NewTable()
			vm.R.SetEnv(env, name, rt.TableValue(t))
		}
		for n, f := range fns {
			vm.Def(t, n, f)
		}
	}
	// texts are functions of texts alone.
	texts := func(fns map[string]func(s []string) []rt.Value) map[string]func([]rt.Value) ([]rt.Value, error) {
		out := map[string]func([]rt.Value) ([]rt.Value, error){}
		for n, f := range fns {
			out[n] = func(args []rt.Value) ([]rt.Value, error) {
				in := make([]string, max(len(args), 3))
				for i, a := range args {
					s, ok := a.ToString()
					if !ok {
						if _, isSealed := held[*sealed](a); isSealed {
							return nil, errSealed
						}
						return nil, fmt.Errorf("argument %d is a text, not a %s", i+1, a.TypeName())
					}
					vm.R.RequireCPU(uint64(len(s)))
					in[i] = s
				}
				return f(in), nil
			}
		}
		return out
	}

	// What a script holds of ours.
	x.sealedOf, x.failureOf = rt.NewTable(), rt.NewTable()
	shown := func(t *rt.Table, name string, fn func(v rt.Value) string) {
		vm.Def(t, "__tostring", func(args []rt.Value) ([]rt.Value, error) { return str(fn(arg(args, 0))), nil })
		t.Set(rt.StringValue("__name"), rt.StringValue(name))
		t.Set(rt.StringValue("__metatable"), rt.StringValue(name))
	}
	shown(x.sealedOf, "sealed", func(rt.Value) string { return "[hidden]" })
	x.sealedOf.Set(rt.StringValue("__index"), rt.TableValue(x.sealedOps()))
	shown(x.failureOf, "error", func(v rt.Value) string { return asError(v).Error() })
	x.nullValue = x.hold(null{})
	// Two sealed texts can be compared: a script has no other to compare with.
	vm.Def(x.sealedOf, "__eq", func(args []rt.Value) ([]rt.Value, error) {
		a, ok := held[*sealed](arg(args, 0))
		b, also := held[*sealed](arg(args, 1))
		return []rt.Value{rt.BoolValue(ok && also && bytes.Equal(a.b, b.b))}, nil
	})
	vm.Def(env, "is_list", func(args []rt.Value) ([]rt.Value, error) {
		t, ok := arg(args, 0).TryTable()
		return []rt.Value{rt.BoolValue(ok && (t.Len() > 0 || luavm.IsList(t)))}, nil
	})
	vm.Def(env, "is_sealed", func(args []rt.Value) ([]rt.Value, error) {
		_, ok := held[*sealed](arg(args, 0))
		return []rt.Value{rt.BoolValue(ok)}, nil
	})

	// What it declares.
	vm.Def(env, "connector", x.connector)
	vm.Def(env, "harness", func(args []rt.Value) ([]rt.Value, error) {
		t, ok := arg(args, 0).TryTable()
		if !ok || x.script != nil {
			return nil, errors.New("a script has one harness { … }")
		}
		if x.declared == nil {
			return nil, errors.New("connector { … } comes before harness { … }")
		}
		names := []string{"info", "install", "configure", "render", "has_conversation", "auth", "events", "status", "context", "ui", "functions"}
		for k, _, ok := t.Next(rt.NilValue); ok && !k.IsNil(); k, _, ok = t.Next(k) {
			if s, _ := k.ToString(); !slices.Contains(names, s) {
				return nil, fmt.Errorf("harness has no %q: it has %s", s, strings.Join(names, ", "))
			}
		}
		x.script = t
		return nil, nil
	})
	vm.Def(env, "print", func([]rt.Value) ([]rt.Value, error) { return nil, nil })
	vm.Def(env, "later", func(args []rt.Value) ([]rt.Value, error) {
		name, _ := arg(args, 0).TryString()
		l := &later{name: name}
		if name == "" {
			return nil, errors.New("later takes the name of a function in functions")
		}
		if x.call != nil {
			l.home, l.roots = x.call.user, slices.Clone(x.call.roots)
		}
		for _, a := range args[1:] {
			v, _, err := luavm.ToGoWith(a, x.hooks(func(*sealed) (any, error) { return nil, errSealed }))
			if err != nil {
				return nil, err
			}
			l.bound = append(l.bound, v)
		}
		return []rt.Value{x.hold(l)}, nil
	})
	// asset is the text of a file the plugin brings.
	vm.Def(env, "asset", func(args []rt.Value) ([]rt.Value, error) {
		name, _ := arg(args, 0).TryString()
		b, err := fs.ReadFile(x.a.files, name)
		if err != nil {
			return nil, raise(err)
		}
		return str(string(b)), nil
	})
	sys := rt.NewTable()
	sys.Set(rt.StringValue("os"), rt.StringValue(runtime.GOOS))
	sys.Set(rt.StringValue("arch"), rt.StringValue(runtime.GOARCH))
	vm.R.SetEnv(env, "system", rt.TableValue(sys))

	// Texts, as Go has them: sealed ones only where it says.
	lib("text", texts(map[string]func(s []string) []rt.Value{
		"trim":  func(s []string) []rt.Value { return str(strings.TrimSpace(s[0])) },
		"lower": func(s []string) []rt.Value { return str(strings.ToLower(s[0])) },
		"upper": func(s []string) []rt.Value { return str(strings.ToUpper(s[0])) },
		"cut": func(s []string) []rt.Value {
			a, b, ok := strings.Cut(s[0], s[1])
			return append(str(a), textValue(x, b), rt.BoolValue(ok))
		},
		"any_of": func(s []string) []rt.Value { return []rt.Value{rt.BoolValue(strings.ContainsAny(s[0], s[1]))} },
		"replace": func(s []string) []rt.Value { // all, or as many as the fourth says
			n := -1
			if len(s) > 3 {
				n, _ = strconv.Atoi(s[3])
			}
			return str(strings.Replace(s[0], s[1], s[2], n))
		},
		"replace_span": func(s []string) []rt.Value {
			return str(harness.ReplaceSpan(s[0], s[1], s[2], strings.Join(s[3:], "")))
		},
		"fields":      func(s []string) []rt.Value { return x.list(strings.Fields(s[0])) },
		"split":       func(s []string) []rt.Value { return x.list(strings.Split(s[0], s[1])) },
		"lines":       func(s []string) []rt.Value { return x.list(lines(s[0])) },
		"shell_quote": func(s []string) []rt.Value { return str(harness.ShellQuote(s[0])) },
		"shell_words": func(s []string) []rt.Value { return x.list(shellWords(s[0])) },
		"quote":       func(s []string) []rt.Value { return str(strconv.Quote(s[0])) },
		// The first so many characters.
		"first": func(s []string) []rt.Value {
			n, _ := strconv.Atoi(s[1])
			return str(fmt.Sprintf("%.*s", n, s[0]))
		},
		// A name that somebody else gave, for a message.
		"label": func(s []string) []rt.Value { return str(label(s[0])) },
	}))
	for name, has := range asks { // of a sealed text too, which has the same
		lib("text", map[string]func([]rt.Value) ([]rt.Value, error){name: func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.bytesOf(arg(args, 0))
			if err != nil {
				return nil, err
			}
			w, ok := arg(args, 1).TryString()
			if !ok {
				return nil, errText
			}
			if s != nil {
				if err := x.call.ask(s, w); err != nil {
					return nil, err
				}
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			return []rt.Value{rt.BoolValue(has(b, []byte(w)))}, nil
		}})
	}
	lib("text", map[string]func([]rt.Value) ([]rt.Value, error){
		// fill puts each value in the place of its name, all at once.
		"fill": func(args []rt.Value) ([]rt.Value, error) {
			s, _ := arg(args, 0).TryString()
			v, _, err := luavm.ToGoSized(arg(args, 1))
			m, ok := v.(map[string]any)
			if err != nil || !ok {
				return nil, errors.New("fill takes a text, and a table of what goes in the place of what")
			}
			var pairs []string
			for _, k := range slices.SortedFunc(maps.Keys(m), func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) }) {
				pairs = append(pairs, k, luavm.Str(m[k]))
			}
			vm.R.RequireCPU(uint64(len(s)))
			return str(strings.NewReplacer(pairs...).Replace(s)), nil
		},
	})
	res := map[string]*regexp.Regexp{}
	re := func(args []rt.Value) (*regexp.Regexp, string, error) {
		p, _ := arg(args, 0).TryString()
		s, ok := arg(args, 1).TryString()
		if !ok {
			return nil, "", errText
		}
		r := res[p]
		if r == nil {
			var err error
			if r, err = regexp.Compile(p); err != nil {
				return nil, "", err
			}
			res[p] = r
		}
		vm.R.RequireCPU(uint64(10 * len(s)))
		return r, s, nil
	}
	lib("re", map[string]func([]rt.Value) ([]rt.Value, error){ // Go's regular expressions
		"match": func(args []rt.Value) ([]rt.Value, error) {
			r, s, err := re(args)
			if err != nil {
				return nil, err
			}
			return []rt.Value{rt.BoolValue(r.MatchString(s))}, nil
		},
		"find": func(args []rt.Value) ([]rt.Value, error) { // the first match, and its groups
			r, s, err := re(args)
			if err != nil {
				return nil, err
			}
			m := r.FindStringSubmatch(s)
			if m == nil {
				return []rt.Value{rt.NilValue}, nil
			}
			out := make([]rt.Value, len(m))
			for i := range m {
				out[i] = textValue(x, m[i])
			}
			return out, nil
		},
		"replace": func(args []rt.Value) ([]rt.Value, error) { // $1 is a group
			r, s, err := re(args)
			if err != nil {
				return nil, err
			}
			with, _ := arg(args, 2).TryString()
			return str(r.ReplaceAllString(s, with)), nil
		},
	})
	lib("hash", texts(map[string]func(s []string) []rt.Value{
		"sha256": func(s []string) []rt.Value {
			h := sha256.Sum256([]byte(s[0]))
			return str(hex.EncodeToString(h[:]))
		},
	}))

	// Paths: this computer's, and with slashes.
	joined := func(join func(...string) string) func([]rt.Value) ([]rt.Value, error) {
		return func(args []rt.Value) ([]rt.Value, error) {
			in := make([]string, len(args))
			for i, a := range args {
				s, ok := a.TryString()
				if !ok {
					return nil, fmt.Errorf("argument %d is a path, not a %s", i+1, a.TypeName())
				}
				in[i] = s
			}
			return str(join(in...)), nil
		}
	}
	lib("path", map[string]func([]rt.Value) ([]rt.Value, error){"join": joined(filepath.Join), "slash": joined(path.Join)})
	lib("path", texts(map[string]func(s []string) []rt.Value{
		"base":       func(s []string) []rt.Value { return str(filepath.Base(s[0])) },
		"dir":        func(s []string) []rt.Value { return str(filepath.Dir(s[0])) },
		"last":       func(s []string) []rt.Value { return str(path.Base(s[0])) },
		"parent":     func(s []string) []rt.Value { return str(path.Dir(s[0])) },
		"to_slash":   func(s []string) []rt.Value { return str(filepath.ToSlash(s[0])) },
		"from_slash": func(s []string) []rt.Value { return str(filepath.FromSlash(s[0])) },
	}))

	x.jsonLib(lib, str, raise)
	x.tomlLib(lib, str, raise)
	x.tokenLib(lib, str)
	lib("url", map[string]func([]rt.Value) ([]rt.Value, error){
		// parts of an address, a sealed one too: none is where a key goes.
		"parts": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			u, err := url.Parse(string(b))
			if err != nil {
				return []rt.Value{rt.NilValue, x.hold(&failure{errors.New("that's no address")})}, nil
			}
			if s != nil && u.Scheme != "http" && u.Scheme != "https" { // what's before the first ":" of anything
				u.Scheme = ""
			}
			return []rt.Value{x.vm.ToLua(map[string]any{"scheme": u.Scheme, "host": u.Hostname()})}, nil
		},
	})
	x.errLib(lib, str)
	x.fileLib(lib, raise)
	x.homeLib(raise)
	x.hostLib(raise)
	x.settingsLib(lib, raise)
	x.installLib(lib, str, raise)
	x.moreLib(lib)
	x.webLib(lib, raise)
	if err := x.prelude(); err != nil {
		panic("luaharness: " + err.Error())
	}
}

func (x *instance) prelude() error {
	c, err := x.vm.R.CompileAndLoadLuaChunk("agentyard", []byte(prelude), rt.TableValue(x.vm.R.GlobalEnv()))
	if err != nil {
		return err
	}
	_, err = rt.Call1(x.vm.R.MainThread(), rt.FunctionValue(c))
	return err
}

func arg(args []rt.Value, i int) rt.Value {
	if i < len(args) {
		return args[i]
	}
	return rt.NilValue
}

func (x *instance) list(l []string) []rt.Value {
	x.vm.R.RequireBytes(64 + 32*len(l))
	t := rt.NewTable()
	x.vm.List(t)
	for i, s := range l {
		t.Set(rt.IntValue(int64(i+1)), textValue(x, s))
	}
	return []rt.Value{rt.TableValue(t)}
}

// strings are a Lua list's.
func stringsOf(v rt.Value) []string {
	g, _, err := luavm.ToGoSized(v)
	if err != nil {
		return nil
	}
	return luavm.Strs(g)
}

// readable is a text, sealed or not, that what's in it may be read from.
func (x *instance) readable(v rt.Value) ([]byte, *sealed, error) {
	b, s, err := x.bytesOf(v)
	if s != nil && s.made {
		err = errMade
	}
	return b, s, err
}

// bytesOf is a text, sealed or not.
func (x *instance) bytesOf(v rt.Value) ([]byte, *sealed, error) {
	if s, ok := held[*sealed](v); ok {
		if s.in != x.call {
			return nil, nil, errOld
		}
		return s.b, s, nil
	}
	s, ok := v.TryString()
	if !ok {
		return nil, nil, fmt.Errorf("it takes a text, not a %s", v.TypeName())
	}
	return []byte(s), nil, nil
}

func (x *instance) connector(args []rt.Value) ([]rt.Value, error) {
	if x.declared != nil {
		return nil, errors.New("a script declares one connector")
	}
	t, err := luavm.Fields("connector", args, "api", "version", "kind", "name", "title", "about", "hosts", "reads")
	if err != nil {
		return nil, err
	}
	d := &Declared{API: 1, Name: luavm.Str(t["name"]), Title: luavm.Str(t["title"]), About: luavm.Str(t["about"]), Hosts: luavm.Strs(t["hosts"])}
	if t["api"] != nil {
		d.API, _ = strconv.Atoi(luavm.Str(t["api"]))
	}
	if t["version"] != nil {
		if d.Version, _ = strconv.Atoi(luavm.Str(t["version"])); d.Version < 1 {
			return nil, errors.New("version is a whole number from 1, which goes up with each change")
		}
	}
	switch {
	case t["kind"] != "harness":
		return nil, errors.New("a harness's script says kind = \"harness\"")
	case d.API < 6:
		return nil, errors.New("a harness needs api = 6")
	case d.API > API:
		return nil, errors.New("it needs a newer agentyard")
	}
	if r, ok := t["reads"].(map[string]any); ok {
		for k, v := range r {
			switch k {
			case "files":
				d.Reads.Files = luavm.Strs(v)
			case "items":
				d.Reads.Items = luavm.Strs(v)
			case "env":
				d.Reads.Env = luavm.Strs(v)
			case "keys":
				d.Reads.Keys = luavm.Strs(v)
			case "commands":
				d.Reads.Commands = luavm.Strs(v)
			default:
				return nil, fmt.Errorf("reads has no %q: it has files, items, env, keys, commands", k)
			}
		}
	}
	x.declared = d
	return nil, nil
}

type (
	libFunc  = func([]rt.Value) ([]rt.Value, error)
	addLib   = func(name string, fns map[string]func([]rt.Value) ([]rt.Value, error))
	giveText = func(string) []rt.Value
)

func (x *instance) jsonLib(lib addLib, str giveText, raise func(error) error) {
	// out is JSON for the script, sealed if something in it is.
	out := func(b []byte, from string, err error) ([]rt.Value, error) {
		if err != nil {
			return nil, raise(err)
		}
		if from != "" {
			s := x.call.seal(b, from)
			s.made = true
			return []rt.Value{x.hold(s)}, nil
		}
		return str(string(b)), nil
	}
	lib("json", map[string]func([]rt.Value) ([]rt.Value, error){
		"encode": func(args []rt.Value) ([]rt.Value, error) {
			return out(x.write(arg(args, 0), stringsOf(arg(args, 1)), false))
		},
		// file is how a config file is written: indented, with a line end.
		"file": func(args []rt.Value) ([]rt.Value, error) {
			return out(x.write(arg(args, 0), stringsOf(arg(args, 1)), true))
		},
		// object reads one as it is, raising Go's own error, and nil for null.
		"object": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			v, err := object(b)
			if err != nil {
				return nil, raise(err)
			}
			if v == nil {
				return []rt.Value{rt.NilValue}, nil
			}
			if s != nil {
				x.cover(v, s.from, s.hide)
			}
			return []rt.Value{x.vm.ToLuaWith(v, x.exact())}, nil
		},
		"shape": func(args []rt.Value) ([]rt.Value, error) {
			s, err := x.shapeArg(arg(args, 0))
			if err != nil {
				return nil, err
			}
			return []rt.Value{x.hold(s)}, nil
		},
		// read gives what fits the shape, and the error there was.
		"read": func(args []rt.Value) ([]rt.Value, error) {
			b, sl, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			s, err := x.shapeArg(arg(args, 1))
			if err != nil {
				return nil, err
			}
			if sl != nil {
				if err := s.guard(); err != nil {
					return nil, err
				}
			}
			v, err := x.read(s, b, sl)
			if err != nil {
				return []rt.Value{v, x.hold(&failure{err})}, nil
			}
			return []rt.Value{v}, nil
		},
	})
	lib("json", map[string]func([]rt.Value) ([]rt.Value, error){
		// list makes its table a list, also when it's empty.
		"list": func(args []rt.Value) ([]rt.Value, error) {
			t, ok := arg(args, 0).TryTable()
			if !ok {
				t = rt.NewTable()
			}
			x.vm.List(t)
			return []rt.Value{rt.TableValue(t)}, nil
		},
	})
	lib("mcp", map[string]func([]rt.Value) ([]rt.Value, error){
		// servers are those of the common kind of MCP config, a remote one's
		// address by the first of the names given (harness.ParseMCPServers).
		"servers": func(args []rt.Value) ([]rt.Value, error) {
			b, _, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			var names []string
			for _, a := range args[1:] {
				n, _ := a.TryString()
				names = append(names, n)
			}
			l, err := harness.ParseMCPServers(b, names...)
			if err != nil {
				return nil, raise(err)
			}
			return []rt.Value{x.give(reflect.ValueOf(l), false)}, nil
		},
	})
	lib("time", map[string]func([]rt.Value) ([]rt.Value, error){
		// rfc3339 writes a time, some seconds later.
		"rfc3339": func(args []rt.Value) ([]rt.Value, error) {
			ms, ok := arg(args, 0).TryInt()
			if !ok {
				return nil, errors.New("it takes a time in milliseconds")
			}
			more, _ := arg(args, 1).TryInt()
			return str(time.UnixMilli(ms).Add(time.Duration(more) * time.Second).UTC().Format(time.RFC3339)), nil
		},
	})
	t := x.vm.R.GlobalEnv().Get(rt.StringValue("json")).AsTable()
	t.Set(rt.StringValue("null"), x.nullValue)
	lib("base64", map[string]func([]rt.Value) ([]rt.Value, error){
		// strict is base64 with its padding, as Go reads it; of a sealed text,
		// sealed.
		"strict": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.bytesOf(arg(args, 0))
			if err != nil {
				return nil, err
			}
			x.vm.R.RequireBytes(len(b))
			got := make([]byte, base64.StdEncoding.DecodedLen(len(b)))
			n, err := base64.StdEncoding.Decode(got, b)
			if err != nil {
				return []rt.Value{rt.NilValue, x.hold(&failure{errors.New("that isn't base64")})}, nil
			}
			if s != nil {
				return []rt.Value{x.hold(s.part(got[:n]))}, nil
			}
			return str(string(got[:n])), nil
		},
	})
}

func (x *instance) shapeArg(v rt.Value) (*shape, error) {
	if s, ok := held[*shape](v); ok {
		return s, nil
	}
	g, _, err := luavm.ToGoSized(v)
	if err != nil {
		return nil, err
	}
	return shapeOf(g, "the shape")
}

func (x *instance) errLib(lib addLib, str giveText) {
	made := func(f func(text string) error) libFunc {
		return func(args []rt.Value) ([]rt.Value, error) {
			s, ok := arg(args, 0).TryString()
			if !ok {
				return nil, errText
			}
			return []rt.Value{x.hold(&failure{f(s)})}, nil
		}
	}
	places := func(args []rt.Value) ([]harness.Place, error) {
		var out []harness.Place
		for _, a := range args {
			v, err := x.take(a, reflect.TypeFor[[]harness.Place](), "the places", nil)
			if err != nil {
				return nil, err
			}
			out = append(out, v.Interface().([]harness.Place)...)
		}
		return out, nil
	}
	lib("err", map[string]func([]rt.Value) ([]rt.Value, error){
		"new": made(func(s string) error { return errors.New(s) }),
		// no_login: there's none to reuse, which a login in the agent is the
		// way out of.
		"no_login": made(func(s string) error { return fmt.Errorf("%w: %s", harness.ErrNoLogin, s) }),
		// not_reusable: there's one that agents can't have.
		"not_reusable": made(harness.NotReusable),
		"nowhere": func(args []rt.Value) ([]rt.Value, error) { // an error, and the lists of places looked in
			p, err := places(args[min(1, len(args)):])
			if err != nil {
				return nil, err
			}
			return []rt.Value{x.hold(&failure{harness.Nowhere(asError(arg(args, 0)), p...)})}, nil
		},
		"join": func(args []rt.Value) ([]rt.Value, error) {
			var es []error
			for _, a := range args {
				if !a.IsNil() {
					es = append(es, asError(a))
				}
			}
			if err := errors.Join(es...); err != nil {
				return []rt.Value{x.hold(&failure{err})}, nil
			}
			return []rt.Value{rt.NilValue}, nil
		},
		// wrap is text, with an error in it that it stays.
		"wrap": func(args []rt.Value) ([]rt.Value, error) {
			s, _ := arg(args, 1).TryString()
			return []rt.Value{x.hold(&failure{wrapped{s, asError(arg(args, 0))}})}, nil
		},
		"text": func(args []rt.Value) ([]rt.Value, error) { return str(asError(arg(args, 0)).Error()), nil },
		// missing: it says only that there's no login in a place.
		"missing": func(args []rt.Value) ([]rt.Value, error) {
			return []rt.Value{rt.BoolValue(!arg(args, 0).IsNil() && harness.IsMissing(asError(arg(args, 0))))}, nil
		},
		"places": func(args []rt.Value) ([]rt.Value, error) {
			if arg(args, 0).IsNil() {
				return []rt.Value{rt.NilValue}, nil
			}
			return []rt.Value{x.give(reflect.ValueOf(harness.PlacesOf(asError(arg(args, 0)))), false)}, nil
		},
		// is: "busy" or "no_table", of a database.
		"is": func(args []rt.Value) ([]rt.Value, error) {
			w, _ := arg(args, 1).TryString()
			of := map[string]error{"busy": errBusy, "no_table": errTable, "missing": fs.ErrNotExist}[w]
			return []rt.Value{rt.BoolValue(of != nil && !arg(args, 0).IsNil() && errors.Is(asError(arg(args, 0)), of))}, nil
		},
	})
}

type wrapped struct {
	text string
	err  error
}

func (w wrapped) Error() string { return w.text }
func (w wrapped) Unwrap() error { return w.err }

// maxFile is how much of a file a script gets.
const maxFile = 64 << 20

func (x *instance) fileLib(lib addLib, raise func(error) error) {
	// at is a path argument that the call may look at.
	at := func(args []rt.Value) (string, error) {
		p, ok := arg(args, 0).TryString()
		if !ok {
			return "", errors.New("it takes a path")
		}
		if x.call == nil {
			return "", errors.New("files are for a function that's called, not while the script loads")
		}
		if !filepath.IsAbs(p) { // a folder that isn't known: nothing's there
			return "", nil
		}
		return p, x.call.may(p)
	}
	lib("files", map[string]func([]rt.Value) ([]rt.Value, error){
		// stat follows links: nil if there's nothing, raising any other error.
		"stat": func(args []rt.Value) ([]rt.Value, error) { return x.stat(at, args, os.Stat, raise) },
		// look doesn't follow a link, and never raises.
		"look": func(args []rt.Value) ([]rt.Value, error) {
			out, err := x.stat(at, args, os.Lstat, func(error) error { return nil })
			if out == nil && err == nil {
				out = []rt.Value{rt.NilValue}
			}
			return out, err
		},
		"list": func(args []rt.Value) ([]rt.Value, error) { // names
			p, err := at(args)
			if err != nil {
				return nil, err
			}
			es, _ := os.ReadDir(p)
			names := make([]string, len(es))
			for i, e := range es {
				names[i] = e.Name()
			}
			return x.list(names), nil
		},
		"glob": func(args []rt.Value) ([]rt.Value, error) {
			p, err := at(args)
			if err != nil {
				return nil, err
			}
			m, _ := filepath.Glob(p)
			return x.list(m), nil
		},
		// read is a file, sealed. The second argument is the most to read.
		"read": func(args []rt.Value) ([]rt.Value, error) {
			p, err := at(args)
			if err != nil {
				return nil, err
			}
			most := int64(maxFile)
			if n, ok := arg(args, 1).TryInt(); ok {
				most = min(n, most)
			}
			f, err := os.Open(p)
			if err != nil {
				return nil, raise(err)
			}
			defer f.Close()
			b, err := io.ReadAll(io.LimitReader(f, most))
			if err != nil {
				return nil, raise(err)
			}
			x.vm.R.RequireBytes(len(b))
			from := "file"
			if x.call.logins {
				from = fromLogin
			}
			return x.sealedOut(b, from), nil
		},
		// real is where a path leads, or nil.
		"real": func(args []rt.Value) ([]rt.Value, error) {
			p, _ := arg(args, 0).TryString()
			r, err := filepath.EvalSymlinks(p)
			if err != nil {
				return []rt.Value{rt.NilValue}, nil
			}
			return []rt.Value{textValue(x, r)}, nil
		},
	})
	lib("sqlite", map[string]func([]rt.Value) ([]rt.Value, error){
		// rows looks into a database. What may be a login comes sealed.
		"rows": func(args []rt.Value) ([]rt.Value, error) {
			p, err := at(args)
			if err != nil {
				return nil, err
			}
			v, err := x.take(arg(args, 1), reflect.TypeFor[lookup](), "the lookup", nil)
			if err != nil {
				return nil, err
			}
			look := v.Interface().(lookup)
			rows, err := look.rows(p)
			if err != nil {
				return nil, raise(err)
			}
			out := rt.NewTable()
			x.vm.List(out)
			for i, r := range rows {
				t := rt.NewTable()
				x.vm.R.RequireBytes(64)
				for j, s := range r {
					x.vm.R.RequireBytes(len(s))
					y := rt.StringValue(s)
					if len(s) > 64 || looksSecret(s) || j < len(look.Columns) && secretName(look.Columns[j]) || strings.HasPrefix(strings.TrimSpace(s), "{") {
						y = x.hold(x.call.seal([]byte(s), fromLogin))
					}
					t.Set(rt.IntValue(int64(j+1)), y)
				}
				out.Set(rt.IntValue(int64(i+1)), rt.TableValue(t))
			}
			return []rt.Value{rt.TableValue(out)}, nil
		},
	})
	// env is a variable of this program's own environment.
	x.vm.Def(x.vm.R.GlobalEnv(), "env", func(args []rt.Value) ([]rt.Value, error) {
		k, _ := arg(args, 0).TryString()
		if x.call == nil {
			return nil, errors.New("env is for a function that's called, not while the script loads")
		}
		v, err := x.envValue(k, os.Getenv(k))
		return []rt.Value{v}, err
	})
}

func (x *instance) stat(at func([]rt.Value) (string, error), args []rt.Value, stat func(string) (os.FileInfo, error), raise func(error) error) ([]rt.Value, error) {
	p, err := at(args)
	if err != nil {
		return nil, err
	}
	fi, err := stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return []rt.Value{rt.NilValue}, nil
	}
	if err != nil {
		return nil, raise(err)
	}
	kind := "other"
	switch m := fi.Mode(); {
	case m.IsRegular():
		kind = "file"
	case m.IsDir():
		kind = "folder"
	case m&fs.ModeSymlink != 0:
		kind = "link"
	}
	return []rt.Value{x.vm.ToLua(map[string]any{"kind": kind, "size": fi.Size()})}, nil
}

// homeLib is the agent's home as Render writes it (harness.Dir).
func (x *instance) homeLib(raise func(error) error) {
	t := rt.NewTable()
	def := func(name string, fn func(d harness.Dir, rel string, args []rt.Value) ([]rt.Value, error)) {
		x.vm.Def(t, name, func(args []rt.Value) ([]rt.Value, error) {
			rel, ok := arg(args, 0).TryString()
			if x.call == nil || x.call.home == nil {
				return nil, errors.New("there's no home here")
			}
			if !ok {
				return nil, errors.New("it takes a path in the home")
			}
			return fn(x.call.home, rel, args[1:])
		})
	}
	done := func(err error) ([]rt.Value, error) {
		if err != nil {
			return nil, raise(err)
		}
		return nil, nil
	}
	// fits says what may be written to rel again.
	fits := func(rel string) func(string) bool {
		return func(from string) bool {
			to, ok := beside(from, fromHome+rel)
			return from == "" || from == fromInput || from == fromHome+rel || ok && to == fromHome+rel
		}
	}
	def("read", func(d harness.Dir, rel string, _ []rt.Value) ([]rt.Value, error) { // sealed, or nil
		b, ok, err := d.Read(rel)
		if err != nil {
			return nil, raise(err)
		}
		if !ok {
			return []rt.Value{rt.NilValue}, nil
		}
		x.vm.R.RequireBytes(len(b))
		return x.sealedOut(b, fromHome+rel), nil
	})
	def("json", func(d harness.Dir, rel string, _ []rt.Value) ([]rt.Value, error) { // the object there, or {}
		return []rt.Value{x.vm.ToLuaWith(x.cover(harness.ReadObject(d, rel), fromHome+rel, false), x.exact())}, nil
	})
	def("write", func(d harness.Dir, rel string, args []rt.Value) ([]rt.Value, error) {
		b, s, err := x.bytesOf(arg(args, 0))
		if err != nil {
			return nil, err
		}
		if s != nil && !fits(rel)(s.from) {
			return nil, errSealed
		}
		return done(d.Write(rel, b))
	})
	def("write_json", func(d harness.Dir, rel string, args []rt.Value) ([]rt.Value, error) {
		b, from, err := x.write(arg(args, 0), stringsOf(arg(args, 1)), true)
		if err != nil {
			return nil, raise(err)
		}
		if !fits(rel)(from) {
			return nil, errSealed
		}
		return done(d.Write(rel, b))
	})
	def("remove", func(d harness.Dir, rel string, _ []rt.Value) ([]rt.Value, error) { return done(d.Remove(rel)) })
	def("folder", func(d harness.Dir, rel string, _ []rt.Value) ([]rt.Value, error) { return done(d.MkdirAll(rel)) })
	def("rename", func(d harness.Dir, rel string, args []rt.Value) ([]rt.Value, error) {
		to, _ := arg(args, 0).TryString()
		return done(d.Rename(rel, to))
	})
	x.homeTable = rt.TableValue(t)
}

// hostLib is the user's own account, where a login is looked for
// (harness.HostEnv). What's read there is sealed.
func (x *instance) hostLib(raise func(error) error) {
	x.hostFuncs = map[string]rt.Value{}
	def := func(name string, fn func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error)) {
		x.hostFuncs[name] = x.vm.Func(name, func(args []rt.Value) ([]rt.Value, error) {
			if x.call == nil || x.call.host == nil {
				return nil, errors.New("the host is good only for the call it was given in")
			}
			return fn(x.call.host, args)
		})
	}
	def("env", func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error) {
		k, _ := arg(args, 0).TryString()
		v, err := x.envValue(k, h.Getenv(k))
		return []rt.Value{v}, err
	})
	def("read", func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error) {
		p, _ := arg(args, 0).TryString()
		if err := x.call.may(p); err != nil {
			return nil, err
		}
		b, err := h.ReadFile(p)
		if err != nil {
			return nil, raise(err)
		}
		x.vm.R.RequireBytes(len(b))
		return x.sealedOut(b, fromLogin), nil
	})
	def("item", func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error) {
		v, err := x.take(arg(args, 0), reflect.TypeFor[harness.SecretItem](), "the item", nil)
		if err != nil {
			return nil, err
		}
		it := v.Interface().(harness.SecretItem)
		if err := x.a.alone(); err != nil {
			return nil, err
		}
		if !x.a.declared.item(it) {
			return nil, fmt.Errorf("that item isn't among what the plugin says it reads (reads.items)")
		}
		b, err := h.Secret(x.call.ctx, it)
		if err != nil {
			return nil, raise(err)
		}
		x.vm.R.RequireBytes(len(b))
		return x.sealedOut(b, fromLogin), nil
	})
	// users is a text that the user set up, so it's sealed.
	users := func(v rt.Value) (string, error) {
		s, ok := held[*sealed](v)
		if !ok || s.in != x.call || s.from != fromLogin {
			return "", errors.New("it runs what the harness's own settings say, or a command line of reads.commands")
		}
		if s.made {
			return "", errMade
		}
		return string(s.b), nil
	}
	shell := func(h harness.HostEnv, line string) ([]rt.Value, error) {
		if err := x.a.alone(); err != nil {
			return nil, err
		}
		b, err := h.Shell(x.call.ctx, line)
		if err != nil {
			return nil, raise(err)
		}
		x.vm.R.RequireBytes(len(b))
		return x.sealedOut(b, fromReply), nil
	}
	def("run", func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error) {
		line, ok := arg(args, 0).TryString()
		if !ok || !slices.Contains(x.a.declared.Reads.Commands, line) {
			var err error
			if line, err = users(arg(args, 0)); err != nil {
				return nil, err
			}
		}
		return shell(h, line)
	})
	// program runs the program at a path, with no arguments.
	def("program", func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error) {
		p, err := users(arg(args, 0))
		if err != nil {
			return nil, err
		}
		return shell(h, programLine(h.GOOS(), p))
	})
}

func (x *instance) hostTable(h harness.HostEnv) rt.Value {
	x.call.host = h
	t := rt.NewTable()
	for n, f := range x.hostFuncs {
		t.Set(rt.StringValue(n), f)
	}
	t.Set(rt.StringValue("os"), rt.StringValue(h.GOOS()))
	t.Set(rt.StringValue("home"), rt.StringValue(h.Home()))
	return rt.TableValue(t)
}

// item reports whether it's one of the items the script says it reads, by
// every name it has in some system's store.
func (d *Declared) item(it harness.SecretItem) bool {
	ours := func(s string) bool {
		return slices.ContainsFunc(d.Reads.Items, func(n string) bool { return itemIs(s, n) })
	}
	named := false
	for _, s := range []string{it.Service, it.Target} {
		if s != "" {
			if named = true; !ours(s) {
				return false
			}
		}
	}
	for i := 0; i+1 < len(it.Attrs); i += 2 {
		if it.Attrs[i] == "service" {
			if named = true; !ours(it.Attrs[i+1]) {
				return false
			}
		}
	}
	return named
}

// installLib is how builds are found, checked and installed.
func (x *instance) installLib(lib addLib, str giveText, raise func(error) error) {
	name := x.a.name
	of := func(v rt.Value, t reflect.Type, what string) (any, error) {
		got, err := x.take(v, t, what, nil)
		if err != nil {
			return nil, err
		}
		return got.Interface(), nil
	}
	s := func(args []rt.Value, i int) string { s, _ := arg(args, i).TryString(); return s }
	pinned := func(v rt.Value) (harness.Pinned, error) {
		p, err := of(v, reflect.TypeFor[harness.Pinned](), "the build")
		if err != nil {
			return harness.Pinned{}, err
		}
		if p.(harness.Pinned).Artifact == nil {
			return harness.Pinned{}, errors.New("the build needs an artifact: later(\"name\")")
		}
		return p.(harness.Pinned), nil
	}
	vt := rt.NewTable()
	x.vm.R.SetEnv(x.vm.R.GlobalEnv(), "install", rt.TableValue(vt))
	lib("install", map[string]func([]rt.Value) ([]rt.Value, error){
		// sum is the checksum of a version's build: pins', or that of a
		// release this machine knows of.
		"sum": func(args []rt.Value) ([]rt.Value, error) {
			v, p := s(args, 1), s(args, 2)
			if t, ok := arg(args, 0).TryTable(); ok {
				if of, ok := t.Get(rt.StringValue(v)).TryTable(); ok {
					if sum, _ := of.Get(rt.StringValue(p)).TryString(); sum != "" {
						return str(sum), nil
					}
				}
			}
			return str(harness.SumOf(name, nil, v, p)), nil
		},
		"commit": func(args []rt.Value) ([]rt.Value, error) { return str(harness.CommitOf(name, s(args, 0))), nil },
		"build":  func(args []rt.Value) ([]rt.Value, error) { return str(harness.BuildOf(name, s(args, 0))), nil },
		"folder": func(args []rt.Value) ([]rt.Value, error) { return str(harness.InstallDir(name, s(args, 0))), nil },
		// linux is a tool layer of a build for Linux (harness.Linux).
		"linux": func(args []rt.Value) ([]rt.Value, error) {
			l, err := of(arg(args, 0), reflect.TypeFor[harness.Linux](), "the build")
			if err != nil {
				return nil, err
			}
			return []rt.Value{x.hold(l.(harness.Linux).Layer())}, nil
		},
		// sh and powershell start an install script (harness.Pinned).
		"sh": func(args []rt.Value) ([]rt.Value, error) {
			p, err := pinned(arg(args, 0))
			if err != nil {
				return nil, err
			}
			return str(p.Sh(s(args, 1), s(args, 2), s(args, 3))), nil
		},
		"powershell": func(args []rt.Value) ([]rt.Value, error) {
			p, err := pinned(arg(args, 0))
			if err != nil {
				return nil, err
			}
			return str(p.PowerShell(s(args, 1), rt.Truth(arg(args, 2)))), nil
		},
		// github is the newest release there, or that of a version
		// (harness.GitHubRelease), and what's wrong with it.
		"github": func(args []rt.Value) ([]rt.Value, error) {
			builds, err := of(arg(args, 3), reflect.TypeFor[map[string]string](), "the builds")
			if err != nil {
				return nil, err
			}
			get, ok := arg(args, 0).TryCallable()
			if !ok {
				return nil, errors.New("it takes the function that gets a page")
			}
			fetch := func(_ context.Context, at string) ([]byte, error) {
				end := rt.NewTerminationWith(nil, 2, false)
				if err := rt.Call(x.vm.R.MainThread(), rt.FunctionValue(get), []rt.Value{rt.StringValue(at)}, end); err != nil {
					return nil, err
				}
				if e := end.Get(1); !e.IsNil() {
					return nil, asError(e)
				}
				b, _ := end.Get(0).TryString()
				return []byte(b), nil
			}
			r, err := harness.GitHubRelease(x.call.ctx, fetch, s(args, 1), s(args, 2), s(args, 4), builds.(map[string]string))
			out := []rt.Value{x.give(reflect.ValueOf(r), false)}
			if err != nil {
				out = append(out, x.hold(&failure{err}))
			}
			return out, nil
		},
		// check raises what's wrong with a release read off the network.
		"check": func(args []rt.Value) ([]rt.Value, error) {
			r, err := of(arg(args, 0), reflect.TypeFor[harness.Release](), "the release")
			if err != nil {
				return nil, err
			}
			if err := r.(harness.Release).Check(); err != nil {
				return nil, raise(err)
			}
			return []rt.Value{arg(args, 0)}, nil
		},
		"check_version": func(args []rt.Value) ([]rt.Value, error) {
			if err := harness.CheckVersion(s(args, 0)); err != nil {
				return nil, raise(err)
			}
			return []rt.Value{arg(args, 0)}, nil
		},
	})
}

// ---- texts

// lines are s's, without their ends, a last empty one left out.
func lines(s string) []string {
	out := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if n := len(out); out[n-1] == "" {
		out = out[:n-1]
	}
	return out
}

// shellWords splits a command line agentyard wrote (bare words, and words in
// single quotes with a backslash before a quote, as harness.ShellQuote makes
// them) into its words.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	in, have := false, false
	for i := 0; i < len(s); i++ {
		switch ch := s[i]; {
		case ch == '\'':
			in, have = !in, true
		case ch == '\\' && !in && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			have = true
		case (ch == ' ' || ch == '\t') && !in:
			if have {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteByte(ch)
			have = true
		}
	}
	if have {
		out = append(out, cur.String())
	}
	return out
}

// label is a name for a message: what gave it may have named it anything.
func label(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	if s == "" || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsGraphic(r) }) {
		return strconv.Quote(s)
	}
	return s
}
