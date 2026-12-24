// Command mockfront plays every model provider at once, for trying the
// whole agentyard with no account: agents, their sandboxes, the swap proxy
// and the logins are all as they always are, and only the providers aren't
// themselves. It's a name server, which answers for the providers' hosts
// with this machine's address and passes the rest on, and an HTTPS server
// for those hosts with a certificate authority made here. Run it on a
// machine or container of its own (never on yours): its resolv.conf names
// 127.0.0.1 and its trust store has <dir>/ca.pem.
//
//	mockfront -dir /tmp/front -ip 172.17.0.2 -keys keys.txt -peers a,b
//
// A request without one of the keys in -keys (lines "name value", the
// fake keys of the host's logins) is refused with a 401, so a placeholder
// that isn't swapped shows. <dir>/log has a line for each request (the
// host, the path, the answer's status) and for each question to a model,
// with the key's name, never a key; <dir>/body.<name> is its last one. It answers "ping-one" with "pong one", "peers-please" with
// a2a_list_peers, "ask-<peer>" with a waiting a2a_send_task to it, a task
// "[a2a · … · task t-N]" with a2a_reply, and "refuse-<status>" with that
// status. It's in testdata so ./... doesn't build it.
package main

import (
	"bytes"
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/klauspost/compress/zstd"
)

// hosts are the providers played here; one that starts with a dot is
// every name under it.
var hosts = []string{
	"api.anthropic.com", "api.openai.com", "chatgpt.com", "api.github.com", ".githubcopilot.com",
	"generativelanguage.googleapis.com", "api.groq.com", "openrouter.ai",
	// Where a refused sign-in is renewed, which fails here.
	"platform.claude.com", "console.anthropic.com", "claude.ai", "auth.openai.com", "oauth2.googleapis.com",
}

func played(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return slices.ContainsFunc(hosts, func(h string) bool { return h == host || h[0] == '.' && strings.HasSuffix(host, h) })
}

func main() {
	dir := flag.String("dir", "", "where the CA and the log go")
	ip := flag.String("ip", "", "this machine's address, as the sandboxes reach it")
	upstream := flag.String("upstream", "8.8.8.8:53", "the name server for every other name")
	keys := flag.String("keys", "", `the logins' fake keys, lines of "name value"`)
	peers := flag.String("peers", "", "agents that ask-<peer> sends a task to, with commas")
	flag.Parse()
	b, err := os.ReadFile(*keys)
	if err != nil || *dir == "" || net.ParseIP(*ip).To4() == nil {
		log.Fatal("-dir, -ip and -keys are needed: ", err)
	}
	f := &front{names: map[string]string{}, models: map[string]*httputil.ReverseProxy{}}
	for l := range strings.Lines(string(b)) {
		if name, v, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			f.names[v] = name
		}
	}
	for _, name := range f.names { // a model each: one's turns aren't another's
		mm, err := mockmodel.Listen("127.0.0.1:0", script(name, strings.FieldsFunc(*peers, func(r rune) bool { return r == ',' })))
		if err != nil {
			log.Fatal(err)
		}
		mu, _ := url.Parse(mm.URL())
		to := httputil.NewSingleHostReverseProxy(mu)
		to.FlushInterval = -1
		f.models[name] = to
		go f.asked(name, mm, *dir)
	}
	if f.out, err = os.OpenFile(filepath.Join(*dir, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		log.Fatal(err)
	}
	certs := authority(*dir)
	go names(net.ParseIP(*ip).To4(), *upstream)
	srv := &http.Server{Addr: ":443", Handler: f, TLSConfig: &tls.Config{GetCertificate: certs, NextProtos: []string{"http/1.1"}}, TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){}}
	log.Fatal(srv.ListenAndServeTLS("", ""))
}

func script(name string, peers []string) mockmodel.Script {
	args := func(a map[string]any) map[string]any {
		if name == "agy" { // it adds this to every tool, and wants it; others refuse it
			a["toolSummary"] = "mock"
		}
		return a
	}
	var t []mockmodel.Turn
	for range 60 {
		for _, s := range []int{401, 402, 403, 429, 500} {
			t = append(t, mockmodel.Turn{Status: s, Text: fmt.Sprintf("mockfront refuses with %d", s), Match: fmt.Sprintf("refuse-%d", s)})
		}
	}
	for range 20 {
		t = append(t, mockmodel.Say("pong one").On("ping-one"),
			mockmodel.Call("a2a_list_peers", args(map[string]any{})).On("peers-please"), mockmodel.Say("peers listed").On("peers-please"))
		for _, p := range peers {
			t = append(t, mockmodel.Call("a2a_send_task", args(map[string]any{"peer": p, "message": "hello from a peer", "wait": true})).On("ask-"+p), mockmodel.Say("asked "+p).On("ask-"+p))
		}
	}
	for range 5 {
		for n := 400; n > 0; n-- { // the last one asked: a refused one before it is still in the conversation
			id := fmt.Sprintf("t-%d", n)
			t = append(t, mockmodel.Call("a2a_reply", args(map[string]any{"task_id": id, "summary": "done " + id})).On("task "+id+"]"), mockmodel.Say("replied "+id).On("task "+id+"]"))
		}
	}
	return mockmodel.Script{Turns: t, Default: mockmodel.Say("mock reply"), WebSocket: true, Models: []string{"claude-sonnet-4-5", "gpt-5.5", "gemini-3-pro"}}
}

type front struct {
	names  map[string]string                 // key → its name
	models map[string]*httputil.ReverseProxy // by the key's name
	mu     sync.Mutex
	out    *os.File
}

type status struct {
	http.ResponseWriter
	code int
}

func (s *status) WriteHeader(c int)           { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *status) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (f *front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	st := &status{ResponseWriter: w, code: 200}
	key := f.key(r)
	start := time.Now()
	f.serve(st, r, key)
	f.line(start, "%d %s %s%s key=%s", st.code, r.Method, r.Host, r.URL.Path, key)
}

func (f *front) line(at time.Time, format string, a ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fmt.Fprintf(f.out, "%s "+format+"\n", append([]any{at.Format("15:04:05")}, a...)...)
}

// asked logs what a login's model was asked, each request on a WebSocket
// too, and keeps the last request's body in dir.
func (f *front) asked(name string, mm *mockmodel.Server, dir string) {
	for seen := 0; ; time.Sleep(200 * time.Millisecond) {
		for _, q := range mm.Requests()[seen:] {
			if time.Since(q.Time) < 500*time.Millisecond {
				break // its turn may not be picked yet
			}
			seen++
			if q.Turn == mockmodel.TurnNone {
				continue
			}
			results := ""
			for _, t := range q.ToolResults {
				results += fmt.Sprintf(" result=%q", tail(t.Content, 900))
			}
			f.line(q.Time, "MODEL key=%s api=%s turn=%d tools=%d called=%s asked=%q%s", name, q.API, q.Turn, len(q.Tools), q.ToolCalled, tail(q.UserText, 90), results)
			_ = os.WriteFile(filepath.Join(dir, "body."+name), q.Body, 0o600)
		}
	}
}

func tail(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return "…" + string(r[len(r)-n:])
	}
	return s
}

// key is the name of the key r carries: "none", or "WRONG" for one that
// is no login's (a placeholder).
func (f *front) key(r *http.Request) string {
	h := r.Header
	_, bearer, _ := strings.Cut(h.Get("Authorization"), " ")
	for _, v := range []string{bearer, h.Get("X-Api-Key"), h.Get("X-Goog-Api-Key"), r.URL.Query().Get("key")} {
		if v == "" {
			continue
		}
		if n, ok := f.names[v]; ok {
			return n
		}
		return "WRONG"
	}
	return "none"
}

func (f *front) serve(w http.ResponseWriter, r *http.Request, key string) {
	js := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	if strings.HasSuffix(r.URL.Path, "/api/hello") { // Claude's look at the network
		js(200, map[string]any{"message": "hello"})
		return
	}
	if key == "WRONG" || key == "none" {
		js(401, map[string]any{"type": "error", "message": "mockfront: not a login's key", "error": map[string]any{"type": "authentication_error", "message": "mockfront: not a login's key"}})
		return
	}
	copilot := strings.HasSuffix(r.Host, ".githubcopilot.com")
	switch p := r.URL.Path; {
	case r.Host == "api.github.com" && p == "/copilot_internal/user":
		js(200, account())
	case r.Host == "api.github.com" && p == "/user":
		js(200, map[string]any{"login": "fakeuser", "id": 12345})
	case r.Host == "api.github.com":
		js(404, map[string]any{"message": "Not Found"})
	case strings.HasSuffix(p, "/wham/accounts/check"):
		id := cmp.Or(r.Header.Get("Chatgpt-Account-Id"), "11111111-2222-3333-4444-555555555555")
		js(200, map[string]any{"accounts": []any{map[string]any{"id": id, "plan_type": "plus", "structure": "personal", "workspace_backend_origin": "NO_CONSTRAINT", "account_routing_override": "NO_CONSTRAINT"}}, "account_ordering": []string{id}, "default_account_id": id})
	case strings.Contains(p, "/event_logging/"):
		js(200, map[string]any{})
	case copilot && p == "/models":
		js(200, models())
	case copilot && p == "/meta":
		js(200, map[string]any{"models": models()})
	case copilot && strings.HasSuffix(p, "/enabled"):
		js(200, map[string]any{"enabled": false})
	default:
		if r.Header.Get("Content-Encoding") == "zstd" {
			d, err := zstd.NewReader(r.Body)
			if err != nil {
				js(400, map[string]any{"message": "bad zstd"})
				return
			}
			defer d.Close()
			b, _ := io.ReadAll(d)
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
			r.Header.Del("Content-Encoding")
			r.Header.Set("Content-Length", fmt.Sprint(len(b)))
		}
		f.models[key].ServeHTTP(w, r)
	}
}

// account is copilot_internal/user's answer for an individual plan.
func account() map[string]any {
	quota := func(id string, unlimited bool, n int) map[string]any {
		return map[string]any{"entitlement": n, "overage_count": 0, "overage_permitted": false, "percent_remaining": 100,
			"quota_id": id, "quota_remaining": n, "remaining": n, "unlimited": unlimited}
	}
	return map[string]any{
		"login": "fakeuser", "id": 12345, "chat_enabled": true, "copilot_plan": "individual", "access_type_sku": "monthly_subscriber",
		"assigned_date": "2026-01-01T00:00:00Z", "can_signup_for_limited": false, "organization_login_list": []any{}, "organization_list": []any{}, "is_mcp_enabled": true,
		"endpoints":        map[string]string{"api": "https://api.individual.githubcopilot.com", "telemetry": "https://telemetry.individual.githubcopilot.com", "proxy": "https://proxy.individual.githubcopilot.com"},
		"quota_reset_date": "2027-01-01",
		"quota_snapshots":  map[string]any{"chat": quota("chat", true, 0), "completions": quota("completions", true, 0), "premium_interactions": quota("premium_interactions", false, 300)},
	}
}

// models is the Copilot API's catalog.
func models() map[string]any {
	var data []any
	for id, vendor := range map[string]string{"gpt-4.1": "Azure OpenAI", "claude-sonnet-4.6": "Anthropic"} {
		data = append(data, map[string]any{
			"id": id, "name": id, "object": "model", "vendor": vendor, "version": id, "model_picker_enabled": true, "is_chat_default": id == "gpt-4.1",
			"policy": map[string]any{"state": "enabled", "terms": ""}, "supported_endpoints": []string{"/chat/completions"},
			"capabilities": map[string]any{"family": id, "type": "chat", "object": "model_capabilities", "tokenizer": "o200k_base",
				"limits":   map[string]any{"max_context_window_tokens": 128000, "max_output_tokens": 16000, "max_prompt_tokens": 100000},
				"supports": map[string]any{"streaming": true, "tool_calls": true, "parallel_tool_calls": true}},
			"billing": map[string]any{"is_premium": false, "multiplier": 0},
		})
	}
	return map[string]any{"data": data, "object": "list"}
}

// authority makes a CA in dir, or takes the one there (so that what
// trusts it goes on after a restart), and gives each host a certificate
// as it's asked for.
func authority(dir string) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	certFile, keyFile := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key")
	if _, err := os.Stat(keyFile); err != nil {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		ca := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "mockfront"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(240 * time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
		if err != nil {
			log.Fatal(err)
		}
		k, _ := x509.MarshalPKCS8PrivateKey(key)
		if err := errors.Join(os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644),
			os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}), 0o600)); err != nil {
			log.Fatal(err)
		}
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		log.Fatal(err)
	}
	ca, key := pair.Leaf, pair.PrivateKey.(*ecdsa.PrivateKey)
	var mu sync.Mutex
	made := map[string]*tls.Certificate{}
	return func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if !played(h.ServerName) {
			return nil, fmt.Errorf("%q isn't played here", h.ServerName)
		}
		mu.Lock()
		defer mu.Unlock()
		if c := made[h.ServerName]; c != nil {
			return c, nil
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: h.ServerName}, DNSNames: []string{h.ServerName}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
		if err != nil {
			return nil, err
		}
		c := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
		made[h.ServerName] = c
		return c, nil
	}
}

// names answers DNS on :53 for the hosts played, and passes every other
// question on.
func names(ip net.IP, upstream string) {
	pc, err := net.ListenPacket("udp", ":53")
	if err != nil {
		log.Fatal(err)
	}
	for {
		buf := make([]byte, 1500)
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			q := buf[:n]
			if a := answer(q, ip); a != nil {
				_, _ = pc.WriteTo(a, from)
				return
			}
			c, err := net.DialTimeout("udp", upstream, 3*time.Second)
			if err != nil {
				return
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.Write(q); err != nil {
				return
			}
			b := make([]byte, 4096)
			if n, err := c.Read(b); err == nil {
				_, _ = pc.WriteTo(b[:n], from)
			}
		}()
	}
}

// answer is the reply to q when it asks for a host played here: ip for an
// A question, nothing for any other. nil: not ours.
func answer(q []byte, ip net.IP) []byte {
	if len(q) < 17 {
		return nil
	}
	var labels []string
	i := 12
	for i < len(q) && q[i] != 0 {
		l := int(q[i])
		if l > 63 || i+1+l > len(q) {
			return nil
		}
		labels = append(labels, string(q[i+1:i+1+l]))
		i += 1 + l
	}
	if i+5 > len(q) || !played(strings.Join(labels, ".")) {
		return nil
	}
	a := slices.Clone(q[:i+5])
	a[2], a[3] = 0x81, 0x80 // an answer, recursion available
	copy(a[4:12], []byte{0, 1, 0, 0, 0, 0, 0, 0})
	if q[i+1] == 0 && q[i+2] == 1 { // A
		a[7] = 1
		a = append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 30, 0, 4)
		a = append(a, ip...)
	}
	return a
}
