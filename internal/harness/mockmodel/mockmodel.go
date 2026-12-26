// Package mockmodel is an HTTP server that stands in for the model APIs of
// every harness agentyard runs, so integration tests can run the real harness
// binaries with no account. It answers each request from a Script: an ordered
// list of turns, each a text reply or a tool call.
//
// It speaks, streaming where the harness streams:
//   - Anthropic Messages: POST …/v1/messages (SSE or JSON), …/v1/messages/count_tokens.
//     Claude Code: ANTHROPIC_BASE_URL=URL(). opencode: providers.anthropic.settings.baseURL=URL()+"/v1".
//     pi: models.json providers.anthropic.baseUrl=URL().
//   - OpenAI Responses: POST …/v1/responses (SSE or JSON). A WebSocket upgrade on
//     the same path gets 426 Upgrade Required, which makes Codex switch to HTTPS at
//     once, unless Script.WebSocket is set, in which case the socket is served.
//     Codex: a [model_providers.x] entry with base_url=URL()+"/v1" and env_key.
//   - OpenAI Chat Completions: POST …/v1/chat/completions (SSE or JSON).
//     Copilot: COPILOT_PROVIDER_BASE_URL=URL()+"/v1". opencode and pi: an
//     OpenAI-compatible provider with that base URL.
//   - Gemini: POST …/v1beta/models/{m}:generateContent, :streamGenerateContent
//     (with or without alt=sse) and :countTokens. agy: GOOGLE_GEMINI_BASE_URL=URL().
//   - GET …/models and …/models/{id}, in the OpenAI/Anthropic shape, or the
//     Gemini shape under /v1beta or with a Gemini key.
//
// Paths are matched by suffix, so any prefix (/v1, /api/v1, ?beta=true) works.
//
// Each model request is normalized into its declared tools, the text of the
// current user turn and the tool results it carries. The first unused turn
// whose Match fits that text answers it, and is then used up; when none fits,
// Script.Default answers. Requests that declare no tools (title generation,
// quota probes) get Script.Side instead and use up no turn, so a harness's side
// calls don't put the script out of step. A tool call names a tool loosely: it
// resolves to the declared tool with that exact name, else the first whose name
// ends with it, else the first that contains it, so "a2a_send_task" finds
// mcp__agentyard__a2a_send_task (Claude), agentyard_a2a_send_task (opencode) or
// slow_echo in Codex's mcp__agentyard namespace. A tool that isn't declared,
// in a request that has Claude Code's ToolSearch, is searched for first; in
// one that has Codex's exec, a script calls it.
//
// Every request is logged (Requests, Wait) with its credential redacted to its
// first 8 characters; Auth.Is checks the full value without storing it.
package mockmodel

import (
	"bytes"
	"cmp"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Turn is one scripted reply.
type Turn struct {
	// Match, when set, limits the turn to requests whose current user text
	// (Request.UserText) contains it.
	Match string
	// Text is the reply. With Tool set it goes out before the tool call.
	// With Status set it is the error message.
	Text string
	// Tool, when set, makes the turn a tool call to the declared tool this
	// name resolves to (see the package doc).
	Tool string
	// Args is the tool call's arguments, a JSON object. Empty means {}. For a
	// Responses "custom" (freeform) tool, a JSON string is sent as the raw input.
	Args string
	// Delay holds the reply this long after the response has started (headers
	// and the first stream event are out), so a test can watch a harness work.
	Delay time.Duration
	// Status, when set (429, 500, 529, …), answers with that HTTP status and
	// the API's error body instead of a reply.
	Status int
}

// Say is a text turn.
func Say(text string) Turn { return Turn{Text: text} }

// Call is a tool-call turn. args may be nil, a JSON string, []byte,
// json.RawMessage, or any value that marshals to a JSON object.
func Call(tool string, args any) Turn {
	t := Turn{Tool: tool}
	switch a := args.(type) {
	case nil:
	case string:
		t.Args = a
	case []byte:
		t.Args = string(a)
	case json.RawMessage:
		t.Args = string(a)
	default:
		b, err := json.Marshal(a)
		if err != nil {
			panic(fmt.Sprintf("mockmodel: Call(%q) args: %v", tool, err))
		}
		t.Args = string(b)
	}
	return t
}

// On returns the turn limited to requests whose user text contains match.
func (t Turn) On(match string) Turn { t.Match = match; return t }

// After returns the turn with a delay.
func (t Turn) After(d time.Duration) Turn { t.Delay = d; return t }

func (t Turn) zero() bool { return t.Text == "" && t.Tool == "" && t.Status == 0 }

// Script is what the server answers with.
type Script struct {
	Turns []Turn
	// Default answers a request no unused turn fits. Zero means Say("mock reply").
	Default Turn
	// Side answers requests that declare no tools. Zero means Say("Mock title"),
	// or, when the request asks for JSON output with a schema, a JSON value
	// that fits the schema.
	Side Turn
	// IncludeToolless makes requests that declare no tools play the script too.
	IncludeToolless bool
	// Models lists the model ids GET …/models returns. Empty means ["mock-model"].
	Models []string
	// WebSocket serves the Responses WebSocket transport instead of refusing
	// the upgrade with 426.
	WebSocket bool
}

// Turn indexes recorded in Request.Turn besides the index into Script.Turns.
const (
	TurnDefault = -1 // answered with Script.Default
	TurnSide    = -2 // answered with Script.Side
	TurnNone    = -3 // not a model call (models list, token count, unknown path, bad body)
)

// The APIs recorded in Request.API.
const (
	APIAnthropic = "anthropic" // Messages
	APIResponses = "responses" // OpenAI Responses
	APIChat      = "chat"      // OpenAI Chat Completions
	APIGemini    = "gemini"    // generateContent / streamGenerateContent
	APIModels    = "models"    // GET …/models[/{id}]
	APITokens    = "tokens"    // count_tokens / countTokens
)

// ToolResult is a tool result a harness sent back.
type ToolResult struct {
	CallID  string // tool_use_id / tool_call_id / call_id; empty for Gemini
	Name    string // the tool's name, when the request says or its history shows
	Content string // text content, or JSON for structured results
	IsError bool
}

// Auth is the credential a request carried.
type Auth struct {
	Header string // Authorization, X-Api-Key, X-Goog-Api-Key, Api-Key, or "key" (query)
	Scheme string // "Bearer" etc. for Authorization, else empty
	Prefix string // the credential's first 8 characters
	sum    [32]byte
	set    bool
}

// Is reports whether the credential was exactly v.
func (a Auth) Is(v string) bool { return a.set && sha256.Sum256([]byte(v)) == a.sum }

// Request is one logged request.
type Request struct {
	Time      time.Time
	API       string // one of the API* constants, or "" for an unknown path
	Method    string
	Path      string
	Query     string      // raw query, with any key= value redacted
	Header    http.Header // credential headers redacted to their first 8 characters
	Body      []byte      // decoded (gzip and deflate are undone)
	Auth      Auth
	WebSocket bool // a response.create message on a Responses WebSocket

	// Model calls only:
	Model       string
	Stream      bool
	Tools       []string     // declared tool names; Responses namespace tools as ns__name
	UserText    string       // the user text of the current turn
	ToolResults []ToolResult // tool results after the last assistant message
	Turn        int          // index into Script.Turns, or TurnDefault, TurnSide, TurnNone
	ToolCalled  string       // the resolved tool name a tool-call turn called
	Canceled    bool         // the client went away before the reply finished
	Err         string       // why the body could not be used
}

// Server is a running mock.
type Server struct {
	script Script
	ln     net.Listener
	srv    *http.Server
	url    string
	done   chan struct{}
	once   sync.Once
	seq    atomic.Int64
	run    string // in its ids: Claude drops a call whose id its continued conversation has already

	mu      sync.Mutex
	used    []bool
	reqs    []*Request
	changed chan struct{}
	conns   map[net.Conn]struct{} // hijacked WebSocket connections
	threads map[string]*conv      // Anthropic: the conversation up to each message, for thread.continue
}

// New starts a server on 127.0.0.1 and an ephemeral port. It panics if it
// cannot listen or the script is invalid; use Listen for an error instead.
func New(script Script) *Server {
	s, err := Listen("127.0.0.1:0", script)
	if err != nil {
		panic("mockmodel: " + err.Error())
	}
	return s
}

// Listen starts a server on addr, e.g. "0.0.0.0:0" for one a VM can reach.
func Listen(addr string, script Script) (*Server, error) {
	for i, t := range append(append([]Turn{}, script.Turns...), script.Default, script.Side) {
		if t.Args != "" && !json.Valid([]byte(t.Args)) {
			return nil, fmt.Errorf("turn %d (%s): args are not JSON: %s", i, t.Tool, t.Args)
		}
	}
	if len(script.Models) == 0 {
		script.Models = []string{"mock-model"}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		script:  script,
		run:     runID(),
		ln:      ln,
		done:    make(chan struct{}),
		used:    make([]bool, len(script.Turns)),
		changed: make(chan struct{}),
		conns:   map[net.Conn]struct{}{},
		threads: map[string]*conv{},
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	s.url = "http://" + net.JoinHostPort(host, port)
	s.srv = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go s.srv.Serve(ln)
	return s, nil
}

// URL is the server's base URL, e.g. http://127.0.0.1:41234, with no path.
func (s *Server) URL() string { return s.url }

// Close stops the server and drops open connections, streams and sockets.
func (s *Server) Close() {
	s.once.Do(func() {
		close(s.done)
		s.srv.Close()
		s.mu.Lock()
		for c := range s.conns {
			c.Close()
		}
		s.mu.Unlock()
	})
}

// Requests returns a copy of the request log, oldest first.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Request, len(s.reqs))
	for i, r := range s.reqs {
		out[i] = r.clone()
	}
	return out
}

// Remaining is the number of turns not yet used.
func (s *Server) Remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, u := range s.used {
		if !u {
			n++
		}
	}
	return n
}

// Wait returns the first logged request for which ok is true, waiting for
// one until ctx is done. ok sees each request again as its record is updated.
func (s *Server) Wait(ctx context.Context, ok func(Request) bool) (Request, error) {
	for {
		s.mu.Lock()
		for _, r := range s.reqs {
			if c := r.clone(); ok(c) {
				s.mu.Unlock()
				return c, nil
			}
		}
		ch := s.changed
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return Request{}, ctx.Err()
		case <-s.done:
			return Request{}, errors.New("mockmodel: server closed")
		}
	}
}

func (r *Request) clone() Request {
	c := *r
	c.Header = r.Header.Clone()
	c.Body = bytes.Clone(r.Body)
	c.Tools = append([]string(nil), r.Tools...)
	c.ToolResults = append([]ToolResult(nil), r.ToolResults...)
	return c
}

// update changes a logged request under the lock and wakes waiters.
func (s *Server) update(r *Request, f func(*Request)) {
	s.mu.Lock()
	f(r)
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

func (s *Server) log(r *Request) {
	s.mu.Lock()
	s.reqs = append(s.reqs, r)
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

// runID is a server's part of its ids. Not the time: Windows' clock stands
// still for up to 16 ms, and two servers started in that time had the same.
func runID() string {
	var b [6]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) id(prefix string) string {
	return fmt.Sprintf("%s_mock_%s_%d", prefix, s.run, s.seq.Add(1))
}

// sleep waits d, or less if ctx or the server ends first; it reports whether
// the full time passed.
func (s *Server) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	case <-s.done:
		return false
	}
}

var credentialHeaders = []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key", "Api-Key"}

func redact(v string) string {
	if len(v) <= 8 {
		return v
	}
	return v[:8] + "…"
}

// newRequest logs r's metadata and body, with credentials redacted.
func (s *Server) newRequest(r *http.Request, api string, body []byte) *Request {
	rec := &Request{
		Time:   time.Now(),
		API:    api,
		Method: r.Method,
		Path:   r.URL.Path,
		Header: r.Header.Clone(),
		Body:   body,
		Turn:   TurnNone,
	}
	for _, h := range credentialHeaders {
		v := r.Header.Get(h)
		if v == "" {
			continue
		}
		cred, scheme := v, ""
		if h == "Authorization" {
			if sc, rest, ok := strings.Cut(v, " "); ok {
				scheme, cred = sc, strings.TrimSpace(rest)
			}
		}
		if !rec.Auth.set {
			rec.Auth = Auth{Header: h, Scheme: scheme, Prefix: prefix8(cred), sum: sha256.Sum256([]byte(cred)), set: true}
		}
		if scheme != "" {
			rec.Header.Set(h, scheme+" "+redact(cred))
		} else {
			rec.Header.Set(h, redact(cred))
		}
	}
	for _, h := range []string{"Proxy-Authorization", "Cookie"} {
		if v := r.Header.Get(h); v != "" {
			rec.Header.Set(h, redact(v))
		}
	}
	q := r.URL.Query()
	if k := q.Get("key"); k != "" {
		if !rec.Auth.set {
			rec.Auth = Auth{Header: "key", Prefix: prefix8(k), sum: sha256.Sum256([]byte(k)), set: true}
		}
		q.Set("key", redact(k))
		rec.Query = q.Encode()
	} else {
		rec.Query = r.URL.RawQuery
	}
	s.log(rec)
	return rec
}

func prefix8(v string) string {
	if len(v) > 8 {
		return v[:8]
	}
	return v
}

// readBody reads and decodes the request body.
func readBody(r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 256<<20))
	if err != nil {
		return raw, err
	}
	var rd io.Reader
	switch enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc {
	case "", "identity":
		return raw, nil
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return raw, err
		}
		rd = zr
	case "deflate":
		if zr, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
			rd = zr
		} else {
			rd = flate.NewReader(bytes.NewReader(raw))
		}
	default:
		return raw, fmt.Errorf("content-encoding %q is not supported", enc)
	}
	return io.ReadAll(rd)
}

// ServeHTTP routes by path suffix.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	post := r.Method == http.MethodPost
	switch {
	case post && strings.HasSuffix(p, "/messages/count_tokens"):
		s.countTokens(w, r, APIAnthropic)
	case post && strings.HasSuffix(p, "/messages"):
		s.serveModel(w, r, APIAnthropic)
	case strings.HasSuffix(p, "/responses") && isUpgrade(r):
		s.serveWebSocket(w, r)
	case post && strings.HasSuffix(p, "/responses"):
		s.serveModel(w, r, APIResponses)
	case post && strings.HasSuffix(p, "/chat/completions"):
		s.serveModel(w, r, APIChat)
	case post && geminiAction(p) == "countTokens":
		s.countTokens(w, r, APIGemini)
	case post && (geminiAction(p) == "generateContent" || geminiAction(p) == "streamGenerateContent"):
		s.serveModel(w, r, APIGemini)
	case r.Method == http.MethodGet && (strings.HasSuffix(p, "/models") || strings.Contains(p, "/models/")):
		s.serveModels(w, r)
	default:
		body, _ := readBody(r)
		s.newRequest(r, "", body)
		writeJSON(w, http.StatusNotFound, map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "not_found_error", "message": "mockmodel: no such endpoint: " + r.Method + " " + p},
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", fmt.Sprint(len(b)))
	w.WriteHeader(status)
	w.Write(b)
}

// conv is a model request normalized across APIs.
type conv struct {
	model  string
	stream bool
	tools  []tool
	msgs   []msg
	schema map[string]any    // a JSON schema the reply must fit, if the request asks for one
	usage  bool              // Chat: stream_options.include_usage
	names  map[string]string // Anthropic: the tool of each call, by its id
}

type tool struct {
	name string // as declared (inner name for a Responses namespace)
	ns   string // Responses namespace
	kind string // Responses tool type: function, custom, …
}

func (t tool) full() string {
	if t.ns == "" {
		return t.name
	}
	return strings.TrimRight(t.ns, "_") + "__" + t.name
}

type msg struct {
	role    string // user, assistant or tool
	text    string
	calls   int // tool calls an assistant message made
	results []ToolResult
}

// add appends a message. Consecutive assistant items (Responses sends text,
// reasoning and each call as separate items) are one assistant message.
func (c *conv) add(m msg) {
	if m.role == "system" || m.role == "developer" {
		return
	}
	if n := len(c.msgs); n > 0 && m.role == "assistant" && c.msgs[n-1].role == "assistant" {
		last := &c.msgs[n-1]
		last.calls += m.calls
		if m.text != "" {
			last.text = strings.TrimPrefix(last.text+"\n"+m.text, "\n")
		}
		return
	}
	c.msgs = append(c.msgs, m)
}

// userText is the user text since the last assistant message that made no
// tool call: the prompt of the turn in progress, plus anything the harness
// added to it.
func (c *conv) userText() string {
	start := 0
	for i := len(c.msgs) - 1; i >= 0; i-- {
		if m := c.msgs[i]; m.role == "assistant" && m.calls == 0 {
			start = i + 1
			break
		}
	}
	var parts []string
	for _, m := range c.msgs[start:] {
		if m.role == "user" && m.text != "" {
			parts = append(parts, m.text)
		}
	}
	return strings.Join(parts, "\n")
}

// toolResults are the results after the last assistant message.
func (c *conv) toolResults() []ToolResult {
	var out []ToolResult
	for i := len(c.msgs) - 1; i >= 0 && c.msgs[i].role != "assistant"; i-- {
		out = append(append([]ToolResult(nil), c.msgs[i].results...), out...)
	}
	return out
}

func (c *conv) toolNames() []string {
	out := make([]string, len(c.tools))
	for i, t := range c.tools {
		out[i] = t.full()
	}
	return out
}

// resolve finds the declared tool a turn's tool name means.
func (c *conv) resolve(want string) tool {
	for _, t := range c.tools {
		if t.full() == want || t.name == want {
			return t
		}
	}
	for _, t := range c.tools {
		if strings.HasSuffix(t.full(), want) {
			return t
		}
	}
	for _, t := range c.tools {
		if strings.Contains(t.full(), want) {
			return t
		}
	}
	return tool{name: want, kind: "function"}
}

func (c *conv) declares(want tool) bool {
	return slices.ContainsFunc(c.tools, func(t tool) bool { return t.full() == want.full() })
}

// find is the declared tool of that very name (nil: none).
func (c *conv) find(name string) *tool {
	for _, t := range c.tools {
		if t.name == name {
			return &t
		}
	}
	return nil
}

// inScript is the script with which a model that has Codex's exec (it runs
// JavaScript) calls the tool whose name ends with name: MCP servers' tools
// are declared to it only there. As a JSON string.
func inScript(name, args string) string {
	n, _ := json.Marshal(name)
	js := fmt.Sprintf("const names = [...Object.keys(tools), ...(globalThis.ALL_TOOLS ?? []).map(t => t.name)];\n"+
		"const name = names.find(n => n.endsWith(%s));\nif (!name) throw new Error(\"no such tool: \" + %s + \" in \" + names);\ntext(await tools[name](%s));", n, n, cmp.Or(args, "{}"))
	b, _ := json.Marshal(js)
	return string(b)
}

// plan is the reply to send.
type plan struct {
	text   string
	call   *call
	delay  time.Duration
	status int
}

type call struct {
	id   string
	tool tool
	args string // JSON object, or for a custom tool the raw input
}

// pick chooses the turn for a request and logs the choice.
func (s *Server) pick(c *conv, rec *Request) plan {
	var t Turn
	idx := TurnDefault
	side := len(c.tools) == 0 && !s.script.IncludeToolless
	ut := c.userText()
	if side {
		t, idx = s.script.Side, TurnSide
	} else {
		s.mu.Lock()
		for i, tt := range s.script.Turns {
			if !s.used[i] && (tt.Match == "" || strings.Contains(ut, tt.Match)) && (tt.Status == 0 || s.asksLast(ut, tt.Match)) {
				s.used[i] = true
				t, idx = tt, i
				break
			}
		}
		s.mu.Unlock()
		if idx == TurnDefault {
			t = s.script.Default
		}
	}
	p := plan{text: t.Text, delay: t.Delay, status: t.Status}
	if t.zero() {
		switch {
		case side && c.schema != nil:
			b, _ := json.Marshal(sample(c.schema, 0))
			p.text = string(b)
		case side:
			p.text = "Mock title"
		default:
			p.text = "mock reply"
		}
	}
	called := ""
	if t.Tool != "" && t.Status == 0 {
		tl := c.resolve(t.Tool)
		if !c.declares(tl) {
			if script := c.find("exec"); script != nil && script.kind == "custom" {
				tl, t.Args = *script, inScript(t.Tool, t.Args)
			} else if find := c.find("ToolSearch"); find != nil && !slices.ContainsFunc(c.toolResults(), func(r ToolResult) bool { return r.Name == "ToolSearch" }) {
				tl, t.Args = *find, `{"query":"+`+t.Tool+`","max_results":1}`
				// The turn is for the request after this, which declares it.
				if idx >= 0 {
					s.mu.Lock()
					s.used[idx] = false
					s.mu.Unlock()
				}
			} else if find := c.find("tool_search"); find != nil && find.kind == "tool_search" && !slices.ContainsFunc(c.toolResults(), func(r ToolResult) bool { return r.Name == "tool_search" }) {
				tl, t.Args = *find, `{"query":"`+t.Tool+`","limit":4}` // Codex's
				if idx >= 0 {
					s.mu.Lock()
					s.used[idx] = false
					s.mu.Unlock()
				}
			}
		}
		args := t.Args
		if args == "" {
			args = "{}"
		}
		if tl.kind == "custom" {
			var str string
			if json.Unmarshal([]byte(args), &str) == nil {
				args = str
			}
		}
		p.call = &call{tool: tl, args: args}
		called = tl.full()
	}
	s.update(rec, func(r *Request) {
		r.Model, r.Stream = c.model, c.stream
		r.Tools = c.toolNames()
		r.UserText = ut
		r.ToolResults = c.toolResults()
		r.Turn = idx
		r.ToolCalled = called
	})
	return p
}

// asksLast reports whether no other turn's Match comes after match's last
// place in the user's text. A refused prompt has no answer, so its text
// stays in the turn of the prompts after it, which aren't refused for it.
func (s *Server) asksLast(text, match string) bool {
	rest := text[strings.LastIndex(text, match)+len(match):]
	return !slices.ContainsFunc(s.script.Turns, func(t Turn) bool { return t.Match != "" && strings.Contains(rest, t.Match) })
}

// sample makes a value that fits a JSON schema, for structured side requests.
func sample(schema map[string]any, depth int) any {
	if depth > 8 {
		return nil
	}
	if v, ok := schema["const"]; ok {
		return v
	}
	if e, ok := schema["enum"].([]any); ok && len(e) > 0 {
		return e[0]
	}
	for _, k := range []string{"anyOf", "oneOf", "allOf"} {
		if alts, ok := schema[k].([]any); ok && len(alts) > 0 {
			if m, ok := alts[0].(map[string]any); ok {
				return sample(m, depth+1)
			}
		}
	}
	typ, _ := schema["type"].(string)
	if ts, ok := schema["type"].([]any); ok && len(ts) > 0 {
		typ, _ = ts[0].(string)
	}
	switch strings.ToLower(typ) {
	case "object", "":
		props, _ := schema["properties"].(map[string]any)
		if typ == "" && props == nil {
			return "Mock title"
		}
		out := map[string]any{}
		for k, v := range props {
			if m, ok := v.(map[string]any); ok {
				out[k] = sample(m, depth+1)
			}
		}
		return out
	case "array":
		if m, ok := schema["items"].(map[string]any); ok {
			return []any{sample(m, depth+1)}
		}
		return []any{}
	case "string":
		return "Mock title"
	case "integer", "number":
		return 0
	case "boolean":
		return false
	}
	return nil
}

// words splits text into stream chunks that join back to it.
func words(text string) []string {
	var out []string
	for len(text) > 0 {
		i := strings.IndexByte(text[1:], ' ')
		if i < 0 {
			out = append(out, text)
			break
		}
		out = append(out, text[:i+1])
		text = text[i+1:]
	}
	return out
}

// sse writes server-sent events.
type sse struct {
	w http.ResponseWriter
	f http.Flusher
}

func startSSE(w http.ResponseWriter) *sse {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	e := &sse{w: w}
	e.f, _ = w.(http.Flusher)
	e.flush()
	return e
}

func (e *sse) flush() {
	if e.f != nil {
		e.f.Flush()
	}
}

func (e *sse) event(name string, v any) {
	b, _ := json.Marshal(v)
	if name != "" {
		fmt.Fprintf(e.w, "event: %s\n", name)
	}
	fmt.Fprintf(e.w, "data: %s\n\n", b)
	e.flush()
}

func (e *sse) raw(data string) {
	fmt.Fprintf(e.w, "data: %s\n\n", data)
	e.flush()
}

// serveModel handles a model call for any API.
func (s *Server) serveModel(w http.ResponseWriter, r *http.Request, api string) {
	body, err := readBody(r)
	rec := s.newRequest(r, api, body)
	if err != nil {
		s.update(rec, func(r *Request) { r.Err = err.Error() })
		apiError(w, api, http.StatusUnsupportedMediaType, err.Error())
		return
	}
	var c *conv
	switch api {
	case APIAnthropic:
		c, err = s.parseAnthropic(body)
	case APIResponses:
		c, _, err = parseResponses(body, nil)
	case APIChat:
		c, err = parseChat(body)
	case APIGemini:
		c, err = parseGemini(r, body)
	}
	if err != nil {
		s.update(rec, func(r *Request) { r.Err = err.Error() })
		apiError(w, api, http.StatusBadRequest, "mockmodel: "+err.Error())
		return
	}
	p := s.pick(c, rec)
	if p.status != 0 {
		if !s.sleep(r.Context(), p.delay) {
			s.update(rec, func(r *Request) { r.Canceled = true })
			return
		}
		msg := p.text
		if msg == "" {
			msg = http.StatusText(p.status)
		}
		apiError(w, api, p.status, msg)
		return
	}
	var ok bool
	switch api {
	case APIAnthropic:
		ok = s.writeAnthropic(w, r, c, p)
	case APIResponses:
		ok = s.writeResponses(w, r, c, p)
	case APIChat:
		ok = s.writeChat(w, r, c, p)
	case APIGemini:
		ok = s.writeGemini(w, r, c, p)
	}
	if !ok {
		s.update(rec, func(r *Request) { r.Canceled = true })
	}
}

// apiError writes an error in the API's own shape.
func apiError(w http.ResponseWriter, api string, status int, message string) {
	switch api {
	case APIAnthropic:
		t := map[int]string{400: "invalid_request_error", 401: "authentication_error", 403: "permission_error",
			404: "not_found_error", 413: "request_too_large", 415: "invalid_request_error", 429: "rate_limit_error",
			529: "overloaded_error"}[status]
		if t == "" {
			t = "api_error"
		}
		writeJSON(w, status, map[string]any{"type": "error", "error": map[string]any{"type": t, "message": message}})
	case APIGemini:
		st := map[int]string{400: "INVALID_ARGUMENT", 401: "UNAUTHENTICATED", 403: "PERMISSION_DENIED", 404: "NOT_FOUND",
			429: "RESOURCE_EXHAUSTED", 503: "UNAVAILABLE", 504: "DEADLINE_EXCEEDED"}[status]
		if st == "" {
			st = "INTERNAL"
		}
		writeJSON(w, status, map[string]any{"error": map[string]any{"code": status, "message": message, "status": st}})
	default:
		t := map[int]string{400: "invalid_request_error", 401: "invalid_request_error", 429: "rate_limit_exceeded"}[status]
		if t == "" {
			t = "server_error"
		}
		writeJSON(w, status, map[string]any{"error": map[string]any{"message": message, "type": t, "param": nil, "code": nil}})
	}
}

// countTokens answers Anthropic's count_tokens and Gemini's countTokens with
// a rough estimate (a quarter of the body's bytes).
func (s *Server) countTokens(w http.ResponseWriter, r *http.Request, api string) {
	body, _ := readBody(r)
	rec := s.newRequest(r, APITokens, body)
	var m struct {
		Model string `json:"model"`
	}
	json.Unmarshal(body, &m)
	if api == APIGemini {
		m.Model, _ = geminiModel(r.URL.Path)
	}
	s.update(rec, func(r *Request) { r.Model = m.Model })
	n := max(1, len(body)/4)
	if api == APIGemini {
		writeJSON(w, http.StatusOK, map[string]any{"totalTokens": n})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": n})
}

// serveModels lists the script's models.
func (s *Server) serveModels(w http.ResponseWriter, r *http.Request) {
	rec := s.newRequest(r, APIModels, nil)
	p := r.URL.Path
	gem := strings.Contains(p, "/v1beta") || strings.Contains(p, "/v1alpha") ||
		r.Header.Get("X-Goog-Api-Key") != "" || r.URL.Query().Get("key") != ""
	one := ""
	if i := strings.LastIndex(p, "/models/"); i >= 0 {
		one, _ = url.PathUnescape(p[i+len("/models/"):])
	}
	s.update(rec, func(r *Request) { r.Model = one })
	if gem {
		item := func(id string) map[string]any {
			return map[string]any{"name": "models/" + id, "baseModelId": id, "version": "001", "displayName": id,
				"inputTokenLimit": 1048576, "outputTokenLimit": 65536,
				"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent", "countTokens"}}
		}
		if one != "" {
			writeJSON(w, http.StatusOK, item(one))
			return
		}
		var list []any
		for _, id := range s.script.Models {
			list = append(list, item(id))
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": list})
		return
	}
	item := func(id string) map[string]any {
		return map[string]any{
			"id": id, "object": "model", "type": "model", "created": 1767225600, "created_at": "2026-01-01T00:00:00Z",
			"owned_by": "mockmodel", "display_name": id, "name": id,
			"capabilities": map[string]any{"type": "chat", "family": id,
				"limits":   map[string]any{"max_context_window_tokens": 200000, "max_output_tokens": 32000, "max_prompt_tokens": 168000},
				"supports": map[string]any{"streaming": true, "tool_calls": true, "parallel_tool_calls": true}},
		}
	}
	if one != "" {
		writeJSON(w, http.StatusOK, item(one))
		return
	}
	var list []any
	for _, id := range s.script.Models {
		list = append(list, item(id))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list", "data": list, "has_more": false,
		"first_id": s.script.Models[0], "last_id": s.script.Models[len(s.script.Models)-1],
	})
}

// textOf flattens a content value: a string, or a list of parts with text.
func textOf(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, p := range c {
			switch pp := p.(type) {
			case string:
				parts = append(parts, pp)
			case map[string]any:
				if t, ok := pp["text"].(string); ok {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	case nil:
		return ""
	default:
		b, _ := json.Marshal(c)
		return string(b)
	}
}

func str(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

func list(m map[string]any, k string) []any {
	v, _ := m[k].([]any)
	return v
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func decode(body []byte) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("body is not a JSON object: %w", err)
	}
	return m, nil
}
