package luaharness

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"

	rt "github.com/arnodel/golua/runtime"
)

// sealed stands in for a text that the script may pass on but never read: a
// login, or a file that may hold one. It's good for the call it was made in.
// What the script can ask of one is in sealedOps, and none of it gives the
// text away.
type sealed struct {
	in   *call
	b    []byte
	from string // where it's from, which is what it may be put in again
	hide bool   // all that's read of it comes sealed: its name says it's a secret
	made bool   // the script put it together: nothing can be asked of it, or read from it
}

// Where a sealed text is from.
const (
	fromLogin = "login" // the host's: only ever a Login's token
	fromReply = "reply" // what a service or a command answered: as a login, but never run
	fromInput = "input" // what agentyard gave: may go in the agent's files
	fromHome  = "home:" // a file of the agent's home: may go in that one again
	fromMixed = "mixed" // of several places: may go nowhere
)

// isLogin is where a Login's token may be from.
func isLogin(from string) bool { return from == fromLogin || from == fromReply }

var (
	errSealed = errors.New("a sealed text can't go there: it may be a login, which only agentyard reads")
	errOld    = errors.New("a sealed text is good only for the call it was given in")
	errMade   = errors.New("nothing can be asked of, read from or run with a sealed text that the script put together")
)

// minAsked is how long a text has to be to ask whether a sealed one has it, and
// maxAsked for how many a call may: shorter ones would spell a login out. The
// same one counts once, as a file can have any number of logins to look at.
const (
	minAsked = 8
	maxAsked = 64
)

// part is b, which was made of s.
func (s *sealed) part(b []byte) *sealed {
	return &sealed{in: s.in, b: b, from: s.from, hide: s.hide, made: s.made}
}

func (c *call) seal(b []byte, from string) *sealed { return &sealed{in: c, b: b, from: from} }

// open is s's text for c, whose from has to be one of may.
func (c *call) open(s *sealed, may func(from string) bool) (string, error) {
	if s.in != c {
		return "", errOld
	}
	if !may(s.from) {
		return "", errSealed
	}
	return string(s.b), nil
}

// ask counts a question about a sealed text that says something of it. What's
// asked for stands in the script as it is: one put together while it runs could
// go letter by letter until it has all of a login. And a text that the script
// made has a part it knows beside what it doesn't, which would do the same.
func (c *call) ask(s *sealed, what string) error {
	if s.in != c {
		return errOld
	}
	if s.made {
		return errMade
	}
	if !c.a.says(what) {
		return errors.New("what's asked of a sealed text has to stand in the script, in one piece")
	}
	if len(what) < minAsked {
		return errors.New("a sealed text is only searched for 8 characters or more")
	}
	return c.count(what)
}

func (c *call) count(what string) error {
	if c.asked == nil {
		c.asked = map[string]bool{}
	}
	if c.asked[what] = true; len(c.asked) > maxAsked {
		return errors.New("that's too many questions about a sealed text in one call")
	}
	return nil
}

// says reports whether the script has w in it, as it is or as it's written
// between quotes.
func (a *Adapter) says(w string) bool {
	return strings.Contains(a.source, w) || strings.Contains(a.source, quoted.Replace(w))
}

var quoted = strings.NewReplacer("\\", `\\`, "\n", `\n`, "\t", `\t`, `"`, `\"`)

var asks = map[string]func(s, w []byte) bool{"starts": bytes.HasPrefix, "ends": bytes.HasSuffix, "contains": bytes.Contains}

// sealedOps are the methods of a sealed text.
func (x *instance) sealedOps() *rt.Table {
	t := rt.NewTable()
	op := func(name string, fn func(s *sealed, args []rt.Value) ([]rt.Value, error)) {
		x.vm.Def(t, name, func(args []rt.Value) ([]rt.Value, error) {
			if len(args) == 0 {
				return nil, errors.New("call it as s:" + name + "(…)")
			}
			s, ok := held[*sealed](args[0])
			if !ok {
				return nil, errors.New("call it as s:" + name + "(…)")
			}
			if s.in != x.call {
				return nil, errOld
			}
			x.vm.R.RequireCPU(uint64(len(s.b)))
			return fn(s, args[1:])
		})
	}
	text := func(args []rt.Value) string {
		if len(args) == 0 {
			return ""
		}
		s, _ := args[0].TryString()
		return s
	}
	op("trim", func(s *sealed, _ []rt.Value) ([]rt.Value, error) {
		return []rt.Value{x.hold(s.part(bytes.TrimSpace(s.b)))}, nil
	})
	op("lower", func(s *sealed, _ []rt.Value) ([]rt.Value, error) {
		return []rt.Value{x.hold(s.part(bytes.ToLower(s.b)))}, nil
	})
	op("blank", func(s *sealed, _ []rt.Value) ([]rt.Value, error) {
		return []rt.Value{rt.BoolValue(len(bytes.TrimSpace(s.b)) == 0)}, nil
	})
	// Whether it's one of these, whole: short words, such as "0" or "off".
	op("is", func(s *sealed, args []rt.Value) ([]rt.Value, error) {
		if s.made {
			return nil, errMade
		}
		for _, a := range args {
			if w, _ := a.TryString(); len(w) <= 16 && x.a.says(w) && w == string(s.b) {
				return []rt.Value{rt.BoolValue(true)}, nil
			}
		}
		return []rt.Value{rt.BoolValue(false)}, nil
	})
	op("cut", func(s *sealed, args []rt.Value) ([]rt.Value, error) {
		w := text(args)
		if err := x.call.ask(s, w); err != nil {
			return nil, err
		}
		rest, ok := bytes.CutPrefix(s.b, []byte(w))
		return []rt.Value{x.hold(s.part(rest)), rt.BoolValue(ok)}, nil
	})
	for name, has := range asks {
		op(name, func(s *sealed, args []rt.Value) ([]rt.Value, error) {
			w := text(args)
			if err := x.call.ask(s, w); err != nil {
				return nil, err
			}
			return []rt.Value{rt.BoolValue(has(s.b, []byte(w)))}, nil
		})
	}
	op("with_prefix", func(s *sealed, args []rt.Value) ([]rt.Value, error) {
		out := s.part(append([]byte(text(args)), s.b...))
		out.made = true
		return []rt.Value{x.hold(out)}, nil
	})
	op("placeholder", func(s *sealed, _ []rt.Value) ([]rt.Value, error) { return placeholder(s) })
	// integer is the whole number it is, such as a time, or nil and what's wrong.
	op("integer", func(s *sealed, _ []rt.Value) ([]rt.Value, error) {
		n, err := strconv.ParseInt(string(s.b), 10, 64)
		if err != nil || len(s.b) > 16 || s.made { // of its own error, the text is part
			return []rt.Value{rt.NilValue, x.hold(&failure{errors.New("it isn't a whole number")})}, nil
		}
		return []rt.Value{rt.IntValue(n)}, nil
	})
	x.kindOps(op)
	return t
}

func (x *instance) sealedOut(b []byte, from string) []rt.Value {
	return []rt.Value{x.hold(x.call.seal(b, from))}
}

// Texts that look like a secret, wherever they're found.
var (
	longWord = regexp.MustCompile(`^[A-Za-z0-9+/=_.~-]{36,}$`)
	uuid     = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)
	known    = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:sk-|sk_|ya29\.|gh[opusr]_|github_pat_|AIza|xai-|gsk_|xox[abprs]-|eyJ|csk-|fw_|hf_)[A-Za-z0-9_.-]{12,}`)
)

// looksSecret reports whether s may be a key or a token. A path isn't one.
func looksSecret(s string) bool {
	if known.MatchString(s) {
		return true
	}
	return longWord.MatchString(s) && !uuid.MatchString(s) && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "./") && !strings.HasPrefix(s, "~")
}

// secretAsName reports whether what stands where a name should is a key or a
// token all the same. Long words are names too (an account's, a project's), so
// it takes more than looksSecret. A script never sees an entry of that name.
func secretAsName(s string) bool {
	return known.MatchString(s) || len(s) > 64 && looksSecret(s)
}

// cover seals what may be a secret in a value read from a sealed text: by its
// look, its name, or the names it's under (all: everything).
func (x *instance) cover(v any, from string, all bool) any {
	switch v := v.(type) {
	case string:
		if all || looksSecret(v) {
			x.vm.R.RequireBytes(len(v))
			return x.call.seal([]byte(v), from)
		}
	case []any:
		for i := range v {
			v[i] = x.cover(v[i], from, all)
		}
	case map[string]any:
		for k := range v {
			if secretAsName(k) {
				delete(v, k)
				continue
			}
			v[k] = x.cover(v[k], from, all || secretName(k) || secretsUnder(k))
		}
	}
	return v
}

// secretsUnder reports whether what's in a table of that name is as its user
// named it, and so may be a key under any name.
func secretsUnder(n string) bool {
	switch strings.ToLower(n) {
	case "env", "environment", "headers", "http_headers", "httpheaders", "env_http_headers":
		return true
	}
	return false
}

// secretName reports whether a field or a variable of that name holds a key or
// a token, whatever the script says.
func secretName(n string) bool {
	n = strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(n))
	switch n {
	case "access", "refresh", "jwt", "cookie", "authorization":
		return true
	}
	for _, end := range []string{"token", "key", "secret", "password", "passwd", "credential", "credentials"} {
		if strings.HasSuffix(n, end) {
			return true
		}
	}
	return false
}
