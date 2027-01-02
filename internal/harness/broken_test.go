package harness_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/harness/scripts"
)

// secret is in every login of brokenHost's, in a form that isn't known to be one.
const secret = "Zq7hunterTwoKx"

var (
	wordRE = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_-]{2,30}`)
	luaRE  = regexp.MustCompile(`attempt to |bad argument|expected, got|stack overflow`)
)

// maker makes files that a harness could have, as its script says it reads them
// (json.read's shapes), and then wrong in any way.
type maker struct {
	rnd    *rand.Rand
	words  []string
	shapes []shape
}

// shape is a table of a script whose values are kinds: a field's is a kind's
// name, a shape, a list with the one in it, or the name of a table.
type shape map[string]any

var kinds = []string{"string", "secret", "name", "integer", "number", "boolean", "time", "any", "raw"}

// shapesOf finds them in a script's text.
func shapesOf(src string) []shape {
	named := map[string][]shape{}
	var all []shape
	tableRE := regexp.MustCompile(`(?:([A-Z_]+) *= *(?:json\.shape *)?|[(, ])(\{)`)
	for _, m := range tableRE.FindAllStringSubmatchIndex(src, -1) {
		v, _ := table(src[m[4]:])
		if sh, ok := v.(shape); ok {
			all = append(all, sh)
			if m[2] >= 0 {
				named[src[m[2]:m[3]]] = append(named[src[m[2]:m[3]]], sh)
			}
		}
	}
	for _, sh := range all {
		for k, v := range sh {
			if n, ok := v.(string); ok && named[n] != nil {
				sh[k] = named[n][0]
			}
		}
	}
	return all
}

var fieldRE = regexp.MustCompile(`^\s*(?:([A-Za-z_]\w*)|\["([^"]+)"\]) *= *`)

// table reads the one that src starts with (nil: it's no shape), and gives
// what's after it.
func table(src string) (any, string) {
	sh, list, src := shape{}, any(nil), src[1:]
	for {
		src = strings.TrimLeft(src, " ,\n")
		if src == "" {
			return nil, ""
		}
		if src[0] == '}' {
			if list != nil && len(sh) == 0 {
				return []any{list}, src[1:]
			}
			if len(sh) == 0 {
				return nil, src[1:]
			}
			return sh, src[1:]
		}
		name := ""
		if m := fieldRE.FindStringSubmatch(src); m != nil {
			name, src = m[1]+m[2], src[len(m[0]):]
		}
		var v any
		switch {
		case strings.HasPrefix(src, "{"):
			v, src = table(src)
		case strings.HasPrefix(src, `"`):
			k, rest, _ := strings.Cut(src[1:], `"`)
			if src = rest; slices.Contains(kinds, k) {
				v = k
			}
		default:
			n := regexp.MustCompile(`^[A-Z_]+\b`).FindString(src)
			if src = src[len(n):]; n != "" {
				v = n
			}
		}
		if v == nil {
			return nil, src
		}
		if name == "" {
			list = v
		} else {
			sh[name] = v
		}
	}
}

func (m *maker) one(l []any) any { return l[m.rnd.IntN(len(l))] }

// jwt is a token whose claims are of any shape.
func (m *maker) jwt() string {
	c := map[string]any{"exp": time.Now().Add(time.Hour).Unix()}
	if o, ok := m.of(m.shapes[m.rnd.IntN(len(m.shapes))], 1).(map[string]any); ok {
		for k, v := range o {
			if s, _ := v.(string); !strings.Contains(s, secret) { // what's in one is no secret by itself
				c[k] = v
			}
		}
	}
	b, _ := json.Marshal(c)
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(b) + "." + secret
}

// of is a value of a kind or a shape, and now and then of none.
func (m *maker) of(kind any, depth int) any {
	if m.rnd.IntN(14) == 0 || depth > 6 {
		return m.one([]any{nil, true, -1, 1e300, "", "x", "sk-" + secret, []any{}, map[string]any{}, []any{nil}, map[string]any{"a": nil}})
	}
	switch k := kind.(type) {
	case shape:
		o := map[string]any{}
		for name, v := range k {
			if name == "*" {
				name = m.words[m.rnd.IntN(len(m.words))]
			}
			if m.rnd.IntN(5) > 0 {
				o[name] = m.of(v, depth+1)
			}
		}
		if m.rnd.IntN(4) == 0 {
			if more, ok := m.of(m.shapes[m.rnd.IntN(len(m.shapes))], depth+2).(map[string]any); ok {
				maps.Copy(o, more)
			}
		}
		return o
	case []any:
		l := []any{}
		for range m.rnd.IntN(4) {
			l = append(l, m.of(k[0], depth+1))
		}
		return l
	case string:
		soon := time.Now().Add(time.Hour)
		switch k {
		case "secret":
			if m.rnd.IntN(3) == 0 && depth < 4 {
				return m.jwt()
			}
			return m.one([]any{"sk-" + secret, "gho_" + secret + "0123456789"})
		case "integer":
			return m.one([]any{soon.UnixMilli(), soon.Unix(), 0, 1})
		case "number":
			return 1.5
		case "boolean":
			return m.rnd.IntN(2) == 0
		case "time":
			return soon.Format(time.RFC3339)
		}
		return m.one([]any{"", "", "x", m.words[m.rnd.IntN(len(m.words))], "https://api.example.com/v1"})
	}
	return map[string]any{"a": "b"}
}

func (m *maker) file() string {
	o := m.of(m.shapes[m.rnd.IntN(len(m.shapes))], 0)
	b, _ := json.Marshal(o)
	switch m.rnd.IntN(16) {
	case 0:
		return string(b[:m.rnd.IntN(len(b)+1)]) // half written
	case 1:
		return ""
	case 2:
		return "\x00\xff" + secret
	case 3:
		return "\ufeff" + string(b)
	case 4, 5:
		t, _ := toml.Marshal(o)
		return string(t)
	case 6:
		return m.one([]any{"sk-", "gho_"}).(string) + secret + "0123456789\n"
	case 7:
		return "go-keyring-base64:" + base64.StdEncoding.EncodeToString(b)
	}
	return string(b)
}

// brokenHost has a file wherever one is looked for, and so with variables and
// the store of secrets.
type brokenHost struct {
	*hostenvtest.Fake
	m *maker
}

func (h brokenHost) ReadFile(p string) ([]byte, error) {
	if h.m.rnd.IntN(5) == 0 {
		return h.Fake.ReadFile(p)
	}
	return []byte(h.m.file()), nil
}

func (h brokenHost) Getenv(string) string {
	return []string{"sk-" + secret, "/home/me/else", "1", "0", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", ""}[h.m.rnd.IntN(22)]
}

func (h brokenHost) Secret(ctx context.Context, it harness.SecretItem) ([]byte, error) {
	if h.m.rnd.IntN(2) == 0 {
		return h.Fake.Secret(ctx, it)
	}
	return []byte(h.m.file()), nil
}

func (h brokenHost) Shell(context.Context, string) ([]byte, error) { return []byte(h.m.file()), nil }

type tripper func(*http.Request) (*http.Response, error)

func (t tripper) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

// Whatever is in the user's files, looking for a login there ends with a login
// or with an error in words: none shows the login, and none is the script's own
// stumble. AGENTYARD_FUZZ=1m has it go on for as long as that.
func TestBrokenLogins(t *testing.T) {
	long, _ := time.ParseDuration(os.Getenv("AGENTYARD_FUZZ"))
	seed := uint64(1)
	if long > 0 {
		seed = uint64(time.Now().UnixNano())
	}
	t.Log("seed", seed)
	var stumbled sync.Map // what each script's reporter is, by its name
	before := luaharness.SetReport(func(name, fn string, err error) {
		if bad, ok := stumbled.Load(name); ok {
			bad.(func(what, s string))(fn+" stumbled", err.Error())
		}
	})
	t.Cleanup(func() { luaharness.SetReport(before) })
	for i, a := range scripts.All() {
		t.Run(a.Name(), func(t *testing.T) {
			t.Parallel()
			files, err := a.Files()
			if err != nil {
				t.Fatal(err)
			}
			find := a.Auth().Host
			if find == nil || find.Find == nil {
				t.Skip("it doesn't look for its login by itself (auth.host.find)")
			}
			src := string(files[a.Name()+".lua"])
			m := &maker{rand.New(rand.NewPCG(seed, uint64(i))), slices.Compact(slices.Sorted(slices.Values(wordRE.FindAllString(src, -1)))), shapesOf(src)}
			if len(m.shapes) == 0 {
				t.Fatal("no shape found in its script")
			}
			a.Client = &http.Client{Transport: tripper(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: []int{200, 200, 400, 401, 500}[m.rnd.IntN(5)], Header: http.Header{}, Body: io.NopCloser(strings.NewReader(m.file()))}, nil
			})}
			var mu sync.Mutex
			told := map[string]bool{}
			bad := func(what, s string) {
				mu.Lock()
				defer mu.Unlock()
				if k := what + regexp.MustCompile(`[0-9]+`).ReplaceAllString(s[:min(len(s), 60)], "N"); !told[k] && len(told) < 12 {
					told[k] = true
					t.Errorf("%s: %.400q", what, s)
				}
			}
			stumbled.Store(a.Name(), bad)
			tries, found := 0, 0
			for began := time.Now(); tries < 1000 || time.Since(began) < long; tries++ {
				goos := []string{"darwin", "linux", "windows"}[tries%3]
				home := "/home/me"
				if goos == "windows" {
					home = `C:\Users\me`
				}
				l, err := find.Find(context.Background(), brokenHost{hostenvtest.New(goos, home), m})
				if err == nil && l.AccessToken != "" {
					found++
				}
				if err != nil {
					if strings.Contains(err.Error(), secret) {
						bad("its error shows the login", err.Error())
					}
					if luaRE.MatchString(err.Error()) {
						bad("it stumbled", err.Error())
					}
				}
				if s := fmt.Sprintf("%+v", reflect.ValueOf(l.LoginMeta)); strings.Contains(s, secret) {
					bad("what's known of the login shows it", s)
				}
			}
			t.Log(len(m.shapes), "shapes,", tries, "tries,", found, "logins")
			if found == 0 {
				t.Error("the files made here are too wrong to have a login")
			}
		})
	}
}

// A script that came damaged, or with a mistake in it, is an error to say, and
// takes nothing else with it. AGENTYARD_FUZZ=1m has it go on for as long.
func TestBrokenScripts(t *testing.T) {
	long, _ := time.ParseDuration(os.Getenv("AGENTYARD_FUZZ"))
	seed := uint64(1)
	if long > 0 {
		seed = uint64(time.Now().UnixNano())
	}
	t.Log("seed", seed)
	for i, a := range scripts.All() {
		t.Run(a.Name(), func(t *testing.T) {
			t.Parallel()
			files, err := a.Files()
			if err != nil {
				t.Fatal(err)
			}
			name := a.Name() + ".lua"
			src, rnd := string(files[name]), rand.New(rand.NewPCG(seed, uint64(i)))
			tries, fine := 0, 0
			for began := time.Now(); tries < 40 || time.Since(began) < long; tries++ {
				s := src
				for range 1 + rnd.IntN(3) {
					at := rnd.IntN(len(s))
					n := min(rnd.IntN(1+rnd.IntN(200)), len(s)-at)
					switch rnd.IntN(5) {
					case 0: // a piece is gone
						s = s[:at] + s[at+n:]
					case 1: // or twice there
						s = s[:at+n] + s[at:]
					case 2: // or of elsewhere
						from := rnd.IntN(len(s) - n + 1)
						s = s[:at] + s[from:from+n] + s[at+n:]
					case 3:
						s = s[:at] + string([]byte{byte(rnd.IntN(256))}) + s[at:]
					case 4: // or the end is missing
						if rnd.IntN(8) == 0 {
							s = s[:at+1]
						}
					}
				}
				b := maps.Clone(files)
				b[name] = []byte(s)
				x := luaharness.New(a.Name(), luaharness.MemFS(b))
				x.Place()
				start := time.Now()
				if err := x.Load(); err == nil {
					fine++
					x.Info()
					x.Auth()
					x.UI()
					h := hostenvtest.New("linux", "/home/me")
					if f := x.Auth().Host; f != nil && f.Find != nil {
						_, _ = f.Find(context.Background(), h)
					}
					_, _ = x.Install(harness.InstallInput{})
					_, _ = x.Configure(harness.Input{Name: "a", StateDir: "/s", GuestState: "/state", Workdir: "/w", UserHome: "/home/me", OS: "linux"})
				}
				if d := time.Since(start); d > 30*time.Second {
					t.Errorf("it took %s", d)
				}
			}
			t.Log(tries, "tries,", fine, "loaded")
		})
	}
}
