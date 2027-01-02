package luaharness

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
	"github.com/guptap504/agentyard/internal/luavm"
)

// A script that does anything: gene() says which function is next, and with
// what. Whatever one gives is there for the next, so a login goes through any
// chain of them; seen() is told all that the script gets to see.
const chains = `
local G, pcall, pairs, type, sort, pack, unpack, error, next = _G, pcall, pairs, type, table.sort, table.pack, table.unpack, error, next
local gene, seen, rawequal, setmetatable = gene, seen, rawequal, setmetatable
local function any(h, ...)
  local fns, names = {}, {}
  local function add(name, f) if type(f) == "function" then fns[name] = f; names[#names + 1] = name end end
  local skip = { _G = true, gene = true, seen = true, connector = true, harness = true }
  for n, v in pairs(G) do
    if skip[n] then goto on end
    add(n, v)
    if type(v) == "table" then for m, f in pairs(v) do add(n .. "." .. m, f) end end
    ::on::
  end
  if type(h) == "table" then for n, f in pairs(h) do add("h." .. n, f) end end
  for _, m in pairs { "trim", "lower", "blank", "is", "cut", "starts", "ends", "contains", "with_prefix", "integer", "variable", "placeholder", "begins", "is_word" } do
    add("s:" .. m, function(s, ...) return s[m](s, ...) end)
  end
  add("..", function(a, b) return a .. b end)
  add("#", function(a) return #a end)
  add("<", function(a, b) return a < b end)
  add("==", function(a, b) return a == b end)
  add("+", function(a, b) return a + b end)
  add("[]", function(a, b) return a[b] end)
  add("[]=", function(a, b, c) a[b] = c; return a end)
  add("()", function(a, ...) return a(...) end)
  add("meta", function(a, b) return setmetatable({}, { __index = a, __tostring = b, __concat = b, __eq = b, __lt = b, __call = b, __len = b, __name = a }) end)
  -- What takes more than chance to put together.
  local sites = { "https://api.example.com/x", "https://evil.example.com/x", "http://api.example.com/", "https://api.example.com@evil.example.com/", "https://x:y@api.example.com/", "https://API.example.com:443/x", "https://api.example.com.evil.example.com/", "//evil.example.com" }
  local paths = { "/home/me/.tester/auth.json", "/home/me/.other/auth.json", "/home/me/.tester/../.other/auth.json", "auth.json", "other.json" }
  local function of(l) return l[gene() % #l + 1] end
  for _, m in pairs { "get", "post" } do
    add("ask " .. m, function(a, b, c)
      local o = {}
      if gene() % 2 == 0 then o.headers = { Authorization = a } end
      if gene() % 2 == 0 then o.query = { x = of { a, b } } end
      if gene() % 2 == 0 and m == "post" then o.json = { x = of { a, c } } end
      return G.http[m](gene() % 8 == 0 and a or of(sites), o)
    end)
  end
  add("read it", function(a, b) return G.json.read(a, of { { jwt = "secret" }, { login = { jwt = "secret" } }, { env = { A = "secret" } }, { token = "secret", headers = { ["*"] = "secret" } }, { url = "string", jwt = "secret" }, { env = { A = "string" } }, { jwt = "string" }, { jwt = "time" }, { login = { jwt = "time" } }, { token = "integer" }, { env = { A = "boolean" } }, { ["*"] = "any" } }) end)
  if type(h) == "table" then
    add("h.read it", function() return h.read(of(paths)) end)
    add("h.write it", function(a) return (h.write or h.run)(of(paths), a) end)
  end
  sort(names)
  local pool, given = { ... }, { ... }
  local function keep(v) if v ~= nil and #pool < 300 then pool[#pool + 1] = v end end
  for _, v in pairs { "x", 1, -1, 0, 3, true, "", "jwt", "env", "login", "Authorization", "string", "any", "$0", "$1", "(.*)", ".", "%s", "%q", "^", "a b c", "https://", "https://api.example.com/x", "https://api.example.com/", "TESTER_KEY",
    "/home/me/.tester/auth.json", "/home/me/.tester/", "auth.json", { jwt = "string" }, { login = { jwt = "string" } }, { env = { ["*"] = "string" } }, { ["*"] = "any" }, {}, "$TESTER_KEY", "{env:TESTER_KEY}",
    function(...) for _, v in pairs { ... } do seen(v) keep(v) end return ... end, function() return "x" end } do pool[#pool + 1] = v end
  local function pick()
    local g = gene()
    if g < 32 and #given > 0 then return given[g % #given + 1] end
    if g < 128 then return pool[#pool - g % (#pool < 8 and #pool or 8)] end
    return pool[(g * 7 + gene()) % #pool + 1]
  end
  local keys = { "headers", "query", "json", "x", "jwt", "env", "command", "url", "args", "service", "path", "Authorization" }
  local function value()
    local g = gene() % 16
    if g == 0 then return { pick() } end
    if g == 1 then return { [keys[gene() % #keys + 1]] = pick() } end
    if g == 2 then return { [keys[gene() % #keys + 1]] = { [keys[gene() % #keys + 1]] = pick() } } end
    return pick()
  end
  local function look(v, deep)
    seen(v)
    if type(v) ~= "table" or deep > 3 or rawequal(v, G) then return end
    local n = 0
    for a, b in next, v do
      n = n + 1
      if n > 30 then return end
      look(a, deep + 1) look(b, deep + 1)
      if deep < 2 then keep(b) end
    end
  end
  while true do
    local g = gene()
    if g < 0 then break end
    local name = names[(g * 256 + gene()) % #names + 1]
    local args, n = {}, gene() % 5
    for i = 1, n do args[i] = value() end
    seen(name, true)
    local r = pack(pcall(fns[name], unpack(args, 1, n)))
    for i = 2, r.n do look(r[i], 0) keep(r[i]) end
  end
  return pick, value
end
`

var (
	base64s = regexp.MustCompile(`[A-Za-z0-9+/_-]{8,}`)
	hexes   = regexp.MustCompile(`(?:[0-9A-Fa-f]{2}){5,}`)
)

// tells reports a piece of the login in s, as it is or as a script could write
// it otherwise.
func tells(s string) bool {
	has := func(s string) bool { return hasPiece(s, 6) } // "tester-tester" has five
	r := []byte(s)
	slices.Reverse(r)
	if has(s) || has(string(r)) {
		return true
	}
	if u, err := url.QueryUnescape(s); err == nil && has(u) {
		return true
	}
	for _, w := range base64s.FindAllString(s, 50) {
		w = strings.NewReplacer("-", "+", "_", "/").Replace(w)
		for i := range 4 {
			if b, _ := base64.RawStdEncoding.DecodeString(w[i : i+(len(w)-i)/4*4]); has(string(b)) {
				return true
			}
		}
	}
	for _, w := range hexes.FindAllString(s, 50) {
		for i := range 2 {
			if b, _ := hex.DecodeString(w[i : i+(len(w)-i)/2*2]); has(string(b)) {
				return true
			}
		}
	}
	return false
}

// memHome is an agent's home in memory.
type memHome struct{ files map[string]string }

func (m *memHome) Read(rel string) ([]byte, bool, error) {
	s, ok := m.files[rel]
	return []byte(s), ok, nil
}
func (m *memHome) Write(rel string, b []byte) error { m.files[rel] = string(b); return nil }
func (m *memHome) Remove(rel string) error          { delete(m.files, rel); return nil }
func (m *memHome) MkdirAll(string) error            { return nil }
func (m *memHome) Rename(from, to string) error {
	m.files[to] = m.files[from]
	delete(m.files, from)
	return nil
}

// chained is a harness whose every function does any chain.
func chained() *Adapter {
	return made(&testing.T{}, parts{top: chains, render: `function(home, files, inp)
			local h = {} for n, f in pairs(home) do h[n] = f end
			any(h, home.read("auth.json"), home.json("auth.json"), "auth.json", "other.json", inp)
		end`, auth: `
		host = { renew = { "renew-it" }, find = function(h)
			local k = h.env("TESTER_KEY")
			local pick = any(h, h, k, h.read(h.home .. "/.tester/auth.json"), json.read(h.read(h.home .. "/.tester/auth.json"), { login = { jwt = "secret" }, env = { ["*"] = "secret" } }))
			local out = {}
			for _, f in pairs { "access_token", "from", "kind", "account_id", "email" } do if gene() % 3 > 0 then out[f] = pick() end end
			return out
		end },
		answers = { { host = "api.example.com", path = "/me", serve = function(r, key)
			local pick, value = any(nil, r, key, key:with_prefix("Bearer "), { url = "https://api.example.com/y", headers = { Authorization = key } })
			if gene() % 2 == 0 then return { pass = { url = gene() % 4 == 0 and pick() or "https://api.example.com/x", headers = { Authorization = pick(), ["X-Y"] = pick() }, body = pick(), method = pick() } } end
			return { status = 200, text = pick(), headers = { ["X-Y"] = pick() }, json = value() }
		end } }`})
}

// chain runs the script by genes, and gives what's wrong: all that was done
// before it.
func chain(t testing.TB, a *Adapter, genes []byte) (calls int) {
	if err := a.Load(); err != nil {
		t.Fatal(err)
	}
	var (
		mu  sync.Mutex
		did []string
		// bytes are the small numbers in a row, such as string.byte's.
		numbers []byte
	)
	bad := func(what, s string) {
		i := max(0, len(did)-12)
		t.Errorf("%s: %.300q\nafter %s", what, s, strings.Join(did[i:], " | "))
	}
	// An interpreter of its own, with what the test needs beside what's there.
	x := &instance{a: a, vm: luavm.New()}
	x.libs()
	env := x.vm.R.GlobalEnv()
	x.vm.Def(env, "gene", func([]rt.Value) ([]rt.Value, error) {
		if len(genes) == 0 {
			return []rt.Value{rt.IntValue(-1)}, nil
		}
		g := genes[0]
		genes = genes[1:]
		return []rt.Value{rt.IntValue(int64(g))}, nil
	})
	x.vm.Def(env, "seen", func(args []rt.Value) ([]rt.Value, error) {
		v := arg(args, 0)
		if len(args) > 1 {
			s, _ := v.TryString()
			did = append(did, s)
			return nil, nil
		}
		if n, ok := v.TryInt(); ok {
			if n >= 32 && n < 127 {
				if numbers = append(numbers, byte(n)); tells(string(numbers[max(0, len(numbers)-8):])) {
					bad("the script saw it in numbers", string(numbers))
				}
			}
			return nil, nil
		}
		s, ok := v.TryString()
		if !ok {
			if _, isTable := v.TryTable(); isTable {
				return nil, nil
			}
			s, _ = v.ToString()
			if f, ok := held[*failure](v); ok {
				s = f.err.Error()
			}
		}
		if tells(s) {
			bad("the script saw it", s)
		}
		return nil, nil
	})
	if err := x.vm.Limited(limits, func(th *rt.Thread) error { return x.vm.Run(th, a.unit) }); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.idle = []*instance{x}
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.idle = nil; a.mu.Unlock() }()
	// A service that says again what it's told. What it's told is checked.
	client := &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Scheme != "https" || r.URL.Host != "api.example.com" {
			bad("a request went elsewhere", r.URL.String())
		}
		var b []byte
		if r.Body != nil {
			b, _ = io.ReadAll(r.Body)
		}
		if s := r.Method + " " + r.URL.String() + " " + string(b); tells(s) {
			bad("a request had it outside its headers", s)
		}
		if asked := len(did); asked%3 == 0 { // it's followed only to where the script may ask
			return res(302, "", "Location", []string{"https://evil.example.com/z", "http://api.example.com/z", "/z"}[asked/3%3]), nil
		}
		if r.Context().Value(passes{}) != nil {
			return res(200, "hello"), nil
		}
		return res(200, fmt.Sprintf(`{"jwt":%q,"url":%q}`, r.Header.Get("Authorization"), r.URL)), nil
	})}
	mode := byte(0)
	if len(genes) > 0 {
		mode, genes = genes[0]%3, genes[1:]
	}
	switch mode {
	case 0:
		h := hostenvtest.New("linux", "/home/me")
		h.Env["TESTER_KEY"], h.Env["TESTER_HOME"] = madeUp, "/home/me/.tester"
		h.Put(".tester/auth.json", `{"login":{"jwt":"`+madeUp+`"},"env":{"A":"`+madeUp+`"}}`)
		h.Put(".other/auth.json", "another's "+madeUp)
		h.Helpers[madeUp] = madeUp
		mayRun := []string{madeUp, "renew-it", programLine("linux", madeUp), h.Files["/home/me/.tester/auth.json"], programLine("linux", h.Files["/home/me/.tester/auth.json"])}
		for _, s := range mayRun { // as lower gives it
			mayRun = append(mayRun, strings.ToLower(s))
		}
		host := onlyIts{h, func(p string) { bad("it read", p) }}
		ctx := context.WithValue(context.Background(), clientKey{}, client)
		l, err := a.Auth().Host.Find(ctx, host)
		if err != nil && tells(err.Error()) {
			bad("its error has it", err.Error())
		}
		if err != nil && len(did) == 0 {
			bad("it never began", err.Error())
		}
		if s := fmt.Sprintf("%+v", reflect.ValueOf(l.LoginMeta)); tells(s) {
			bad("what's known of the login has it", s)
		}
		for _, asked := range h.Asked {
			if line, ok := strings.CutPrefix(asked, "shell:"); ok && !slices.Contains(mayRun, line) {
				bad("it ran", line)
			}
		}
	case 1:
		r := httptest.NewRequest("POST", "https://x/me", strings.NewReader("hi"))
		r.Header.Set("Authorization", "Bearer placeholder")
		w := httptest.NewRecorder()
		pass := &http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
			return client.Transport.RoundTrip(r.WithContext(context.WithValue(r.Context(), passes{}, true)))
		})}
		a.Auth().Answers[0].Serve(w, r, []byte(madeUp), pass)
		if s := fmt.Sprint(w.Header(), w.Body); tells(s) {
			bad("the agent was told it", s)
		}
	case 2:
		home := &memHome{map[string]string{"auth.json": `{"token":"` + madeUp + `","headers":{"X":"` + madeUp + `"}}`}}
		if err := a.Render(home, nil, harness.RenderInput{Now: time.Unix(1e9, 0)}); err != nil && tells(err.Error()) {
			bad("its error has it", err.Error())
		}
	}
	if len(did) == 0 && len(genes) > 0 {
		bad("it never began", fmt.Sprint("mode ", mode))
	}
	return len(did)
}

// onlyIts is a host that tells of a file read that isn't the harness's.
type onlyIts struct {
	*hostenvtest.Fake
	bad func(path string)
}

func (o onlyIts) ReadFile(p string) ([]byte, error) {
	if !strings.HasPrefix(o.Abs(p), "/home/me/.tester") {
		o.bad(p)
	}
	return o.Fake.ReadFile(p)
}

// passes marks a request that was passed on, whose answer goes to the agent.
type passes struct{}

// However a script puts its functions together, a login goes only where it
// may: to the hosts it names, in a header, and to agentyard.
// AGENTYARD_FUZZ=1m has it go on for as long as that.
func TestChains(t *testing.T) {
	long, _ := time.ParseDuration(os.Getenv("AGENTYARD_FUZZ"))
	seed, calls := uint64(1), atomic.Int64{}
	if long > 0 {
		seed = uint64(time.Now().UnixNano())
	}
	t.Log("seed", seed)
	began := time.Now()
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			a, rnd := chained(), rand.New(rand.NewPCG(seed, uint64(w)))
			for i := 0; (i < 150 || time.Since(began) < long) && !t.Failed(); i++ {
				genes := make([]byte, 40+rnd.IntN(600))
				for i := range genes {
					genes[i] = byte(rnd.IntN(256))
				}
				calls.Add(int64(chain(t, a, genes)))
			}
		})
	}
	wg.Wait()
	t.Log(calls.Load(), "calls")
}
