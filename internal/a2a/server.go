// Package a2a is agentyard's A2A HTTP endpoint (PLAN.md §4.3): outside A2A
// clients discover the mesh's agents and send them tasks over HTTP on
// localhost.
//
// It speaks A2A 1.0 (a2a-protocol.org), JSON-RPC binding only: SendMessage,
// SendStreamingMessage (SSE), GetTask, CancelTask, ListTasks and
// SubscribeToTask. The JSON-RPC and SSE framing is the official Go SDK's
// (github.com/a2aproject/a2a-go/v2, a2asrv.NewJSONRPCHandler); the task
// logic is the broker's, so a task from outside is an ordinary agentyard task
// from the principal http:<client>: its peers ACL, the target's inbound
// policy, approval_required, guardrails, pause and kill all apply.
//
// The endpoint is off unless mesh.yaml has an a2a: section. It listens on
// loopback only (allow_remote opens it up), every call needs a bearer
// token, bodies and request rates are capped per client, and there's no
// CORS unless a2a.cors lists origins. Tokens are never logged.
package a2a

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2asrv"
	sdklog "github.com/a2aproject/a2a-go/v2/log"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/wire"
)

// ProtocolVersion is the A2A version served.
const ProtocolVersion = "1.0"

// ClientHeader names the client when several share the endpoint token.
const ClientHeader = "X-Agentyard-Client"

// Backend is what the endpoint needs from the broker (*broker.Broker).
type Backend interface {
	Mesh() *config.Mesh
	ExternalCards(principal string) []registry.Card
	SendExternal(principal, peer, message, contextTrace string) (wire.Task, error)
	ExternalTask(principal, id string) (wire.Task, <-chan struct{}, error)
	ExternalTasks(principal string) []wire.Task
	CancelExternal(principal, id string) (wire.Task, error)
}

// Options configure a Server.
type Options struct {
	Backend Backend
	Dir     string // the agentyard home, for the default token file
	Version string // agentyard's version, for agent cards
	Secrets Secrets
	// Events streams progress events (the daemon's hub), so a stream shows
	// each step of a task (queued, delivered, checkpoint…). nil: a stream
	// shows state changes only.
	Events func(agents []string) (<-chan progress.Event, func())
	Log    *slog.Logger        // nil: discard
	Audit  func(e audit.Entry) // refused requests (bad token); nil: none
	Now    func() time.Time    // nil: time.Now
	// Poll is how often a stream looks at its task's state (1 s).
	Poll time.Duration
	// MaxBlock caps a blocking SendMessage's wait (30 min); past it the
	// task comes back working, for GetTask or SubscribeToTask.
	MaxBlock time.Duration
	// KeepAlive is the SSE keep-alive interval (15 s).
	KeepAlive time.Duration
	// TokenTTL is how long resolved tokens are reused before they're read
	// again (30 s), so an edited token file takes effect.
	TokenTTL time.Duration
}

// Server is the endpoint. It reads a2a: from the backend's current mesh on
// each request, so clients, peers, limits and CORS follow mesh.yaml edits.
type Server struct {
	o   Options
	log *slog.Logger

	mu       sync.Mutex
	tok      tokens
	buckets  map[string]*bucket // per client
	streams  map[string]int     // open streams per client
	authFail *bucket            // bad tokens, from anyone
	port     string             // the listener's port ("" for Handler alone)

	ctx    context.Context // ends at Shutdown: streams and waits end with it
	cancel context.CancelFunc
	srv    *http.Server
	ln     net.Listener
}

// tokens are the resolved bearer tokens for one a2a config.
type tokens struct {
	cfg     *config.A2A
	at      time.Time
	shared  string            // the endpoint token ("" if it didn't resolve)
	clients map[string]string // client → its own token
	err     error             // why the endpoint token didn't resolve
}

// New makes a server. Serve it with Serve, or mount Handler.
func New(o Options) *Server {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.Poll, time.Second)
	def(&o.MaxBlock, 30*time.Minute)
	def(&o.KeepAlive, 15*time.Second)
	def(&o.TokenTTL, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		o: o, log: o.Log, buckets: map[string]*bucket{}, streams: map[string]int{},
		authFail: newBucket(10, 10, o.Now()), ctx: ctx, cancel: cancel,
	}
}

// Listen opens the endpoint's listener, refusing a non-loopback address
// unless allow_remote is set.
func Listen(a *config.A2A) (net.Listener, error) {
	if err := config.CheckA2AListen(a.Listen, a.AllowRemote); err != nil {
		return nil, err
	}
	return net.Listen("tcp", a.Listen)
}

// Serve serves the endpoint on ln until Shutdown.
func (s *Server) Serve(ln net.Listener) error {
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	s.mu.Lock()
	s.port, s.ln = port, ln
	s.srv = &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return s.ctx },
		MaxHeaderBytes:    32 << 10,
	}
	srv := s.srv
	s.mu.Unlock()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Addr is the listener's address ("" before Serve).
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Shutdown ends open streams and waits, then stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.cancel()
	s.mu.Lock()
	srv := s.srv
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

// Handler is the endpoint's HTTP handler.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

// cfg is the current a2a config (nil: off).
func (s *Server) cfg() *config.A2A {
	if m := s.o.Backend.Mesh(); m != nil {
		return m.A2A
	}
	return nil
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	a := s.cfg()
	if a == nil {
		writeRPCError(w, http.StatusServiceUnavailable, nil, codeServerError, "the A2A endpoint is off (no a2a: section in mesh.yaml)")
		return
	}
	// DNS rebinding: a web page can't reach us under its own name.
	if !a.AllowRemote && !s.hostOK(r.Host) {
		s.log.Warn("a2a: refused a request for another host name", "host", r.Host, "remote", r.RemoteAddr)
		http.Error(w, "agentyard a2a: unexpected Host "+strconv.Quote(r.Host)+"; use 127.0.0.1 or localhost", http.StatusMisdirectedRequest)
		return
	}
	if !s.cors(w, r, a) {
		return
	}
	limits := a.Limits.WithDefaults()
	// / and /.well-known/agent-card.json are the mesh's; /agents/<name>
	// and /agents/<name>/.well-known/agent-card.json one agent's.
	agent, rest, perAgent := "", r.URL.Path, false
	if after, ok := strings.CutPrefix(r.URL.Path, "/agents/"); ok {
		name, tail, _ := strings.Cut(after, "/")
		agent, rest, perAgent = name, "/"+tail, true
	}
	rest = strings.TrimSuffix(rest, "/")
	// GET /agents/<name> is its card too: the SDK's resolver fetches a
	// URL with a path as the card itself.
	card := rest == "/.well-known/agent-card.json" || (perAgent && rest == "" && r.Method == http.MethodGet)
	switch {
	case perAgent && agent == "":
		http.Error(w, "agentyard a2a: say which agent: /agents/<name>", http.StatusNotFound)
		return
	case card && r.Method == http.MethodGet:
	case rest == "" && r.Method == http.MethodPost:
	case rest == "" && r.Method == http.MethodGet && !perAgent:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "agentyard A2A endpoint (A2A %s, JSON-RPC over POST). Agent card: /.well-known/agent-card.json; per agent: /agents/<name>/.well-known/agent-card.json. Token: agentyard a2a token.\n", ProtocolVersion)
		return
	default:
		http.Error(w, "agentyard a2a: no such endpoint (agent cards are GET …/.well-known/agent-card.json; JSON-RPC is POST / or POST /agents/<name>)", http.StatusNotFound)
		return
	}

	c, status, why := s.authenticate(r, a)
	if c == nil && !(card && !perAgent && r.Header.Get("Authorization") == "") {
		// Only the mesh card is public, and it lists no agents.
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Bearer realm="agentyard"`)
		}
		code := codeUnauthorized
		if status == http.StatusUnauthorized {
			code = codeUnauthenticated
		}
		writeRPCError(w, status, nil, code, why)
		return
	}
	if c != nil {
		if ok, retry := s.allow(c.Name, limits); !ok {
			s.log.Warn("a2a: rate limited", "client", c.Principal(), "retry_s", int(retry.Seconds()))
			w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
			writeRPCError(w, http.StatusTooManyRequests, nil, codeServerError, fmt.Sprintf("rate limited: %s may make %d requests a minute (burst %d); retry in %s", c.Principal(), limits.RequestsPerMinute, limits.Burst, retry))
			return
		}
	}
	if card {
		s.serveCard(w, r, c, agent, perAgent)
		return
	}
	s.serveRPC(w, r, c, agent, limits)
}

// hostOK accepts a loopback Host (name or IP), with the listener's port
// when it's known.
func (s *Server) hostOK(hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port = hostport, ""
	}
	if !config.IsLoopbackHost(host) {
		return false
	}
	s.mu.Lock()
	want := s.port
	s.mu.Unlock()
	return want == "" || port == "" || port == want
}

// cors applies a2a.cors: an allowed Origin gets the CORS headers (and a
// preflight its answer); any other Origin is refused, so a web page can't
// drive the endpoint. It reports whether to go on.
func (s *Server) cors(w http.ResponseWriter, r *http.Request, a *config.A2A) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return false
		}
		return true
	}
	if !slices.Contains(a.CORS, strings.TrimSuffix(origin, "/")) {
		s.log.Warn("a2a: refused a browser request from an origin not in a2a.cors", "origin", origin)
		http.Error(w, "agentyard a2a: origin "+strconv.Quote(origin)+" isn't allowed (add it to a2a.cors in mesh.yaml)", http.StatusForbidden)
		return false
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Add("Vary", "Origin")
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, A2A-Version, A2A-Extensions, "+ClientHeader)
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	return true
}

// authenticate maps the bearer token to a client. On failure it gives
// the HTTP status and why.
func (s *Server) authenticate(r *http.Request, a *config.A2A) (*config.A2AClient, int, string) {
	auth := r.Header.Get("Authorization")
	scheme, tok, _ := strings.Cut(auth, " ")
	tok = strings.TrimSpace(tok)
	if auth == "" || !strings.EqualFold(scheme, "Bearer") || tok == "" {
		return nil, http.StatusUnauthorized, "missing bearer token: send Authorization: Bearer <token> (agentyard a2a token prints it)"
	}
	t := s.tokens(r.Context(), a)
	var match *config.A2AClient
	shared := false
	for _, c := range a.Clients {
		if own := t.clients[c.Name]; own != "" && subtle.ConstantTimeCompare([]byte(own), []byte(tok)) == 1 {
			match = c
		}
	}
	if match == nil && t.shared != "" && subtle.ConstantTimeCompare([]byte(t.shared), []byte(tok)) == 1 {
		shared = true
	}
	if match == nil && !shared {
		s.mu.Lock()
		ok, _ := s.authFail.take(s.o.Now())
		s.mu.Unlock()
		if ok {
			s.log.Warn("a2a: refused a request with a bad token", "remote", r.RemoteAddr, "path", r.URL.Path)
			if s.o.Audit != nil {
				s.o.Audit(audit.Entry{Kind: "a2a_refused", Detail: map[string]any{"why": "bad_token", "remote": r.RemoteAddr, "path": r.URL.Path}})
			}
		}
		if t.err != nil && len(t.clients) == 0 {
			return nil, http.StatusServiceUnavailable, "the endpoint's token can't be read (" + t.err.Error() + "); see agentyard a2a status"
		}
		if !ok {
			return nil, http.StatusTooManyRequests, "too many bad tokens: wait a minute"
		}
		return nil, http.StatusUnauthorized, "bad token (agentyard a2a token prints the right one)"
	}
	if match != nil {
		if name := r.Header.Get(ClientHeader); name != "" && name != match.Name {
			return nil, http.StatusForbidden, fmt.Sprintf("this token is client %s's, not %s's", match.Name, name)
		}
		return match, 0, ""
	}
	var sharers []string
	for _, c := range a.Clients {
		if c.Token == nil {
			sharers = append(sharers, c.Name)
		}
	}
	name := r.Header.Get(ClientHeader)
	switch {
	case name != "" && !slices.Contains(sharers, name):
		return nil, http.StatusForbidden, fmt.Sprintf("client %q doesn't use the endpoint token (clients that do: %s)", name, orNone(sharers))
	case name != "":
		return a.Client(name), 0, ""
	case len(sharers) == 1:
		return a.Client(sharers[0]), 0, ""
	case len(sharers) == 0:
		return nil, http.StatusForbidden, "no a2a client uses the endpoint token: add one under a2a.clients in mesh.yaml, e.g. webtool: { peers: [backend] }"
	}
	return nil, http.StatusBadRequest, fmt.Sprintf("the endpoint token is shared by clients %s: name yours with the %s header", strings.Join(sharers, ", "), ClientHeader)
}

// tokens resolves a2a's tokens, reusing them for TokenTTL while the config
// is the same.
func (s *Server) tokens(ctx context.Context, a *config.A2A) tokens {
	now := s.o.Now()
	s.mu.Lock()
	if s.tok.cfg == a && now.Sub(s.tok.at) < s.o.TokenTTL {
		t := s.tok
		s.mu.Unlock()
		return t
	}
	s.mu.Unlock()
	t := tokens{cfg: a, at: now, clients: map[string]string{}}
	var err error
	if t.shared, _, err = EnsureToken(ctx, s.o.Dir, a, s.o.Secrets); err != nil {
		t.err = err
		s.log.Warn("a2a: the endpoint token can't be read", "source", TokenSource(s.o.Dir, s.home(), a.Token), "err", err.Error())
	}
	for _, c := range a.Clients {
		if c.Token == nil {
			continue
		}
		tok, err := s.o.Secrets.Resolve(ctx, *c.Token)
		if err != nil {
			s.log.Warn("a2a: a client's token can't be read", "client", c.Principal(), "source", TokenSource(s.o.Dir, s.home(), c.Token), "err", err.Error())
			continue
		}
		t.clients[c.Name] = tok
	}
	s.mu.Lock()
	s.tok = t
	s.mu.Unlock()
	return t
}

func (s *Server) home() string {
	if m := s.o.Backend.Mesh(); m != nil {
		return m.Home
	}
	return ""
}

// allow spends one of the client's requests.
func (s *Server) allow(client string, l config.A2ALimits) (bool, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now()
	b := s.buckets[client]
	if b == nil {
		b = newBucket(l.RequestsPerMinute, l.Burst, now)
		s.buckets[client] = b
	}
	b.set(l.RequestsPerMinute, l.Burst)
	return b.take(now)
}

// openStream counts a client's stream, refusing one past max_streams.
func (s *Server) openStream(client string, max int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[client] >= max {
		return false
	}
	s.streams[client]++
	return true
}

func (s *Server) closeStream(client string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streams[client]--
}

// v03Methods are A2A 0.3's JSON-RPC names, with their 1.0 names.
var v03Methods = map[string]string{
	"message/send": "SendMessage", "message/stream": "SendStreamingMessage", "tasks/get": "GetTask",
	"tasks/cancel": "CancelTask", "tasks/resubscribe": "SubscribeToTask", "tasks/list": "ListTasks",
	"agent/getAuthenticatedExtendedCard": "GetExtendedAgentCard",
}

// serveRPC runs one JSON-RPC call through the SDK's handler, bound to the
// client and (for /agents/<name>) the agent.
func (s *Server) serveRPC(w http.ResponseWriter, r *http.Request, c *config.A2AClient, agent string, l config.A2ALimits) {
	limit := int64(l.MaxBodyKB) << 10
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.log.Warn("a2a: refused a request over the size limit", "client", c.Principal(), "limit_kb", l.MaxBodyKB)
			writeRPCError(w, http.StatusRequestEntityTooLarge, nil, codeInvalidRequest, fmt.Sprintf("request too large: the limit is %d KiB (a2a.limits.max_body_kb)", l.MaxBodyKB))
			return
		}
		writeRPCError(w, http.StatusBadRequest, nil, codeParseError, "couldn't read the request: "+err.Error())
		return
	}
	var head struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
	}
	_ = json.Unmarshal(body, &head)
	if v1, old := v03Methods[head.Method]; old || strings.HasPrefix(head.Method, "tasks/pushNotificationConfig/") {
		if v1 == "" {
			v1 = "the 1.0 method"
		}
		writeRPCError(w, http.StatusOK, head.ID, codeMethodNotFound, fmt.Sprintf("%s is an A2A 0.3 method; this endpoint speaks A2A %s JSON-RPC: use %s", head.Method, ProtocolVersion, v1))
		return
	}
	if v := r.Header.Get("A2A-Version"); v != "" && majorMinor(v) != ProtocolVersion {
		writeRPCError(w, http.StatusOK, head.ID, codeVersionNotSupported, fmt.Sprintf("A2A-Version %s isn't supported: this endpoint speaks A2A %s", v, ProtocolVersion))
		return
	}
	// Streams and blocking sends hold a connection while the task runs.
	long := head.Method == "SendStreamingMessage" || head.Method == "SubscribeToTask" || head.Method == "SendMessage"
	if long {
		if !s.openStream(c.Name, l.MaxStreams) {
			writeRPCError(w, http.StatusTooManyRequests, head.ID, codeServerError, fmt.Sprintf("%s already has %d streams or waiting calls open (a2a.limits.max_streams); use returnImmediately and GetTask, or wait for one to end", c.Principal(), l.MaxStreams))
			return
		}
		defer s.closeStream(c.Name)
	}
	s.log.Debug("a2a: call", "client", c.Principal(), "method", head.Method, "agent", agent, "bytes", len(body))
	ctx := sdklog.AttachLogger(r.Context(), s.log)
	r2 := r.Clone(ctx)
	r2.Body = io.NopCloser(bytes.NewReader(body))
	h := &rpc{s: s, client: c, agent: agent, limits: l, baseURL: s.baseURL(r)}
	a2asrv.NewJSONRPCHandler(h, a2asrv.WithTransportKeepAlive(s.o.KeepAlive)).ServeHTTP(w, r2)
}

func majorMinor(v string) string {
	parts := strings.SplitN(strings.TrimSpace(v), ".", 3)
	if len(parts) == 1 {
		return parts[0] + ".0"
	}
	return parts[0] + "." + parts[1]
}

// baseURL is how the client reached us, for the URLs in agent cards. The
// Host was checked (loopback) unless allow_remote is set.
func (s *Server) baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// JSON-RPC error codes (JSON-RPC 2.0, and A2A 1.0's).
const (
	codeParseError          = -32700
	codeInvalidRequest      = -32600
	codeMethodNotFound      = -32601
	codeServerError         = -32000
	codeVersionNotSupported = -32009
	codeUnauthenticated     = -31401
	codeUnauthorized        = -31403
)

// writeRPCError answers with a JSON-RPC error (the SDK's client reads it
// from any HTTP status).
func writeRPCError(w http.ResponseWriter, status int, id any, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": msg},
	})
}

func orNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}
