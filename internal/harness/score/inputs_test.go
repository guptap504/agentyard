package score

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/hostenvtest"
)

// inputs are what one harness's functions are given.
type inputs struct {
	g    harness.Adapter
	f    fixture
	r    *rand.Rand
	n    int
	home string
	// states are folders made from fixture.states.
	states []string
	memo   map[string][]one
	t      *testing.T
}

// fixture is what differs by harness: what it writes and reads.
type fixture struct {
	versions []string
	pages    []map[string]string // for Info.Newest, by address ("!…": an error)
	models   []string            // what it prints of its models
	names    []string            // of models, for agents
	metas    []harness.LoginMeta
	states   []map[string]string // files of a state dir ("…/": a folder)
	hosts    []host              // the user's own account
	logins   []string            // for Parse
	paths    []map[string]string // folders with a login's file or store; its name is Auth.Host.File's base
	accounts []string
	payload  map[string][]any // what a hook's input has
	events   []string
	titles   []string
	screens  []string
	lines    []string
	env      []map[string]string // a hook's
	homes    map[string][]string // what a file of its home may have
	mcp      []string            // a project's file of servers
	urls     []string
	hook     [2]string // one that's common
	// more are the inputs of functions that only some harnesses have.
	more map[string]func(inputs) []one
}

type host struct {
	env, files, secrets, helpers map[string]string
}

var junk = []string{"", " \n", "null", "{}", "[]", "true", "12", `"x"`, "{", `{"a":`, `{"a":1}{"b":2}`, "\xff\xfe{}", `{"a":"\ud800"}`, "// a comment\n{\"a\":1}", "\x00"}

const long = "AKfycbx0123456789abcdefghijklmnopqrstuvwxyzABCDEFGH"

func inputsOf(t *testing.T, g harness.Adapter) inputs {
	in := inputs{g: g, f: fixtures[g.Info().Name](), r: rand.New(rand.NewPCG(1, 2)), n: setting("SCORE_N", 400), home: t.TempDir(), memo: map[string][]one{}, t: t}
	in.states = []string{filepath.Join(in.home, "none"), ""}
	for i, files := range in.f.states {
		dir := filepath.Join(in.home, fmt.Sprintf("state-%d", i))
		write(t, dir, files)
		in.states = append(in.states, dir)
	}
	return in
}

func write(t *testing.T, dir string, files map[string]string) {
	os.MkdirAll(dir, 0o700)
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			os.MkdirAll(p, 0o700)
			continue
		}
		os.MkdirAll(filepath.Dir(p), 0o700)
		if to, ok := strings.CutPrefix(content, "->"); ok {
			os.Symlink(to, p)
			continue
		}
		if sql, ok := strings.CutPrefix(content, "sql:"); ok {
			database(t, p, sql)
			continue
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func (in inputs) hook() (string, json.RawMessage) { return in.f.hook[0], json.RawMessage(in.f.hook[1]) }

func pick[T any](r *rand.Rand, of []T) T { return of[r.IntN(len(of))] }

func bit(r *rand.Rand) bool { return r.IntN(2) == 0 }

func texts(of ...string) []one {
	var out []one
	for _, s := range of {
		out = append(out, given(name(s), s))
	}
	return out
}

func name(s string) string {
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return fmt.Sprintf("%q", s)
}

var (
	systems = []string{"darwin", "linux", "windows"}
	modes   = []string{"", harness.PermDefault, harness.PermAllow, harness.PermSkip, "odd"}
	isos    = []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone}
	odd     = []string{"", " ", "a b", "é—✓", "\xff\xfe", "%s %d %", "a\nb\r\n", `"quoted" 'and' \back`, "$HOME `id`", strings.Repeat("x", 5000), "__index", "nil", "{}", "[1]", long}
)

// of are the inputs of the function at path, made once.
func (in inputs) of(path string) []one {
	if c, ok := in.memo[path]; ok {
		return c
	}
	c := in.make(path)
	in.memo[path] = c
	return c
}

func (in inputs) make(path string) []one {
	f, r := in.f, in.r
	ctx := context.Background()
	var out []one
	add := func(o ...one) { out = append(out, o...) }
	if more := f.more[path]; more != nil {
		return more(in)
	}
	switch path {
	case "Info.Newest":
		pages := f.pages
		for _, j := range junk { // the same of every page
			pages = append(pages, map[string]string{"*": j})
		}
		pages = append(pages, map[string]string{"*": "!no network"})
		for i, p := range pages {
			get := harness.Fetch(func(_ context.Context, url string) ([]byte, error) {
				b, ok := p[url]
				if !ok {
					b, ok = p["*"]
				}
				if !ok {
					return nil, fmt.Errorf("GET %s: 404 Not Found", url)
				}
				if e, bad := strings.CutPrefix(b, "!"); bad {
					return nil, errors.New(e)
				}
				return []byte(b), nil
			})
			add(given(fmt.Sprintf("pages %d %.80q", i, fmt.Sprint(p)), ctx, get))
		}
	case "Info.ListModels.Parse":
		add(given("nil", []byte(nil)))
		for _, s := range slices.Concat(f.models, junk, odd) {
			add(given(name(s), []byte(s)))
		}
	case "Info.Check.Seed":
		add(texts(slices.Concat([]string{"/work/a", `C:\Users\me\a`}, odd)...)...)
	case "Install":
		for _, v := range slices.Concat(in.versions(), []string{"", "9.9.9", "1.0; rm -rf /", "x'y\"z"}) {
			for _, arch := range []string{"arm64", ""} {
				add(given(v+" "+arch, harness.InstallInput{Version: v, Arch: arch}))
			}
		}
	case "Install().Layer.Known":
		add(texts(slices.Concat(in.versions(), []string{"", "9.9.9", "latest", "1.0; rm"})...)...)
	case "Install().Layer.Fill":
		for _, v := range slices.Concat(in.versions(), []string{"", "9.9.9", "1.0; rm"}) {
			for _, arch := range []string{"amd64", "arm64", "riscv64", ""} {
				add(given(v+" "+arch, v, arch))
			}
		}
	case "Install().Host.Package":
		for _, os := range []string{"darwin", "linux", "windows", "freebsd"} {
			for _, arch := range []string{"amd64", "arm64", "386"} {
				add(given(os+"/"+arch, os+"/"+arch))
			}
		}
		add(given("none", ""), given("musl", "linux/amd64/musl"))
	case "Configure":
		for i, c := range in.configs() {
			add(given(fmt.Sprintf("%d: %s", i, tell(c)), c))
		}
	case "Configure().Launch.Reopen":
		ids := []string{"", "0b5e2a8e-3f0a-4a8f-9f43-7b1c6b2d9a10", "ses_4b2f9c1d7ffeXyZ", "x; rm -rf /", "-p", "a b", "../../x", "0B5E2A8E-3F0A-4A8F-9F43-7B1C6B2D9A10", "7c5dcf5d", strings.Repeat("a", 300), "0b5e2a8e-3f0a-4a8f-9f43-7b1c6b2d9a10\n"}
		for _, s := range ids {
			for _, m := range ids {
				c := harness.Conversation{Session: s, Moved: m}
				add(given(fmt.Sprintf("%+v", c), c))
				if c.Job = pick(r, ids); c.Job != "" {
					add(given(fmt.Sprintf("%+v", c), c))
				}
			}
		}
	case "Render":
		add(in.renders(false)...)
	case "Auth.Host.Relogin":
		add(in.renders(true)...)
	case "HasConversation":
		for i, s := range in.states {
			for _, w := range []string{"", "/workspace", "/work/a", "/work/a_b.c d", `C:\Users\me\a`, "/home/agent", "/é"} {
				add(given(fmt.Sprintf("state %d %s", i-2, w), s, w))
			}
		}
	case "Auth.Pick":
		for i, s := range in.states {
			for range 12 {
				a := in.auth()
				add(given(fmt.Sprintf("state %d %s", i-2, tell(a)), a, s))
			}
		}
	case "Auth.Endpoint":
		add(texts(slices.Concat(f.urls, odd, []string{"https://api.example.com", "https://api.example.com/", "http://api.example.com", "https://user:pw@api.example.com", "https://api.example.com/v1?x=1#y", "https://", "api.example.com", "https://api.example.com:8443", "https://EXAMPLE.com", "https://10.0.0.1", "https://[::1]/", "://x", "https://a b"})...)...)
	case "Auth.Host.Parse":
		add(given("nil", []byte(nil)))
		for _, s := range slices.Concat(f.logins, junk, odd) {
			add(given(name(s), []byte(s)))
		}
		for range in.n {
			s := in.broken(pick(r, f.logins))
			add(given(name(s), []byte(s)))
		}
	case "Auth.Host.ParseDev", "Auth.Host.ReadPath", "Auth.Host.Accounts", "Auth.Host.ReadAccount":
		for i, files := range f.paths {
			dir := filepath.Join(in.home, "logins", fmt.Sprint(i))
			write(in.t, dir, files)
			for _, n := range slices.Sorted(maps.Keys(files)) {
				p := filepath.Join(dir, filepath.FromSlash(n))
				if path != "Auth.Host.ReadAccount" {
					add(given(fmt.Sprintf("%d %s", i, n), p))
					continue
				}
				for _, a := range slices.Concat(f.accounts, []string{"", "no such", "a'b"}) {
					add(given(fmt.Sprintf("%d %s %q", i, n, a), p, a))
				}
			}
		}
		if p := filepath.Join(in.home, "nowhere"); path == "Auth.Host.ReadAccount" {
			add(given("missing", p, "x"))
		} else {
			add(given("missing", p))
		}
	case "Auth.Host.Describe":
		for _, m := range in.metas() {
			add(given(tell(m), m))
		}
	case "Auth.Host.Find", "Auth.Host.SignIn":
		for _, h := range in.hosts() {
			add(one{name: h.String(), args: func() ([]any, func() any) {
				fake := h.fake()
				args := []any{ctx, harness.HostEnv(fake)}
				if path == "Auth.Host.SignIn" {
					args = args[1:]
				}
				return args, func() any { return fmt.Sprint(fake.Asked) }
			}})
		}
	case "Auth.Host.InAgent":
		for _, iso := range append(isos, "") {
			for _, os := range append(systems, "") {
				add(given(iso+" "+os, iso, os))
			}
		}
	case "Auth.Host.InApart":
		add(texts(append(systems, "")...)...)
	case "Auth.Host.Outside":
		for i, s := range append(in.states, "/state/a b'c") {
			for _, os := range append(systems, "") {
				add(given(fmt.Sprintf("state %d %s", i-2, os), s, os))
			}
		}
	case "Auth.Host.Own":
		for i, s := range in.states {
			add(given(fmt.Sprintf("state %d", i-2), s))
		}
	case "Auth.Host.Refused", "Status.StillOpen":
		add(texts(slices.Concat(f.screens, odd)...)...)
	case "Events.Translate":
		add(in.hooks()...)
	case "Events.Detached":
		for _, e := range append(f.env, map[string]string{}) {
			add(given(fmt.Sprint(e), func(k string) string { return e[k] }))
		}
	case "Events.Reply":
		for _, e := range in.events() {
			for _, b := range []string{"", "a brief", " \n", `<b> & "x"` + "\n é \xff"} {
				for _, i := range []string{"", "do this", "\t"} {
					add(given(fmt.Sprintf("%s %q %q", e, b, i), e, b, i))
				}
			}
		}
	case "Events.Command":
		for _, exe := range []string{"agentyard", "'/a b/agentyard'", `"C:\x y\agentyard.exe"`, ""} {
			for _, e := range in.events() {
				add(given(exe+" "+e, exe, e))
			}
		}
	case "Status.Title":
		add(texts(slices.Concat(f.titles, odd)...)...)
	case "Status.Aside":
		add(texts(slices.Concat(f.lines, odd)...)...)
	case "Context.Brief":
		add(texts(append([]string{brief, brief + brief, "a2a_reply a2a_replyx xa2a_reply (a2a_send_task) a2a_cancel_task"}, odd...)...)...)
	case "Context.OwnSandbox":
		add(texts(modes...)...)
	case "Context.ToolName":
		add(texts(append([]string{"a2a_reply", "agentyard_stop"}, odd...)...)...)
	case "Context.Tools":
		for _, n := range []string{"a2a_send_task", "a2a_get_task", "a2a_reply", "a2a_cancel_task", "a2a_list_peers", "a2a_check_inbox", "other", ""} {
			for _, d := range append([]string{sendTask, getTask, getTask + sendTask}, odd...) {
				for _, s := range []string{"", `{"type":"object","properties":{"task_id":{"description":"The task's id. Never Claude Code's background task id. Claude Code"}}}`} {
					add(given(n+" "+name(d), n, d, []byte(s)))
				}
				add(given(n+" nil "+name(d), n, d, []byte(nil)))
			}
		}
	case "Context.ProjectMCP[].Parse":
		add(given("nil", []byte(nil)))
		for _, s := range slices.Concat(f.mcp, junk, servers) {
			add(given(name(s), []byte(s)))
		}
		for range in.n {
			s := in.broken(pick(r, slices.Concat(f.mcp, servers)))
			add(given(name(s), []byte(s)))
		}
	}
	return out
}

// tell is a value as JSON, as far as it has it.
func tell(v any) string {
	switch v := v.(type) {
	case harness.Input:
		a := tell(v.Auth)
		v.Auth = harness.AuthInput{}
		s := fmt.Sprintf("%+v", v)
		return fmt.Sprintf("%.900s auth %s", s, a)
	case harness.AuthInput:
		s := fmt.Sprintf("mode=%q default=%v forward=%v key=%q own=%v endpoint=%q", v.Mode, v.Default, v.Forward, v.APIKey, v.OwnLogin, v.Endpoint)
		if v.HostLogin != nil {
			s += fmt.Sprintf(" host=%v", v.HostLogin())
		}
		if v.HostMeta != nil {
			m, ok := v.HostMeta()
			s += fmt.Sprintf(" meta=%+v %v", m, ok)
		}
		if v.HostLogins != nil {
			m, err := v.HostLogins()
			s += fmt.Sprintf(" logins=%+v %v", m, err)
		}
		return s
	}
	return fmt.Sprintf("%+v", v)
}

func (in inputs) versions() []string {
	return append(slices.Sorted(maps.Keys(in.g.Info().Artifacts)), in.f.versions...)
}

func (in inputs) events() []string {
	return slices.Concat(in.g.Events().Hooks, in.f.events, []string{"", "Nothing", "a b"})
}

func (in inputs) metas() []harness.LoginMeta {
	return append([]harness.LoginMeta{
		{}, {Kind: harness.KindAPIKey}, {Kind: harness.KindBearer}, {Via: "other-mac"}, {Via: "other-mac", Kind: harness.KindAPIKey},
		{Kind: "odd", AuthMethod: "x"}, {ExpiresAt: 1797595200000, RefreshTokenExpiresAt: 1799595200000, Scopes: []string{"a", "b"}, SubscriptionType: "max", RateLimitTier: "t", AuthMethod: "consumer", TokenType: "Bearer", Email: "me@example.com"},
	}, in.f.metas...)
}

func (in inputs) auth() harness.AuthInput {
	r := in.r
	a := harness.AuthInput{Mode: pick(r, []string{harness.AuthReuse, harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin, ""}), Default: bit(r), Forward: r.IntN(5) == 0, OwnLogin: r.IntN(3) == 0,
		APIKey: pick(r, []string{"", "keychain:my-key", "env:K"}), Endpoint: pick(r, append([]string{"", "", ""}, in.f.urls...))}
	switch r.IntN(4) {
	case 0:
		a.HostLogin = func() bool { return true }
	case 1:
		a.HostLogin = func() bool { return false }
	}
	if r.IntN(3) > 0 {
		m, ok := pick(r, in.metas()), r.IntN(6) > 0
		a.HostMeta = func() (harness.LoginMeta, bool) { return m, ok }
	}
	if r.IntN(3) > 0 {
		var l []harness.LoginMeta
		for range r.IntN(5) {
			l = append(l, pick(r, in.metas()))
		}
		var err error
		if r.IntN(8) == 0 {
			err = errors.New("the database is locked")
		}
		a.HostLogins = func() ([]harness.LoginMeta, error) { return l, err }
	}
	return a
}

// configs are a start of each kind, and a sample of their combinations.
func (in inputs) configs() []harness.Input {
	r, info := in.r, in.g.Info()
	mcps := [][]harness.MCPServer{
		nil, {}, {{Name: "linear", URL: "https://mcp.linear.app/mcp"}},
		{{Name: "fs", Command: []string{"mcp-fs", "/workspace"}, Env: map[string]string{"A": "b", "API_KEY": "sk-made-up-0123456789abcdef"}}},
		{{Name: "a.b c", Command: []string{"npx"}}, {Name: "z", URL: "https://x.example.com/mcp?key=" + long, Env: map[string]string{}}, {Name: "q\"r", Command: []string{"sh", "-c", "echo \"$A\" 'b' <&>"}, Env: map[string]string{"é": "✓", "T": "{env:T}"}}},
		{{Name: "agentyard", URL: "https://else.example.com"}},
	}
	one := func(iso string) harness.Input {
		i := harness.Input{
			Name: pick(r, []string{"a", "my-app", "x.y_z"}), Address: pick(r, []string{"a", "a/w1", ""}), Home: pick(r, []string{in.home, "/home/me/.agentyard"}),
			StateDir: pick(r, in.states), GuestState: "/state", Workdir: pick(r, []string{"/workspace", "/home/agent", "/work/a b"}),
			Project: pick(r, []string{"/work/a", "/work/é \"b\""}), UserHome: pick(r, []string{"/home/me", "/Users/me"}), Isolation: iso,
			Sandbox: map[string]string{harness.IsolationVM: "a microVM", harness.IsolationGVisor: "a gVisor sandbox", harness.IsolationContainer: "a dev container"}[iso],
			OS:      pick(r, systems), Version: pick(r, append(in.versions(), info.Version, info.Version, "")), Model: pick(r, slices.Concat([]string{"", "", "m", "weird model"}, in.f.names)),
			Permissions: harness.Permissions{Mode: pick(r, modes), Allow: pick(r, [][]string{nil, {}, {"Bash(go test:*)", "Read"}, {"x\"y", "mcp__a__b"}})},
			Session:     pick(r, []string{"resume", "fresh", ""}), Instructions: pick(r, []string{"", "", "Be brief.\nUse \"make\".", "é\xff\n\n"}),
			Agentyard:       pick(r, []harness.MCPServer{{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, {Name: "agentyard", Command: []string{"/a b/agentyard"}}, {Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}, Env: map[string]string{"AGENTYARD_HOME": "/h", "AGENTYARD_TOKEN": "t"}}}),
			MCP:             pick(r, mcps),
			HookExe:         pick(r, []string{"agentyard", "'/a b/agentyard'", "/opt/agentyard/bin/agentyard"}),
			HostBinary:      pick(r, []string{"", "/h/runtime/bin/" + info.Binary}),
			HasConversation: bit(r), Auth: in.auth(),
		}
		if iso == harness.IsolationNone {
			i.GuestState, i.Workdir = i.StateDir, i.Project
			i.Apart = r.IntN(3) == 0
			i.ToolsHome = pick(r, []string{i.UserHome, "/h/tools"})
		} else if bit(r) {
			i.UnopenedProxy = "http://u:p@10.0.2.2:4000"
		}
		if r.IntN(12) == 0 { // as agentyard runs on Windows
			i.Project, i.UserHome, i.HookExe = `C:\Users\me\work`, `C:\Users\me`, `"C:\x y\agentyard.exe"`
		}
		return i
	}
	var out []harness.Input
	for _, iso := range isos {
		for _, mode := range []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin, ""} {
			out = append(out, harness.Input{Name: "a", Home: "/h", StateDir: in.states[0], GuestState: "/state", Workdir: "/workspace", Project: "/work/a", UserHome: "/home/me", ToolsHome: "/home/me",
				Isolation: iso, Sandbox: "a sandbox", OS: "linux", Version: info.Version, Session: "resume", Permissions: harness.Permissions{Mode: harness.PermSkip},
				Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, HookExe: "agentyard", Auth: harness.AuthInput{Mode: mode, Default: mode == "", APIKey: "keychain:k"}})
		}
	}
	for range 3 * in.n {
		out = append(out, one(pick(r, isos)))
	}
	return out
}

// renders are renders of planned files into homes that hold all sorts.
func (in inputs) renders(relogin bool) []one {
	r := in.r
	var out []one
	configs := in.configs()
	for i := range 2 * in.n {
		c := configs[i%len(configs)]
		cfg, err := func() (c2 harness.Config, err error) {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("%v", p)
				}
			}()
			return in.g.Configure(c)
		}()
		if err != nil {
			continue
		}
		files := slices.Clone(cfg.Files)
		if len(files) > 0 {
			switch n := r.IntN(len(files)); r.IntN(10) {
			case 0:
				files = slices.Delete(files, n, n+1)
			case 1:
				files[n].Content = pick(r, junk)
			case 2:
				files[n].Content = in.broken(files[n].Content)
			}
		}
		home := map[string]string{}
		for _, rel := range slices.Sorted(maps.Keys(in.f.homes)) {
			if bit(r) {
				home[rel] = pick(r, slices.Concat(in.f.homes[rel], in.f.homes[rel], junk))
				if r.IntN(4) == 0 {
					home[rel] = in.broken(home[rel])
				}
			}
		}
		fault := ""
		if r.IntN(6) == 0 {
			rels := slices.Sorted(maps.Keys(in.f.homes))
			for _, f := range files {
				rels = append(rels, f.Rel)
			}
			if len(rels) > 0 {
				fault = pick(r, []string{"read", "write", "remove", "rename", "mkdir"}) + " " + pick(r, rels)
			}
		}
		meta := pick(r, in.metas())
		ri := harness.RenderInput{AuthMode: cfg.AuthMode, Credentials: len(cfg.Credentials), Workdir: c.Workdir, Now: time.Date(2026, 12, 18, 10, 0, 0, 123456789, time.UTC)}
		if r.IntN(10) == 0 {
			ri.AuthMode, ri.Credentials = pick(r, []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin, harness.AuthHost, ""}), r.IntN(3)
		}
		ph := pick(r, []string{"SMOL_PLACEHOLDER_A_0123456789ABCDEF0123456789ABCDEF", "ya29.smph0123456789abcdef", "sk-ant-oat01-smph0123456789abcdef", "sk-smph01", "!", ""})
		ri.Placeholder = func() (string, error) {
			if ph == "!" {
				return "", errors.New("the VM doesn't answer")
			}
			return ph, nil
		}
		badLogin := r.IntN(10) == 0
		ri.Login = func() (harness.LoginMeta, error) {
			if badLogin {
				return harness.LoginMeta{}, fmt.Errorf("the login's fields: %w", fs.ErrNotExist)
			}
			return meta, nil
		}
		var logins []harness.ReusedLogin
		for _, cr := range cfg.Credentials {
			if r.IntN(8) > 0 {
				m := pick(r, in.metas())
				if bit(r) {
					m.AuthMethod = cr.Account
				}
				logins = append(logins, harness.ReusedLogin{Account: cr.Account, Placeholder: "smph" + cr.Account + "0123456789", Meta: m})
			}
		}
		if r.IntN(4) == 0 {
			logins = append(logins, harness.ReusedLogin{Account: pick(r, append(in.f.accounts, "x")), Placeholder: ph, Meta: meta})
		}
		badLogins := r.IntN(12) == 0
		ri.Logins = func() ([]harness.ReusedLogin, error) {
			if badLogins {
				return nil, errors.New("no logins now")
			}
			return slices.Clone(logins), nil
		}
		out = append(out, one{name: fmt.Sprintf("%d: auth=%s creds=%d ph=%q meta=%+v logins=%+v fault=%q home=%.600q input=%s", i, ri.AuthMode, ri.Credentials, ph, meta, logins, fault, fmt.Sprint(home), tell(c)), args: func() ([]any, func() any) {
			d := &memDir{files: maps.Clone(home), fault: fault}
			after := func() any { return d.String() }
			if relogin {
				return []any{harness.Dir(d), ri}, after
			}
			return []any{harness.Dir(d), slices.Clone(files), ri}, after
		}})
	}
	return out
}

// memDir is a config home in memory.
type memDir struct {
	files map[string]string
	dirs  []string
	fault string // what fails: "write <rel>"
}

func (d *memDir) fails(op, rel string) error {
	if d.fault == op+" "+rel {
		return fmt.Errorf("%s %s: no space left on device", op, rel)
	}
	return nil
}

func (d *memDir) String() string {
	slices.Sort(d.dirs)
	s := fmt.Sprintf("folders %q\n", slices.Compact(d.dirs))
	for _, k := range slices.Sorted(maps.Keys(d.files)) {
		s += "--- " + k + "\n" + d.files[k] + "\n"
	}
	return s
}

func (d *memDir) Read(rel string) ([]byte, bool, error) {
	if err := d.fails("read", rel); err != nil {
		return nil, false, err
	}
	s, ok := d.files[rel]
	if !ok {
		return nil, false, nil
	}
	return []byte(s), true, nil
}

func (d *memDir) Write(rel string, b []byte) error {
	if err := d.fails("write", rel); err != nil {
		return err
	}
	d.files[rel] = string(b)
	return nil
}

func (d *memDir) Remove(rel string) error {
	if err := d.fails("remove", rel); err != nil {
		return err
	}
	delete(d.files, rel)
	return nil
}

func (d *memDir) Rename(from, to string) error {
	if err := d.fails("rename", from); err != nil {
		return err
	}
	s, ok := d.files[from]
	if !ok {
		return fmt.Errorf("rename %s: %w", from, fs.ErrNotExist)
	}
	delete(d.files, from)
	d.files[to] = s
	return nil
}

func (d *memDir) MkdirAll(rel string) error {
	if err := d.fails("mkdir", rel); err != nil {
		return err
	}
	d.dirs = append(d.dirs, rel)
	return nil
}

// ---- the user's account

type account struct {
	os string
	h  host
}

func (a account) String() string {
	return fmt.Sprintf("%s env=%q files=%.700q secrets=%.300q", a.os, a.h.env, fmt.Sprint(a.h.files), fmt.Sprint(a.h.secrets))
}

func (a account) fake() *hostenvtest.Fake {
	home := "/home/me"
	if a.os == "windows" {
		home = `C:\Users\me`
	}
	f := hostenvtest.New(a.os, home)
	maps.Copy(f.Env, a.h.env)
	for k, v := range a.h.files {
		f.Put(k, v)
	}
	for k, v := range a.h.secrets {
		if kind, rest, _ := strings.Cut(k, ":"); kind == map[string]string{"darwin": "keychain", "windows": "wincred", "linux": "secret-service"}[a.os] {
			f.Secrets[kind+":"+rest] = v
		}
	}
	maps.Copy(f.Helpers, a.h.helpers)
	return f
}

// hosts are the fixture's, each on every system, and mixes of them with
// something broken in some.
func (in inputs) hosts() []account {
	r := in.r
	var out []account
	for _, h := range append(in.f.hosts, host{}) {
		for _, os := range systems {
			out = append(out, account{os, h})
		}
	}
	mix := func(of func(host) map[string]string) map[string]string {
		m := map[string]string{}
		for range r.IntN(5) {
			from := of(pick(r, in.f.hosts))
			if len(from) == 0 {
				continue
			}
			k := pick(r, slices.Sorted(maps.Keys(from)))
			m[k] = from[k]
			switch r.IntN(12) {
			case 0:
				m[k] = pick(r, junk)
			case 1:
				m[k] = in.broken(from[k])
			}
		}
		return m
	}
	for range 2 * in.n {
		out = append(out, account{pick(r, systems), host{
			env: mix(func(h host) map[string]string { return h.env }), files: mix(func(h host) map[string]string { return h.files }),
			secrets: mix(func(h host) map[string]string { return h.secrets }), helpers: pick(r, in.f.hosts).helpers}})
	}
	return out
}

// ---- hooks

var anything = []any{nil, true, false, 0, 1, -1, 1.5, 1e30, "", "x", "é\u2028", []any{}, []any{1, "a"}, map[string]any{}, map[string]any{"id": 1, "name": "n"}, long}

func (in inputs) hooks() []one {
	r := in.r
	var out []one
	add := func(event string, raw json.RawMessage) {
		out = append(out, given(fmt.Sprintf("%s %s", event, name(string(raw))), event, raw))
	}
	events := in.events()
	add("", nil)
	for _, e := range events {
		add(e, nil)
		add(e, json.RawMessage("{}"))
	}
	for _, j := range append(junk, `{"a":"`+strings.Repeat("y", 1<<20)+`"}`) {
		add(pick(r, events), json.RawMessage(j))
		add("", json.RawMessage(j))
	}
	keys := slices.Sorted(maps.Keys(in.f.payload))
	for i := range 6 * in.n {
		m := map[string]any{}
		for _, k := range keys {
			if r.IntN(3) == 0 {
				continue
			}
			v := pick(r, in.f.payload[k])
			if r.IntN(25) == 0 {
				v = pick(r, anything)
			}
			if r.IntN(60) == 0 {
				k = strings.ToUpper(k)
			}
			m[k] = v
		}
		b, _ := json.Marshal(m)
		if r.IntN(40) == 0 {
			b = []byte(in.broken(string(b)))
		}
		e := events[i%len(events)]
		if r.IntN(10) == 0 {
			e = ""
		}
		add(e, b)
	}
	return out
}

// broken is s with one thing wrong: a value of another type, a name in another
// case, a piece cut out.
func (in inputs) broken(s string) string {
	r := in.r
	if len(s) == 0 {
		return "{"
	}
	var v any
	if r.IntN(3) > 0 && json.Unmarshal([]byte(s), &v) == nil {
		v = in.bend(v)
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	i := r.IntN(len(s))
	j := min(len(s), i+1+r.IntN(4))
	return s[:i] + s[j:]
}

func (in inputs) bend(v any) any {
	r := in.r
	switch v := v.(type) {
	case map[string]any:
		if len(v) > 0 && r.IntN(5) > 0 {
			k := pick(r, slices.Sorted(maps.Keys(v)))
			switch r.IntN(6) {
			case 0:
				delete(v, k)
			case 1:
				x := v[k]
				delete(v, k)
				v[strings.ToUpper(k)] = x
			default:
				v[k] = in.bend(v[k])
			}
			return v
		}
	case []any:
		if len(v) > 0 && r.IntN(5) > 0 {
			i := r.IntN(len(v))
			v[i] = in.bend(v[i])
			return v
		}
	}
	return pick(r, anything)
}

var servers = []string{
	`{"mcpServers":{"b":{"command":"npx","args":["-y","x"],"env":{"A":"1","KEY":"sk-made-up-0123456789"}},"a":{"url":"https://a.example.com/mcp"},"c":{"serverUrl":"https://c.example.com"},"d":{}}}`,
	`{"mcpServers":{"b":{"command":"npx","args":"x"},"c":{"command":1,"url":"u"},"e":{"command":"","url":"","serverUrl":"s"}}}`,
	`{"mcpServers":{"x":{"command":"c","args":[1,"a",null],"env":{"A":1,"B":"b"}}}}`, `{"mcpServers":{"x":null}}`, `{"mcpServers":{"x":3}}`, `{"mcpServers":[]}`, `{"mcpServers":{"x":{"command":"c","env":null,"args":null}}}`,
}

const (
	brief = "you are `a`. Delegate with the a2a_send_task tool (peer, message). It waits for the reply by default; the reply carries a summary. Then call a2a_reply(task_id) once. a2a_get_task with no id lists yours, a2a_check_inbox shows bodies, a2a_list_peers, a2a_cancel_task. " +
		"agentyard task ids look like t-N; Claude Code's own background task ids are different and agentyard doesn't know them. It waits for the reply by default; again. mcp__agentyard__a2a_reply"
	sendTask = "Send a task to a peer.\n\nwait=true (the default) waits for the reply. In Claude Code the call moves to the background after two minutes: it's then one of Claude Code's own background tasks.\n\nwait=false returns at once. Never Claude Code's background task id. Use it, or stopping Claude Code's background task for it, as you like."
	getTask  = "Look at a task. Claude Code's own background task ids (like bx1) aren't these. With no task_id, lists your open tasks. Never Claude Code's background task id."
)
