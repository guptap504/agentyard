package luaharness

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/harness"
)

// Logins that a harness's settings don't hold themselves, but say where they
// are, and files that hold several.

// settingsLib adds to what a script has of the host (hostLib), of sealed texts
// (sealedOps) and of JSON.
func (x *instance) settingsLib(lib addLib, raise func(error) error) {
	host := func(name string, fn func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error)) {
		x.hostFuncs[name] = x.vm.Func(name, func(args []rt.Value) ([]rt.Value, error) {
			if x.call == nil || x.call.host == nil {
				return nil, errors.New("the host is good only for the call it was given in")
			}
			return fn(x.call.host, args)
		})
	}
	// value is what a setting stands for: what the command after a "!" prints,
	// or the text with $NAME and ${NAME} as the user's variables say. A $ before
	// one of the characters in the second argument ("$") is that character.
	host("value", func(h harness.HostEnv, args []rt.Value) ([]rt.Value, error) {
		s, ok := held[*sealed](arg(args, 0))
		if !ok || s.in != x.call || s.from != fromLogin {
			return nil, errors.New("value takes a text from the harness's own settings")
		}
		if s.made {
			return nil, errMade
		}
		if err := x.a.alone(); err != nil {
			return nil, err
		}
		if line, is := strings.CutPrefix(string(s.b), "!"); is {
			b, err := h.Shell(x.call.ctx, line)
			if err != nil {
				return nil, raise(err)
			}
			x.vm.R.RequireBytes(len(b))
			return x.sealedOut(b, fromLogin), nil
		}
		plain, ok := arg(args, 1).TryString()
		if !ok {
			plain = "$"
		}
		x.vm.R.RequireCPU(uint64(len(s.b)))
		out := expand(string(s.b), plain, h.Getenv)
		x.vm.R.RequireBytes(len(out))
		return x.sealedOut([]byte(out), fromLogin), nil
	})
	// renew runs the harness's own command that renews its login where it is
	// (auth.host.renew), and says whether that went well. What it prints may be
	// the login, so it's dropped.
	host("renew", func(h harness.HostEnv, _ []rt.Value) ([]rt.Value, error) {
		var argv []string
		if l := x.a.static.Auth.Host; l != nil {
			argv = l.Renew
		}
		if len(argv) == 0 {
			return nil, errors.New("the harness has no auth.host.renew")
		}
		for _, w := range argv {
			if harness.ShellQuote(w) != w { // it's for the shell of any system
				return nil, errors.New("auth.host.renew has a word that a shell would read")
			}
		}
		if err := x.a.alone(); err != nil {
			return nil, err
		}
		out, err := h.Shell(x.call.ctx, strings.Join(argv, " "))
		clear(out)
		return []rt.Value{rt.BoolValue(err == nil)}, nil
	})

	// variable is NAME where the whole text is ${NAME}, in capitals: a place for
	// a login, and none itself.
	x.vm.Def(x.sealedOf.Get(rt.StringValue("__index")).AsTable(), "variable", func(args []rt.Value) ([]rt.Value, error) {
		s, ok := held[*sealed](arg(args, 0))
		switch {
		case !ok:
			return nil, errors.New("call it as s:variable()")
		case s.in != x.call:
			return nil, errOld
		case s.made:
			return nil, errMade
		}
		if m := variableRE.FindSubmatch(s.b); m != nil {
			return []rt.Value{textValue(x, string(m[1]))}, nil
		}
		return []rt.Value{rt.NilValue}, nil
	})

	lib("json", map[string]func([]rt.Value) ([]rt.Value, error){
		// raw has a JSON text written as it is, where a text would be written as
		// one: an entry that the script leaves as it found it.
		"raw": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			if !json.Valid(b) {
				return nil, errors.New("that isn't JSON")
			}
			if s == nil {
				s = &sealed{in: x.call, b: b}
			}
			return []rt.Value{x.hold(&rawJSON{s})}, nil
		},
	})
}

var variableRE = regexp.MustCompile(`^\$\{([A-Z][A-Z0-9_]*)\}$`)

// rawJSON is a text that is JSON already. One that wasn't sealed is from
// nowhere.
type rawJSON struct{ s *sealed }

// beside is the file that what's from a and b may go in: a file's sealed texts
// may go in one that's named after it too (auth.json.old), for an entry that's
// moved aside.
func beside(a, b string) (string, bool) {
	if strings.HasPrefix(a, fromHome) && strings.HasPrefix(b, a+".") {
		return b, true
	}
	if strings.HasPrefix(b, fromHome) && strings.HasPrefix(a, b+".") {
		return a, true
	}
	return "", false
}

// expand is s with the variables in it as get has them.
func expand(s, plain string, get func(string) string) string {
	var b strings.Builder
	letter := func(c byte) bool { return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch n := s[i+1]; {
		case strings.IndexByte(plain, n) >= 0:
			b.WriteByte(n)
			i++
		case n == '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return b.String() + s[i:]
			}
			b.WriteString(get(s[i+2 : i+end]))
			i += end
		case letter(n):
			j := i + 1
			for j < len(s) && (letter(s[j]) || s[j] >= '0' && s[j] <= '9') {
				j++
			}
			b.WriteString(get(s[i+1 : j]))
			i = j - 1
		default:
			b.WriteByte('$')
		}
	}
	return b.String()
}
