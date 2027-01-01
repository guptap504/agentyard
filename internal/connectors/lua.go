package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/luavm"
)

// What a script may take, each time it runs (luavm.Limits).
const (
	maxSteps    = 100_000_000
	maxMemory   = 128 << 20
	maxTime     = 2 * time.Minute
	maxRequests = 60
	oneRequest  = 40 * time.Second
	maxAnswer   = 10 << 20
	maxOut      = 60_000
	maxErr      = 600
)

// run is a script while it runs once: nothing of it stays.
type run struct {
	ctx      context.Context
	vm       *luavm.VM
	r        *rt.Runtime // vm's
	declared *Connector
	tools    map[string]rt.Value // their run functions

	// For a call: what it may reach.
	c      *Connector
	tool   Tool
	client *http.Client
	auth   func(*http.Request) error // adds the user's sign-in
	secret []string                  // which its text never says
	asked  int
	// For a function of its chat (chatbot.go).
	chat   map[string]rt.Value
	bot    *Bot
	wire   *wire
	failed *ChatError

	tried *Tried // the user tries it: what it does is noted here
}

// caller is what a run calls services with.
type caller struct {
	c      *Connector
	tool   Tool
	client *http.Client
	auth   func(*http.Request) error
	secret []string
	tried  *Tried
}

func newRun(ctx context.Context, by *caller) (*run, error) {
	vm := luavm.New()
	x := &run{ctx: ctx, vm: vm, r: vm.R, tools: map[string]rt.Value{}, chat: map[string]rt.Value{}}
	if by != nil {
		x.c, x.tool, x.client, x.auth, x.secret, x.tried = by.c, by.tool, by.client, by.auth, by.secret, by.tried
	}
	env := x.r.GlobalEnv()
	x.def(env, "print", x.print)
	x.def(env, "connector", x.connector)
	x.def(env, "tool", x.addTool)
	x.def(env, "chat", x.addChat)
	x.def(env, "key", signer(SignKey))
	x.def(env, "oauth", signer(SignOAuth))
	x.def(env, "google", google)
	x.vm.Common()
	web := rt.NewTable()
	for _, m := range []string{"get", "post", "put", "patch", "delete"} {
		x.def(web, m, func(args []rt.Value) ([]rt.Value, error) { return x.http(strings.ToUpper(m), args) })
	}
	x.r.SetEnv(env, "http", rt.TableValue(web))
	x.chatLib(env)
	return x, nil
}

// def gives the script a function of ours.
func (x *run) def(t *rt.Table, name string, fn func([]rt.Value) ([]rt.Value, error)) {
	x.vm.Def(t, name, fn)
}

// limited runs fn within the limits, and says what went wrong in it.
func (x *run) limited(fn func(*rt.Thread) error) error {
	err := x.vm.Limited(luavm.Limits{Steps: maxSteps, Memory: maxMemory, Time: maxTime}, fn)
	if err != nil {
		err = errors.New(clip(x.hide(luavm.Text(err).Error()), maxErr))
	}
	return err
}

func (x *run) load(source string) error {
	return x.limited(func(th *rt.Thread) error {
		u, err := x.vm.Compile("connector", source)
		if err != nil {
			return err
		}
		return x.vm.Run(th, u)
	})
}

// call runs a tool, and gives what the agent gets of it.
func (x *run) call(source string, in map[string]any) (out string, err error) {
	ctx, cancel := context.WithTimeout(x.ctx, maxTime)
	defer cancel()
	client := x.client
	x.ctx, x.client = ctx, nil // nothing to call yet: it declares itself first
	if err := x.load(source); err != nil {
		return "", err
	}
	x.client = client
	fn, ok := x.tools[x.tool.Name]
	if !ok {
		return "", fmt.Errorf("the script has no tool %s", x.tool.Name)
	}
	err = x.limited(func(th *rt.Thread) error {
		v, err := rt.Call1(th, fn, x.toLua(in))
		if err != nil {
			return err
		}
		got, err := toGo(v)
		if err != nil {
			return err
		}
		switch got := got.(type) {
		case nil:
			out = "Done."
		case string:
			out = got
		default:
			var b bytes.Buffer
			e := json.NewEncoder(&b)
			e.SetEscapeHTML(false)
			if err := e.Encode(got); err != nil {
				return err
			}
			out = strings.TrimSpace(b.String())
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return x.answer(out), nil
}

// answer is a text as the agent gets it.
func (x *run) answer(out string) string {
	out = x.hide(strings.ToValidUTF8(out, "�"))
	if len(out) > maxOut {
		out = clip(out, maxOut) + "\n[agentyard cut this: it was longer. Ask for less at once.]"
	}
	return out
}

const hidden = "[hidden]" // in place of a sign-in

var escapeRE = regexp.MustCompile(`%[0-9A-F]{2}`)

// hide takes the user's sign-in out of a text: a service may say it back.
func (x *run) hide(s string) string {
	for _, k := range x.secret {
		if len(k) < 6 {
			continue
		}
		s = strings.ReplaceAll(s, k, hidden)
		// As it is in an address.
		for _, e := range []string{url.PathEscape(k), url.QueryEscape(k)} {
			if e != k {
				s = strings.ReplaceAll(s, e, hidden)
				s = strings.ReplaceAll(s, escapeRE.ReplaceAllStringFunc(e, strings.ToLower), hidden)
			}
		}
	}
	return s
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// ---- what a script declares

func (x *run) connector(args []rt.Value) ([]rt.Value, error) {
	if x.declared != nil {
		return nil, errors.New("a script declares one connector")
	}
	// Before what this one doesn't know is an error.
	need := 1
	if len(args) > 0 {
		if v, err := toGo(args[0]); err == nil {
			m, _ := v.(map[string]any)
			if m["kind"] == "harness" { // internal/harness/luaharness runs those
				return nil, errors.New("this plugin is a coding agent, not a connector: those come with agentyard so far")
			}
			if m["api"] != nil {
				n, err := strconv.Atoi(str(m["api"]))
				if err != nil || n < 1 {
					return nil, errors.New("api is a number, such as 1")
				}
				if need = n; n > API {
					return nil, errNewer
				}
			}
		}
	}
	t, err := fields("connector", args, "api", "name", "title", "about", "hosts", "mcp", "sign_in", "setup", "chat")
	if err != nil {
		return nil, err
	}
	c := &Connector{API: need, Name: str(t["name"]), Title: str(t["title"]), About: str(t["about"]), Setup: str(t["setup"]), MCP: str(t["mcp"]), Chat: str(t["chat"]), Hosts: strs(t["hosts"]), Sign: Sign{Kind: SignNone}}
	for i := range c.Hosts {
		c.Hosts[i] = strings.ToLower(c.Hosts[i])
	}
	if s, ok := t["sign_in"].(map[string]any); ok {
		b, _ := json.Marshal(s)
		if err := json.Unmarshal(b, &c.Sign); err != nil || c.Sign.Kind == "" {
			return nil, errors.New("sign_in is key { … }, oauth { … } or google { … }")
		}
	} else if t["sign_in"] != nil {
		return nil, errors.New("sign_in is key { … }, oauth { … } or google { … }")
	}
	x.declared = c
	return nil, nil
}

func (x *run) addTool(args []rt.Value) ([]rt.Value, error) {
	if x.declared == nil {
		return nil, errors.New("connector { … } comes before the first tool { … }")
	}
	if len(args) == 0 {
		return nil, errors.New("tool { … } takes a table")
	}
	tb, ok := args[0].TryTable()
	if !ok {
		return nil, errors.New("tool { … } takes a table")
	}
	run := tb.Get(rt.StringValue("run"))
	if _, ok := run.TryCallable(); !ok {
		return nil, errors.New("a tool has run = function(input) … end")
	}
	x.r.SetTable(tb, rt.StringValue("run"), rt.NilValue)
	f, err := fields("tool", args, "name", "about", "access", "posts", "input")
	if err != nil {
		return nil, err
	}
	t := Tool{Name: str(f["name"]), About: str(f["about"]), Write: f["access"] != "read", Posts: f["posts"] == true}
	if a := f["access"]; a != nil && a != "read" && a != "write" {
		return nil, fmt.Errorf("tool %s: access is \"read\" or \"write\"", t.Name)
	}
	in, _ := f["input"].([]any)
	if f["input"] != nil && in == nil {
		if m, ok := f["input"].(map[string]any); !ok || len(m) > 0 {
			return nil, fmt.Errorf("tool %s: input is a list: input = { { name = \"query\", about = \"…\" } }", t.Name)
		}
	}
	for _, v := range in {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("tool %s: each input is a table: { name = \"query\", about = \"…\" }", t.Name)
		}
		for _, k := range sortedKeys(m) {
			if !slices.Contains([]string{"name", "type", "about", "optional"}, k) {
				return nil, fmt.Errorf("tool %s: an input has no %q", t.Name, k)
			}
		}
		t.Input = append(t.Input, Input{Name: str(m["name"]), Type: str(m["type"]), About: str(m["about"]), Optional: m["optional"] == true})
	}
	x.declared.Tools = append(x.declared.Tools, t)
	x.tools[t.Name] = run
	return nil, nil
}

// signer is key { … } and oauth { … }.
func signer(kind string) func([]rt.Value) ([]rt.Value, error) {
	return func(args []rt.Value) ([]rt.Value, error) {
		names := []string{"header", "prefix", "path"}
		if kind == SignOAuth {
			names = []string{"authorize", "token", "scopes", "params", "register"}
		}
		m, err := fields(kind, args, names...)
		if err != nil {
			return nil, err
		}
		m["kind"] = kind
		if l, ok := m["scopes"].(map[string]any); ok && len(l) == 0 {
			delete(m, "scopes") // an empty table
		}
		if kind == SignKey && m["header"] == nil && m["path"] == nil {
			m["header"] = "Authorization"
			if m["prefix"] == nil {
				m["prefix"] = "Bearer "
			}
		}
		return []rt.Value{plainLua(m)}, nil
	}
}

// google is google { "scope", … }: oauth with what Google wants.
func google(args []rt.Value) ([]rt.Value, error) {
	var scopes []string
	if len(args) > 0 {
		v, err := toGo(args[0])
		if err != nil {
			return nil, err
		}
		scopes = strs(v)
	}
	if len(scopes) == 0 {
		return nil, errors.New("google { … } takes the scopes to ask for")
	}
	l := make([]any, len(scopes))
	for i, s := range scopes {
		l[i] = s
	}
	return []rt.Value{plainLua(map[string]any{
		"kind": SignOAuth, "google": true, "scopes": l,
		"authorize": "https://accounts.google.com/o/oauth2/v2/auth", "token": "https://oauth2.googleapis.com/token",
		"params": map[string]any{"access_type": "offline", "prompt": "select_account consent"},
	})}, nil
}

// ---- http

var errNoCalls = errors.New("a script calls its service in a tool's run, not while it loads")

// http is http.get(address, { query = {…}, headers = {…}, json = …, form = {…},
// body = "…" }): the answer, decoded if it's JSON, and { status, headers }.
// An answer that isn't a success is an error, but with any = true. second =
// true signs in with a chat's second key.
func (x *run) http(method string, args []rt.Value) ([]rt.Value, error) {
	out, err := x.request(method, args)
	if err != nil {
		err = errors.New(x.hide(err.Error())) // the script can read it: pcall
	}
	return out, err
}

func (x *run) request(method string, args []rt.Value) ([]rt.Value, error) {
	if x.client == nil {
		return nil, errNoCalls
	}
	if x.asked++; x.asked > maxRequests {
		return nil, fmt.Errorf("over %d requests in one call", maxRequests)
	}
	if !x.tool.Write && method != http.MethodGet && !(x.tool.Posts && method == http.MethodPost) {
		return nil, fmt.Errorf("%s says it only reads, so it can't %s: say access = \"write\", or posts = true if it posts to read", x.tool.Name, method)
	}
	if len(args) == 0 {
		return nil, errors.New("http: no address")
	}
	at, _ := args[0].ToString()
	u, err := url.Parse(at)
	if err != nil {
		return nil, errors.New("http: that's no address")
	}
	if err := x.c.allows(u); err != nil {
		return nil, err
	}
	opts := map[string]any{}
	if len(args) > 1 && !args[1].IsNil() {
		if opts, err = fields("http", args[1:], "query", "headers", "json", "form", "body", "any", "second"); err != nil {
			return nil, err
		}
	}
	if q, ok := opts["query"].(map[string]any); ok {
		have := u.Query()
		addValues(have, q)
		u.RawQuery = have.Encode()
	}
	var body io.Reader
	kind := ""
	switch {
	case opts["json"] != nil:
		b, err := json.Marshal(opts["json"])
		if err != nil {
			return nil, err
		}
		body, kind = bytes.NewReader(b), "application/json"
	case opts["form"] != nil:
		f, _ := opts["form"].(map[string]any)
		v := url.Values{}
		addValues(v, f)
		body, kind = strings.NewReader(v.Encode()), "application/x-www-form-urlencoded"
	case opts["body"] != nil:
		body = strings.NewReader(str(opts["body"]))
	}
	ctx, cancel := context.WithTimeout(x.ctx, oneRequest)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agentyard")
	req.Header.Set("Accept", "application/json")
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	if h, ok := opts["headers"].(map[string]any); ok {
		for _, k := range sortedKeys(h) {
			switch http.CanonicalHeaderKey(k) {
			case "Authorization", "Cookie", "Host", "Proxy-Authorization", http.CanonicalHeaderKey(x.c.Sign.Header):
				return nil, fmt.Errorf("the header %s is agentyard's to set: it adds the sign-in", k)
			}
			req.Header.Set(k, str(h[k]))
		}
	}
	client := *x.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.Method != http.MethodGet && !x.tool.Write && !x.tool.Posts {
			return errors.New("a redirect that would change something")
		}
		if x.c.Sign.Path != "" {
			req.Header.Del("Referer") // the address it was sent from, with the key in it
			if at := req.URL.String(); req.URL.Host != via[0].URL.Host && x.hide(at) != at {
				return errors.New("a redirect that gives the key to another host")
			}
		}
		return x.c.allows(req.URL)
	}
	if opts["second"] == true {
		if x.bot == nil || x.bot.second == "" {
			return nil, errors.New("http: there's no second key here")
		}
		req.Header.Set("Authorization", "Bearer "+x.bot.second)
	} else if x.auth != nil {
		if err := x.auth(req); err != nil {
			return nil, err
		}
	}
	at = req.URL.String() // as it's sent: note hides the key
	began := time.Now()
	res, err := client.Do(req)
	if err != nil {
		if x.ctx.Err() != nil {
			err = errors.New("it took too long")
		}
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err // without the address, which may have a key in its query
		}
		x.note(Request{Method: method, Address: at, Error: err.Error()}, began, nil)
		return nil, fmt.Errorf("%s: %v", u.Host, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	x.note(Request{Method: method, Address: at, Status: res.StatusCode}, began, b)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", u.Host, err)
	}
	if len(b) > maxAnswer {
		return nil, fmt.Errorf("%s answered with over %d MB", u.Host, maxAnswer>>20)
	}
	b = []byte(x.hide(string(b))) // from the script too
	if res.StatusCode >= 300 && opts["any"] != true {
		return nil, fmt.Errorf("%s answered %s: %s", u.Host, res.Status, why(b))
	}
	var got any = string(b)
	if t, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); (t == "application/json" || strings.HasSuffix(t, "+json")) && len(bytes.TrimSpace(b)) > 0 {
		if got, err = decodeJSON(b); err != nil && opts["any"] != true {
			return nil, fmt.Errorf("%s: %v", u.Host, err)
		}
	}
	headers := map[string]any{}
	for k := range res.Header {
		headers[strings.ToLower(k)] = x.hide(res.Header.Get(k))
	}
	delete(headers, "set-cookie")
	return []rt.Value{x.toLua(got), x.toLua(map[string]any{"status": int64(res.StatusCode), "headers": headers})}, nil
}

// note keeps a request for the user who tries the script.
func (x *run) note(r Request, began time.Time, answer []byte) {
	if x.tried == nil {
		return
	}
	r.Millis = time.Since(began).Milliseconds()
	r.Address, r.Error = clip(x.hide(r.Address), maxPrint), x.hide(r.Error)
	if utf8.Valid(answer) {
		r.Answer = clip(x.hide(string(answer)), maxAnswered)
	} else {
		r.Answer = fmt.Sprintf("(%d bytes that aren't text)", len(answer))
	}
	x.tried.Requests = append(x.tried.Requests, r)
}

// print is for whoever writes the script: agents don't get it.
func (x *run) print(args []rt.Value) ([]rt.Value, error) {
	if x.tried == nil || x.client == nil || len(x.tried.Printed) >= maxPrinted {
		return nil, nil
	}
	out := make([]string, len(args))
	for i, a := range args {
		v, n, err := toGoSized(a)
		x.r.RequireCPU(uint64(n))
		switch s, isText := v.(string); {
		case err != nil:
			out[i] = a.TypeName()
		case isText:
			out[i] = s
		case v == nil:
			out[i] = "nil"
		default:
			b, _ := json.Marshal(v)
			out[i] = string(b)
		}
	}
	x.tried.Printed = append(x.tried.Printed, clip(x.hide(strings.ToValidUTF8(strings.Join(out, "  "), "�")), maxPrint))
	return nil, nil
}

// why is what a service said was wrong.
func why(b []byte) string {
	v, err := decodeJSON(b)
	if m, ok := v.(map[string]any); err == nil && ok {
		for _, k := range []string{"message", "error_description", "error", "detail", "title"} {
			switch e := m[k].(type) {
			case string:
				if e != "" {
					return clip(oneLine(e), 300)
				}
			case map[string]any:
				if s := str(e["message"]); s != "" {
					return clip(oneLine(s), 300)
				}
			}
		}
	}
	return clip(oneLine(htmlText(string(b[:min(len(b), 20_000)]))), 300)
}

func addValues(to url.Values, from map[string]any) {
	for _, k := range sortedKeys(from) {
		if l, ok := from[k].([]any); ok {
			for _, v := range l {
				to.Add(k, str(v))
			}
			continue
		}
		to.Set(k, str(from[k]))
	}
}

// ---- values, between Lua and Go

var (
	arg        = luavm.Arg
	text       = luavm.TextArg
	str        = luavm.Str
	strs       = luavm.Strs
	fields     = luavm.Fields
	toGo       = luavm.ToGo
	toGoSized  = luavm.ToGoSized
	plainLua   = luavm.PlainLua
	decodeJSON = luavm.DecodeJSON
	htmlText   = luavm.HTMLText
)

// toLua gives the script a value, out of its memory.
func (x *run) toLua(v any) rt.Value { return x.vm.ToLua(v) }
