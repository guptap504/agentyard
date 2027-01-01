// Package score compares each harness written in Lua with the one in Go: the
// same inputs to every method and every function that can be reached from
// harness.Adapter, and the results compared exactly. Run it with
//
//	go test ./internal/harness/score -run TestScore -v
//
// A function for which there's no input yet is listed, so nothing is left out
// unseen. SCORE_ONLY names one harness, SCORE_SHOW how many differences to
// print (8), SCORE_N how many inputs of each kind to make up (400).
package score

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/agy"
	_ "github.com/guptap504/agentyard/internal/harness/all"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/harness/codex"
	"github.com/guptap504/agentyard/internal/harness/copilot"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/opencode"
	"github.com/guptap504/agentyard/internal/harness/pi"
	"github.com/guptap504/agentyard/internal/harness/scripts"
)

// inGo are the adapters the scripts are compared with; nothing else runs them.
var inGo = map[string]harness.Adapter{
	"agy": agy.Adapter{}, "claude": claude.Adapter{}, "codex": codex.Adapter{},
	"copilot": copilot.Adapter{}, "opencode": opencode.Adapter{}, "pi": pi.Adapter{},
}

func setting(name string, or int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return or
}

// one is one input of a function. args is asked once for each side, so that
// neither sees what the other did to it; after is what else came of the call.
type one struct {
	name string
	args func() (args []any, after func() any)
	// known is why it differs, when that's told in docs/harness-lua.md.
	known string
}

func given(name string, args ...any) one {
	return one{name: name, args: func() ([]any, func() any) { return args, nil }}
}

// tally is what there is to say of one function or method.
type tally struct{ equal, total, panics int }

type score struct {
	t     *testing.T
	name  string
	g     harness.Adapter
	total string
	in    inputs
	paths map[string]*tally
	none  map[string]bool // functions with no input
	diffs []string
	said  []string // what the script's functions reported
	now   string   // the input that's compared
	bad   bool
	turn  map[string]int
	why   map[string]int // the cases that differ for a reason that's known
	known string         // this one's ("": none, "-": it has another too)
}

// differ notes a difference; known is the reason when it's one that's told in
// docs/harness-lua.md. It counts as a difference all the same.
func (s *score) differ(path, format string, args ...any) { s.differs("", path, format, args...) }

func (s *score) differs(known, path, format string, args ...any) {
	s.bad = true
	if s.known == "" && known != "" {
		s.known = known
	} else if s.known != known {
		s.known = "-"
	}
	if known != "" && s.now != "as it is" {
		return // told by how many there are
	}
	s.diffs = append(s.diffs, fmt.Sprintf("%s [%s]: %s", path, s.now, fmt.Sprintf(format, args...)))
}

var goType = regexp.MustCompile(`of type \S*struct \{|of type [][*]*[a-z]+\.[a-z]|Go struct field [A-Za-z]+\.|type mismatch for struct \{`)

var (
	hidden     = regexp.MustCompile(`^[A-Za-z0-9+/=_.~-]{36,}$`)
	hiddenWord = regexp.MustCompile(`"[A-Za-z0-9+/=_.~-]{36,}"`)
)

func (s *score) at(path string) *tally {
	if s.paths[path] == nil {
		s.paths[path] = &tally{}
	}
	return s.paths[path]
}

// call runs one function on both sides with each of its inputs. key is where
// its inputs are found, without the indexes of what it's in.
func (s *score) call(path string, g, l reflect.Value) {
	cases := s.in.of(path)
	if len(cases) == 0 {
		s.none[path] = true
		return
	}
	// A function of each of many starts or installs gets a few of its inputs
	// each time, and all of them in turn.
	if few := 24; strings.Contains(path, "()") && len(cases) > few {
		i := s.turn[path]
		s.turn[path] = i + few
		part := make([]one, few)
		for n := range part {
			part[n] = cases[(i+n)%len(cases)]
		}
		cases = part
	}
	outer := s.now
	defer func() { s.now = outer }()
	for _, c := range cases {
		s.now = strings.TrimPrefix(outer+" > "+c.name, " > ")
		run := func(f reflect.Value) (out []reflect.Value, after any, panicked any) {
			args, then := c.args()
			in := make([]reflect.Value, len(args))
			for i, a := range args {
				if in[i] = reflect.ValueOf(a); a == nil {
					in[i] = reflect.Zero(f.Type().In(i))
				} else if in[i].Type() != f.Type().In(i) {
					v := reflect.New(f.Type().In(i)).Elem()
					v.Set(in[i].Convert(f.Type().In(i)))
					in[i] = v
				}
			}
			defer func() { panicked = recover() }()
			out = f.Call(in)
			if then != nil {
				after = then()
			}
			return
		}
		gOut, gAfter, gPanic := run(g)
		n := s.at(path)
		if gPanic != nil { // there's nothing to be equal to
			n.panics++
			continue
		}
		lOut, lAfter, lPanic := run(l)
		n.total++
		before, knew := s.bad, s.known
		s.bad, s.known = false, ""
		if lPanic != nil {
			s.differ(path, "panics: %.300v", lPanic)
		} else {
			for i := range gOut {
				s.same(path+"()"+strings.Repeat("'", i), gOut[i], lOut[i])
			}
			s.same(path+"() left", reflect.ValueOf(&gAfter).Elem(), reflect.ValueOf(&lAfter).Elem())
		}
		if !s.bad {
			n.equal++
		} else if c.known != "" {
			s.why[c.known]++
		} else if s.known != "" && s.known != "-" {
			s.why[s.known]++
		}
		s.bad, s.known = s.bad || before, knew
	}
}

var (
	tErr  = reflect.TypeFor[error]()
	tTime = reflect.TypeFor[time.Time]()
)

func short(v any) string {
	s := fmt.Sprintf("%+v", v)
	if len(s) > 600 {
		s = s[:600] + "…"
	}
	return s
}

func number(v reflect.Value) (float64, bool) {
	switch v.Kind() {
	case reflect.Int, reflect.Int64:
		return float64(v.Int()), true
	case reflect.Float64:
		return v.Float(), true
	}
	return 0, false
}

// same compares two values, and runs the functions in them.
func (s *score) same(path string, g, l reflect.Value) {
	t := g.Type()
	switch t {
	case tErr:
		s.sameErr(path, g, l)
		return
	case tTime:
		if a, b := g.Interface().(time.Time), l.Interface().(time.Time); !a.Equal(b) {
			s.differ(path, "%v, not %v", b, a)
		}
		return
	}
	switch t.Kind() {
	case reflect.Func:
		if g.IsNil() != l.IsNil() {
			s.differ(path, "nil is %v, not %v", l.IsNil(), g.IsNil())
		} else if !g.IsNil() {
			s.call(path, g, l)
		}
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			p := path + "." + f.Name
			if f.Anonymous {
				p = path
			}
			s.same(p, g.Field(i), l.Field(i))
		}
	case reflect.Pointer, reflect.Interface:
		if g.IsNil() || l.IsNil() {
			if g.IsNil() != l.IsNil() {
				s.differ(path, "%s, not %s", short(l.Interface()), short(g.Interface()))
			}
			return
		}
		a, b := g.Elem(), l.Elem()
		if a.Type() != b.Type() {
			x, ok := number(a)
			y, also := number(b) // in an any, a whole number is an int64 from Lua
			if !ok || !also || x != y {
				s.differ(path, "%s %s, not %s %s", b.Type(), short(b.Interface()), a.Type(), short(a.Interface()))
			}
			return
		}
		s.same(path, a, b)
	case reflect.Slice:
		if g.IsNil() != l.IsNil() || g.Len() != l.Len() {
			s.differ(path, "%s (nil %v), not %s (nil %v)", short(l.Interface()), l.IsNil(), short(g.Interface()), g.IsNil())
			return
		}
		if t.Elem().Kind() == reflect.Uint8 {
			if string(g.Bytes()) != string(l.Bytes()) {
				s.differ(path, "%q, not %q", l.Bytes(), g.Bytes())
			}
			return
		}
		for i := range g.Len() {
			s.same(path+"[]", g.Index(i), l.Index(i))
		}
	case reflect.Map:
		if g.IsNil() != l.IsNil() || g.Len() != l.Len() {
			s.differ(path, "%s (nil %v), not %s (nil %v)", short(l.Interface()), l.IsNil(), short(g.Interface()), g.IsNil())
			return
		}
		for _, k := range g.MapKeys() {
			y := l.MapIndex(k)
			if !y.IsValid() {
				s.differ(path, "has no %v", k)
				continue
			}
			s.same(path+"."+fmt.Sprint(k), g.MapIndex(k), y)
		}
	case reflect.String:
		if g.String() != l.String() {
			a, b := g.String(), l.String()
			i := 0
			for i < len(a) && i < len(b) && a[i] == b[i] {
				i++
			}
			from := max(0, i-60)
			known := ""
			if b == "" && hidden.MatchString(a) {
				known = "a text that looks like a token is hidden"
			}
			s.differs(known, path, "%q, not %q (from %d)", b[from:min(len(b), i+160)], a[from:min(len(a), i+160)], from)
		}
	default:
		if !g.Equal(l) {
			s.differ(path, "%v, not %v", l, g)
		}
	}
}

// hides reports whether b is a, but for single words that a script hid in it.
func hides(a, b string) bool {
	return strings.Contains(b, "[hidden]") && regexp.MustCompile(`^`+strings.ReplaceAll(regexp.QuoteMeta(b), `\[hidden\]`, `\S+`)+`$`).MatchString(a)
}

// sameErr: an error's text, and what the rest of agentyard asks of one.
func (s *score) sameErr(path string, g, l reflect.Value) {
	a, _ := g.Interface().(error)
	b, _ := l.Interface().(error)
	if a == nil || b == nil {
		if a != nil || b != nil {
			s.differ(path, "error %v, not %v", b, a)
		}
		return
	}
	if a.Error() != b.Error() {
		known := ""
		switch {
		case goType.MatchString(a.Error()):
			known = "the error names a type of Go's"
		case strings.Contains(a.Error(), `strconv.ParseInt: parsing "`):
			known = "the error shows a number that's wrong, of a file with a login"
		case b.Error() == hiddenWord.ReplaceAllString(a.Error(), `"hidden"`):
			known = "a text that looks like a token is hidden in the error"
		case hides(a.Error(), b.Error()):
			known = "the error shows what may be a login"
		}
		s.differs(known, path, "error %q, not %q", b, a)
	}
	for _, is := range []error{harness.ErrNoLogin, harness.ErrNotReusable, fs.ErrNotExist} {
		if errors.Is(a, is) != errors.Is(b, is) {
			s.differ(path, "error %q is %q: %v, not %v", b, is, errors.Is(b, is), errors.Is(a, is))
		}
	}
	if x, y := harness.PlacesOf(a), harness.PlacesOf(b); !slices.Equal(x, y) {
		s.differ(path, "looked in %v, not %v", y, x)
	}
}

func TestScore(t *testing.T) {
	scores := map[string]*score{}
	luaharness.SetReport(func(h, fn string, err error) { // each runs its functions one by one
		if s := scores[h]; s != nil {
			s.said = append(s.said, fmt.Sprintf("%s [%s]: %v", fn, s.now, err))
		}
	})

	var lua []*luaharness.Adapter
	for _, l := range scripts.All() {
		if only := os.Getenv("SCORE_ONLY"); only != "" && only != l.Name() {
			continue
		}
		g, ok := inGo[l.Name()]
		if !ok {
			t.Fatalf("there's no %s in Go", l.Name())
		}
		l.Others = harness.ByName
		l.Client = madeUpService // never the network
		lua = append(lua, l)
		scores[l.Name()] = &score{t: t, name: l.Name(), g: g, paths: map[string]*tally{}, none: map[string]bool{}, why: map[string]int{}, turn: map[string]int{}}
	}
	t.Run("compare", func(t *testing.T) {
		for _, l := range lua {
			t.Run(l.Name(), func(t *testing.T) {
				t.Parallel()
				if err := l.Load(); err != nil {
					t.Fatal(err)
				}
				s := scores[l.Name()]
				s.in = inputsOf(t, s.g)
				s.compare(t, l)
			})
		}
	})
	for _, l := range lua {
		if s := scores[l.Name()]; s.total != "" {
			took := ""
			if !testing.Short() {
				took = "; " + speed(s.g, l, s.in)
			}
			t.Logf("SCORE %-9s %s%s", l.Name(), s.total, took)
		}
	}
}

func (s *score) compare(t *testing.T, l *luaharness.Adapter) {
	// What's the same each time is one case for each method, and every
	// function in it one for each input.
	gv, lv := reflect.ValueOf(s.g), reflect.ValueOf(harness.Adapter(l))
	for _, m := range []string{"Info", "Auth", "Events", "Status", "Context", "UI"} {
		s.bad, s.now = false, "as it is"
		before := len(s.diffs)
		a, b := gv.MethodByName(m).Call(nil)[0], lv.MethodByName(m).Call(nil)[0]
		s.same(m, a, b)
		n := s.at(m)
		n.total++
		if !slices.ContainsFunc(s.diffs[before:], func(d string) bool { return strings.Contains(d, "[as it is]") }) {
			n.equal++
		}
	}
	for _, m := range []string{"Install", "Configure", "Render", "HasConversation"} {
		s.now = ""
		s.call(m, gv.MethodByName(m), lv.MethodByName(m))
	}
	equal, cases, known := 0, 0, 0
	var b strings.Builder
	for _, p := range slices.Sorted(maps.Keys(s.paths)) {
		n := s.paths[p]
		equal, cases = equal+n.equal, cases+n.total
		mark := ""
		if n.equal != n.total {
			mark = "  <--"
		}
		fmt.Fprintf(&b, "  %-44s %6d / %-6d%s", p, n.equal, n.total, mark)
		if n.panics > 0 {
			fmt.Fprintf(&b, "  (and %d on which Go panics)", n.panics)
		}
		b.WriteByte('\n')
	}
	t.Logf("%s, by function:\n%s", s.name, b.String())
	if len(s.none) > 0 {
		t.Logf("%s, no case yet: %s", s.name, strings.Join(slices.Sorted(maps.Keys(s.none)), ", "))
	}
	show := setting("SCORE_SHOW", 8)
	seen := map[string]int{}
	for _, d := range s.diffs {
		p, _, _ := strings.Cut(d, " [")
		if seen[p]++; seen[p] <= 2 && show > 0 {
			show--
			t.Logf("%s differs: %s", s.name, d)
		}
	}
	for i, r := range s.said {
		if i == 5 {
			break
		}
		t.Logf("%s reported: %s", s.name, r)
	}
	for _, w := range slices.Sorted(maps.Keys(s.why)) {
		known += s.why[w]
		t.Logf("%s: %d differ only in this: %s", s.name, s.why[w], w)
	}
	s.total = fmt.Sprintf("%d / %d equal, %d with no case", equal, cases, len(s.none))
	if n := cases - equal - known; n > 0 || len(s.none) > 0 {
		t.Errorf("%s isn't there yet: %d differ with no known reason", s.name, n)
	}
}

// speed is how long the calls that are made all the time take on each side.
func speed(g, l harness.Adapter, in inputs) string {
	took := func(f func()) time.Duration {
		f()
		r := testing.Benchmark(func(b *testing.B) {
			for b.Loop() {
				f()
			}
		})
		return time.Duration(r.NsPerOp())
	}
	hook, payload := in.hook()
	defer luaharness.SetReport(luaharness.SetReport(func(string, string, error) {}))
	out := ""
	for _, c := range []struct {
		what string
		f    func(a harness.Adapter) func()
	}{
		{"Status()", func(a harness.Adapter) func() { return func() { a.Status() } }},
		{"Events()", func(a harness.Adapter) func() { return func() { a.Events() } }},
		{"a hook read", func(a harness.Adapter) func() { return func() { a.Events().Translate(hook, payload) } }},
	} {
		out += fmt.Sprintf("%s %v, Lua %v; ", c.what, took(c.f(g)), took(c.f(l)))
	}
	cold := took(func() {
		for _, a := range scripts.All() {
			if a.Name() == l.Info().Name {
				if err := a.Load(); err != nil {
					panic(err)
				}
			}
		}
	})
	return out + fmt.Sprintf("a script's first load %v", cold)
}
