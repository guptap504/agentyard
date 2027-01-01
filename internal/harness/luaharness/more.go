package luaharness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/harness"
)

// beginRE is what a sealed text may be asked to begin with: what a service has
// all its keys of one kind begin with ("gho_", "sk-ant-"), which is public. Its
// last character ends a word, so that it can't be made longer letter by letter
// until it has the rest.
var beginRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*([_-][A-Za-z0-9]+)*[_-]$`)

// kindOps are the methods of a sealed text that say what kind of text it is.
func (x *instance) kindOps(op func(name string, fn func(s *sealed, args []rt.Value) ([]rt.Value, error))) {
	// Which of these it begins with, or nil: a mark, such as "{", or how a kind
	// of key begins.
	op("begins", func(s *sealed, args []rt.Value) ([]rt.Value, error) {
		if s.made {
			return nil, errMade
		}
		for _, a := range args {
			w, _ := a.TryString()
			mark := len(w) == 1 && strings.Contains(`{["</#`, w)
			if !mark && (len(w) > 16 || !beginRE.MatchString(w)) {
				return nil, fmt.Errorf("a sealed text is asked only for a mark, such as \"{\", or for how a kind of key begins, up to a \"_\" or \"-\": not %q", w)
			}
			if !x.a.says(w) {
				return nil, errors.New("what's asked of a sealed text has to stand in the script, in one piece")
			}
			if x.call.asked++; x.call.asked > maxAsked {
				return nil, errors.New("that's too many questions about a sealed text in one call")
			}
			if bytes.HasPrefix(s.b, []byte(w)) {
				return []rt.Value{rt.StringValue(w)}, nil
			}
		}
		return []rt.Value{rt.NilValue}, nil
	})
	// Whether it's all letters, digits and "_".
	op("is_word", func(s *sealed, _ []rt.Value) ([]rt.Value, error) {
		if s.made {
			return nil, errMade
		}
		return []rt.Value{rt.BoolValue(wordRE.Match(s.b))}, nil
	})
	// How many bytes it has.
	op("size", func(s *sealed, _ []rt.Value) ([]rt.Value, error) {
		if s.made {
			return nil, errMade
		}
		return []rt.Value{rt.IntValue(int64(len(s.b)))}, nil
	})
}

var wordRE = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// moreLib is what more there is of json and install.
func (x *instance) moreLib(lib addLib) {
	lib("json", map[string]func([]rt.Value) ([]rt.Value, error){
		// uncommented is a text without its lines that are // comments.
		"uncommented": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.bytesOf(arg(args, 0))
			if err != nil {
				return nil, err
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			x.vm.R.RequireBytes(len(b))
			out := bytes.Join(slices.DeleteFunc(bytes.Split(b, []byte("\n")), func(l []byte) bool {
				return bytes.HasPrefix(bytes.TrimSpace(l), []byte("//"))
			}), []byte("\n"))
			if s != nil {
				return []rt.Value{x.hold(s.part(out))}, nil
			}
			return []rt.Value{textValue(x, string(out))}, nil
		},
		// first reads the first value there is, whatever comes after it, as
		// json.read does by a shape. With no shape it's an object, its numbers
		// as they're written.
		"first": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			d := json.NewDecoder(bytes.NewReader(b))
			if of := arg(args, 1); !of.IsNil() {
				sh, err := x.shapeArg(of)
				if err != nil {
					return nil, err
				}
				if s != nil {
					if err := sh.guard(); err != nil {
						return nil, err
					}
				}
				v, err := x.readBy(sh, b, s, func(_ []byte, to any) error { return d.Decode(to) })
				if err != nil {
					return []rt.Value{v, x.hold(&failure{err})}, nil
				}
				return []rt.Value{v}, nil
			}
			x.vm.R.RequireCPU(uint64(len(b)))
			d.UseNumber()
			var v map[string]any
			if err := d.Decode(&v); err != nil {
				return []rt.Value{rt.NilValue, x.hold(&failure{err})}, nil
			}
			if v == nil {
				return []rt.Value{rt.NilValue}, nil
			}
			if s != nil {
				x.cover(v, s.from, s.hide)
			}
			return []rt.Value{x.vm.ToLuaWith(v, x.exact())}, nil
		},
	})
	lib("install", map[string]func([]rt.Value) ([]rt.Value, error){
		// in_use is the version agents use on this machine, or the one given.
		"in_use": func(args []rt.Value) ([]rt.Value, error) {
			v, _ := arg(args, 0).TryString()
			return []rt.Value{textValue(x, harness.InUse(x.a.name, v))}, nil
		},
	})
}

// commands checks what a script says it runs to ask for a login.
func (r Reads) commands(name string, others []string) error {
	for _, c := range r.Commands {
		if strings.TrimSpace(c) != c || c == "" || strings.ContainsAny(c, "\n\r") {
			return fmt.Errorf("reads.commands: %q is no command line", c)
		}
		program, _, _ := strings.Cut(c, " ")
		if p := path.Base(program); p != name && slices.Contains(others, p) {
			return fmt.Errorf("the plugin of %s runs %q, which is %s's: a harness has only its own login", name, c, p)
		}
	}
	return nil
}

// programLine is the command line that runs the program at path p, which the
// user's settings name, on a system.
func programLine(goos, p string) string {
	if goos == "windows" {
		return `"` + p + `"`
	}
	return harness.ShellQuote(p)
}
