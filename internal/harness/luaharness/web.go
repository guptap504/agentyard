package luaharness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	rt "github.com/arnodel/golua/runtime"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/luavm"
)

// What a script asks its service, with the login: http.get and http.post in a
// function about a login, and the requests of an agent's harness that agentyard
// answers (harness.Answer). The script says what to ask, and which header the
// login goes in; it has the login sealed, and it's put in the request here,
// which goes only to a host the script names, by https. What comes back is
// sealed too: a service can answer with a login.

const (
	askTime  = 15 * time.Second // one request of http.get and http.post
	maxAsks  = 10               // of those in a call
	maxReply = 8 << 20
)

var (
	tServe    = reflect.TypeFor[func(http.ResponseWriter, *http.Request, []byte, *http.Client)]()
	tServing  = reflect.TypeFor[func(context.Context, asked, []byte) (answer, error)]()
	tLookup   = reflect.TypeFor[func(context.Context, string) (harness.LoginMeta, error)]()
	tLookedUp = reflect.TypeFor[func(context.Context, []byte) (harness.LoginMeta, error)]()
)

// asked is a request of the agent's harness, as its script gets it. What's in
// its headers and its body stays in it.
type asked struct {
	Method, Path, Query string // the path as it's sent, escaped
	Scheme              string // the first word of its Authorization
}

// answer is what the script has done with it: an answer of its own, or the
// request passed on.
type answer struct {
	Status int
	Text   string
	Type   string // of Text ("": a plain line, as an error has)
	Pass   *pass
}

// pass is the request passed on, with its method, headers and body, and what
// it gets for an answer passed back as it comes.
type pass struct {
	URL     string
	Headers map[string]string // in the place of the request's own: a login, sealed
	Failed  string            // said when the service can't be reached
}

// serve is a harness.Answer's Serve by the function at path.
func (a *Adapter) serve(path []string, l *later) func(http.ResponseWriter, *http.Request, []byte, *http.Client) {
	ask := a.function(path, tServing, l).Interface().(func(context.Context, asked, []byte) (answer, error))
	name := strings.Join(path, ".")
	return func(w http.ResponseWriter, r *http.Request, secret []byte, client *http.Client) {
		scheme, _, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok {
			scheme = ""
		}
		ans, err := ask(context.WithValue(r.Context(), clientKey{}, client), asked{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, scheme}, secret)
		if err == nil && ans.Pass == nil && (ans.Status < 200 || ans.Status > 599) {
			err = fmt.Errorf("its status is %d", ans.Status)
		}
		switch {
		case err != nil:
			tell(a.name, name, err)
			http.Error(w, "agentyard: this couldn't be answered; the daemon's log says why", http.StatusBadGateway)
		case ans.Pass != nil:
			if err := a.passOn(w, r, ans.Pass, client); err != nil {
				tell(a.name, name, err)
			}
		case ans.Type == "":
			http.Error(w, ans.Text, ans.Status)
		default:
			w.Header().Set("Content-Type", ans.Type)
			w.WriteHeader(ans.Status)
			_, _ = io.WriteString(w, ans.Text)
		}
	}
}

// lookup is a HostLogin's Lookup by the function at path.
func (a *Adapter) lookup(path []string, l *later) func(context.Context, string) (harness.LoginMeta, error) {
	ask := a.function(path, tLookedUp, l).Interface().(func(context.Context, []byte) (harness.LoginMeta, error))
	return func(ctx context.Context, token string) (harness.LoginMeta, error) { return ask(ctx, []byte(token)) }
}

// hopHeaders belong to one connection, not the request (RFC 9110 §7.6.1), and
// Proxy-Authorization to the agent's proxy: none is passed on.
var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection",
	"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Host"}

func isHop(name string) bool {
	return slices.ContainsFunc(hopHeaders, func(h string) bool { return strings.EqualFold(h, name) })
}

// passOn sends r on to where p says, and its answer back, piece by piece as it
// comes. Its error is for the log: w has been answered.
func (a *Adapter) passOn(w http.ResponseWriter, r *http.Request, p *pass, client *http.Client) error {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, p.URL, r.Body)
	if err != nil {
		http.Error(w, "agentyard: bad request", http.StatusBadRequest)
		return nil
	}
	failed := p.Failed
	if failed == "" {
		failed = "agentyard: the service couldn't be reached from the host"
	}
	if err := a.mayAsk(req.URL); err != nil {
		http.Error(w, failed, http.StatusBadGateway)
		return err
	}
	req.ContentLength = r.ContentLength
	req.Header = r.Header.Clone()
	for _, h := range hopHeaders {
		req.Header.Del(h)
	}
	if err := setHeaders(req, p.Headers); err != nil {
		http.Error(w, failed, http.StatusBadGateway)
		return err
	}
	res, err := a.client(client, p.Headers).Do(req)
	if err != nil {
		http.Error(w, failed, http.StatusBadGateway)
		return nil
	}
	defer res.Body.Close()
	for k, v := range res.Header {
		if !isHop(k) {
			w.Header()[k] = v
		}
	}
	w.WriteHeader(res.StatusCode)
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return nil
			}
			_ = rc.Flush()
		}
		if err != nil {
			return nil
		}
	}
}

func setHeaders(req *http.Request, h map[string]string) error {
	for k, v := range h {
		if isHop(k) {
			return fmt.Errorf("the header %s isn't a script's to set", k)
		}
		req.Header.Set(k, v)
	}
	return nil
}

// mayAsk is an error when a script's request may not go to u.
func (a *Adapter) mayAsk(u *url.URL) error {
	if u.Scheme != "https" || u.Host == "" || u.User != nil {
		return errors.New("that's no https:// address")
	}
	return a.declared.within("it", []string{u.Host})
}

// client is c for a script's requests. It follows a redirect only to where the
// script may ask, and takes the headers the script set only to the same host:
// any other redirect is the answer.
func (a *Adapter) client(c *http.Client, headers map[string]string) *http.Client {
	own := *c
	own.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if a.mayAsk(req.URL) != nil {
			return http.ErrUseLastResponse
		}
		if req.URL.Host != via[0].URL.Host {
			for k := range headers {
				req.Header.Del(k)
			}
		}
		return nil
	}
	return &own
}

// clientKey has a call's http go out by another client than the adapter's.
type clientKey struct{}

var direct = &http.Client{}

// webLib is http.get(address, { headers = {…}, query = {…}, most = bytes }) and
// http.post, which takes json too: { status, body }, the body sealed, the first
// 8 MB of it or as much as most says. They raise what went wrong on the way;
// any status is an answer.
func (x *instance) webLib(lib addLib, raise func(error) error) {
	of := func(method string, may ...string) libFunc {
		return func(args []rt.Value) ([]rt.Value, error) {
			if x.call == nil || !x.call.logins {
				return nil, errors.New("http is for a function about a login: auth.host's, and an answer's serve")
			}
			if x.call.asks++; x.call.asks > maxAsks {
				return nil, fmt.Errorf("that's over %d requests in one call", maxAsks)
			}
			at, ok := arg(args, 0).TryString()
			if !ok {
				return nil, errors.New("http takes an address, which no login is part of")
			}
			u, err := url.Parse(at)
			if err != nil {
				return nil, errors.New("that's no https:// address")
			}
			if err := x.a.mayAsk(u); err != nil {
				return nil, err
			}
			o, err := x.askOptions(arg(args, 1), may)
			if err != nil {
				return nil, err
			}
			if len(o.query) > 0 {
				q := u.Query()
				for k, v := range o.query {
					q.Set(k, v)
				}
				u.RawQuery = q.Encode()
			}
			ctx, cancel := context.WithTimeout(x.call.ctx, askTime)
			defer cancel()
			var body io.Reader
			if o.body != nil {
				body = bytes.NewReader(o.body)
			}
			req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
			if err != nil {
				return nil, errors.New("that's no https:// address")
			}
			if o.body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			if err := setHeaders(req, o.headers); err != nil {
				return nil, err
			}
			client := direct
			if x.a.Client != nil {
				client = x.a.Client
			}
			if c, ok := x.call.ctx.Value(clientKey{}).(*http.Client); ok && c != nil {
				client = c
			}
			res, err := x.a.client(client, o.headers).Do(req)
			var b []byte
			if err == nil {
				defer res.Body.Close()
				b, err = io.ReadAll(io.LimitReader(res.Body, o.most))
			}
			if err != nil {
				if ue, ok := errors.AsType[*url.Error](err); ok { // without the address
					err = ue.Err
				}
				return nil, raise(fmt.Errorf("%s: %w", u.Host, err))
			}
			x.vm.R.RequireBytes(len(b))
			t := rt.NewTable()
			t.Set(rt.StringValue("status"), rt.IntValue(int64(res.StatusCode)))
			t.Set(rt.StringValue("body"), x.sealedOut(b, fromLogin)[0])
			return []rt.Value{rt.TableValue(t)}, nil
		}
	}
	lib("http", map[string]func([]rt.Value) ([]rt.Value, error){
		"get": of(http.MethodGet, "headers", "query", "most"), "post": of(http.MethodPost, "headers", "query", "most", "json"),
	})
}

type askOptions struct {
	headers, query map[string]string
	body           []byte
	most           int64
}

// askOptions are http's second argument. Only a header may have a login in it.
func (x *instance) askOptions(v rt.Value, may []string) (askOptions, error) {
	o := askOptions{most: maxReply}
	if v.IsNil() {
		return o, nil
	}
	t, ok := v.TryTable()
	if !ok {
		return o, errors.New("http's second argument is a table: { headers = { … } }")
	}
	texts := func(v rt.Value, what string, open func(*sealed) (any, error)) (map[string]string, error) {
		got, n, err := luavm.ToGoWith(v, x.hooks(open))
		x.vm.R.RequireCPU(uint64(n))
		m, ok := got.(map[string]any)
		if err == nil && !ok {
			err = errors.New("it's a table of names and texts")
		}
		if err != nil {
			return nil, fmt.Errorf("http's %s: %w", what, err)
		}
		out := map[string]string{}
		for k, v := range m {
			out[k] = luavm.Str(v)
		}
		return out, nil
	}
	shut := func(*sealed) (any, error) { return nil, errSealed }
	for k, v, ok := t.Next(rt.NilValue); ok && !k.IsNil(); k, v, ok = t.Next(k) {
		name, _ := k.TryString()
		if !slices.Contains(may, name) {
			return o, fmt.Errorf("http has no %q here: it has %s", name, strings.Join(may, ", "))
		}
		var err error
		switch name {
		case "headers":
			o.headers, err = texts(v, name, func(s *sealed) (any, error) {
				return x.call.open(s, func(from string) bool { return from == fromLogin })
			})
		case "query":
			o.query, err = texts(v, name, shut)
		case "json":
			var got any
			if got, _, err = luavm.ToGoWith(v, x.hooks(shut)); err == nil {
				o.body, err = json.Marshal(got)
			}
			x.vm.R.RequireCPU(uint64(len(o.body)))
		case "most":
			n, isInt := v.TryInt()
			if !isInt || n < 1 {
				err = errors.New("http's most is a number of bytes")
			}
			o.most = min(n, maxReply)
		}
		if err != nil {
			return o, err
		}
	}
	return o, nil
}
