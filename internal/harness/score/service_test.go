package score

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
)

// What a harness asks its service with the login: each side gets a service of
// its own, which answers as the case says and notes what it was asked.

// service answers the requests of one call: by address, or "*".
type service struct {
	pages map[string]reply
	asked []string
}

type reply struct {
	status  int
	body    string
	headers http.Header
	err     string // it can't be reached
}

type serviceKey struct{}

// madeUpService finds the service of a request by its context, so nothing
// reaches the network.
var madeUpService = &http.Client{Transport: madeUpTrip{}}

type madeUpTrip struct{}

func (madeUpTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	s, ok := r.Context().Value(serviceKey{}).(*service)
	if !ok {
		return nil, errors.New("there's no service here")
	}
	body := ""
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		body = string(b)
	}
	note := fmt.Sprintf("%s %s %d %q", r.Method, r.URL, r.ContentLength, body)
	for _, k := range slices.Sorted(maps.Keys(r.Header)) {
		note += fmt.Sprintf(" %s=%q", k, r.Header[k])
	}
	s.asked = append(s.asked, note)
	p, ok := s.pages[r.URL.String()]
	if !ok {
		p = s.pages["*"]
	}
	if p.err != "" {
		return nil, errors.New(p.err)
	}
	h := p.headers.Clone()
	if h == nil {
		h = http.Header{}
	}
	return &http.Response{StatusCode: p.status, Header: h, Body: io.NopCloser(strings.NewReader(p.body)), ContentLength: -1, Request: r}, nil
}

func (s *service) in(ctx context.Context) context.Context {
	return context.WithValue(ctx, serviceKey{}, s)
}

// request is one an agent's harness makes.
type request struct {
	method, path, query, body string
	headers                   http.Header
}

// served is a case for an Answer's Serve.
func served(name string, q request, pages map[string]reply, known string) one {
	return one{name: name, known: known, args: func() ([]any, func() any) {
		s := &service{pages: pages}
		u := &url.URL{Scheme: "https", Host: "agent.invalid", RawQuery: q.query}
		if p, err := url.PathUnescape(q.path); err == nil {
			u.Path, u.RawPath = p, q.path
		} else {
			u.Path = q.path
		}
		r := (&http.Request{Method: q.method, URL: u, Host: u.Host, Header: q.headers.Clone(), Body: io.NopCloser(strings.NewReader(q.body)), ContentLength: int64(len(q.body))}).WithContext(s.in(context.Background()))
		if r.Header == nil {
			r.Header = http.Header{}
		}
		w := httptest.NewRecorder()
		return []any{http.ResponseWriter(w), r, []byte("gho_REALmadeup0123456789abcdef"), madeUpService}, func() any {
			h := ""
			for _, k := range slices.Sorted(maps.Keys(w.Header())) {
				h += fmt.Sprintf("%s=%q ", k, w.Header()[k])
			}
			return fmt.Sprintf("%d %s%q flushed %v asked %q", w.Code, h, w.Body, w.Flushed, s.asked)
		}
	}}
}

// lookedUp is a case for a HostLogin's Lookup.
func lookedUp(name string, pages map[string]reply) one {
	return one{name: name, args: func() ([]any, func() any) {
		s := &service{pages: pages}
		return []any{s.in(context.Background()), "gho_REALmadeup0123456789abcdef"}, func() any { return fmt.Sprintf("%q", s.asked) }
	}}
}
