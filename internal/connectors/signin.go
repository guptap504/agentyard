package connectors

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/guptap504/agentyard/internal/sys"
)

// held is what's kept of the user's sign-in to one service: a file only they
// can read, with agentyard's other secrets. No agent, script or answer has
// anything of it.
type held struct {
	// For is what it was given for (signedFor): a script that names other
	// hosts by now doesn't get it.
	For string `json:"for"`

	Key    string `json:"key,omitempty"`
	Second string `json:"second,omitempty"` // a chat's (Connector.Second)

	ClientID     string        `json:"client_id,omitempty"`
	ClientSecret string        `json:"client_secret,omitempty"`
	Own          bool          `json:"own,omitempty"`    // agentyard registered it, as the user signed in
	Method       string        `json:"method,omitempty"` // how the service wants to know that app
	Tok          *oauth2.Token `json:"token,omitempty"`
	// Ended: the service took the sign-in back.
	Ended bool `json:"ended,omitempty"`
}

func (h held) in() bool { return h.Key != "" || h.Tok != nil }

// signedFor names where a connector's sign-in goes.
func signedFor(c *Connector) string {
	to := []any{c.Hosts, c.Sign.Kind, c.Sign.Header, c.Sign.Authorize, c.Sign.Token, c.Sign.Scopes}
	if c.Sign.Path != "" {
		to = append(to, c.Sign.Path)
	}
	b, _ := json.Marshal(to)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func (s *Set) secretFile(id string) string {
	return filepath.Join(s.home, "secrets", "connector-"+id+".json")
}

// held reads the sign-in of the connector id, whose plugin is c; the zero one
// when there's none for it.
func (s *Set) held(id string, c *Connector) held {
	var h held
	if id == "" {
		return h
	}
	b, err := sys.ReadAtomic(s.secretFile(id))
	if err != nil || json.Unmarshal(b, &h) != nil {
		return held{}
	}
	if h.For != signedFor(c) {
		return held{}
	}
	return h
}

func (s *Set) hold(id string, c *Connector, h held) error {
	h.For = signedFor(c)
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(s.home, "secrets"), 0o700); err != nil {
		return err
	}
	return sys.WriteAtomic(s.secretFile(id), b, 0o600)
}

// with is a connector and its plugin.
func (s *Set) with(id string) (made, *Connector, error) {
	m, err := s.find(id)
	if err != nil {
		return m, nil, err
	}
	c, err := s.get(m.Plugin)
	return m, c, err
}

// SetKey keeps the user's key for a connector, and the one its chat needs
// besides: "" leaves the chat without.
func (s *Set) SetKey(id, key, second string) error {
	_, c, err := s.with(id)
	if err != nil {
		return err
	}
	if c.Sign.Kind != SignKey {
		return fmt.Errorf("%s takes no key", c.Title)
	}
	key, second = strings.TrimSpace(key), strings.TrimSpace(second)
	if key == "" {
		return errors.New("paste the key")
	}
	if second != "" && c.Second == nil {
		return fmt.Errorf("%s takes one key", c.Title)
	}
	if strings.ContainsFunc(key+second, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return errors.New("that's no key: it has a space, a line break or another character that no key has")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hold(id, c, held{Key: key, Second: second})
}

// signing is a sign-in that waits for the user's browser.
type signing struct {
	stop context.CancelFunc
	err  string // what the last one ended with
	busy bool
}

const signInFor = 10 * time.Minute

// SignIn starts signing in with the user's own app at the service, and gives
// the address for their browser. It comes back to this computer, and Info
// says how it went. client and secret "" are those of the last time.
func (s *Set) SignIn(id, client, secret string) (string, error) {
	m, c, err := s.with(id)
	if err != nil {
		return "", err
	}
	if c.Sign.Kind != SignOAuth {
		return "", fmt.Errorf("%s has no sign-in of this kind", c.Title)
	}
	client, secret = strings.TrimSpace(client), strings.TrimSpace(secret)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	started := false
	defer func() {
		if !started {
			ln.Close()
		}
	}()
	back := "http://" + ln.Addr().String()
	s.mu.Lock()
	h := s.held(id, c)
	s.mu.Unlock()
	own, method := false, ""
	if c.Sign.Register != "" && client == "" && (h.ClientID == "" || h.Own) {
		// Anew each time: it's for this address, and the port is another.
		if client, secret, method, err = s.register(c, back); err != nil {
			return "", err
		}
		own = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h = s.held(id, c)
	if client != "" {
		if client != h.ClientID {
			h.Tok = nil // another app's
		}
		h.ClientID, h.ClientSecret, h.Own, h.Method = client, secret, own, method
		if err := s.hold(id, c, h); err != nil { // so a second try needn't ask for it
			return "", err
		}
	}
	if h.ClientID == "" {
		return "", errors.New("the app's client ID is missing")
	}
	if at := s.signing[id]; at != nil && at.stop != nil {
		at.stop()
	}
	started = true
	conf := oauthConf(c, h)
	conf.RedirectURL = back
	ctx, stop := context.WithTimeout(context.WithValue(context.Background(), oauth2.HTTPClient, s.client), signInFor)
	at := &signing{stop: stop, busy: true}
	s.signing[id] = at
	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}
	for _, k := range sortedKeys(c.Sign.Params) {
		opts = append(opts, oauth2.SetAuthURLParam(k, c.Sign.Params[k]))
	}

	who := called(m.Name, c.Title)
	done := make(chan error, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/" || q.Get("state") != state {
			http.NotFound(w, r) // not the answer to what we asked
			return
		}
		err := func() error {
			if e := q.Get("error"); e != "" {
				if e == "access_denied" {
					return errors.New("you said no to it, or this account isn't allowed to use the app")
				}
				return fmt.Errorf("%s said %q", c.Title, clip(oneLine(e+" "+q.Get("error_description")), 200))
			}
			opts := []oauth2.AuthCodeOption{oauth2.VerifierOption(verifier)}
			if r := c.Sign.Params["resource"]; r != "" { // both want it
				opts = append(opts, oauth2.SetAuthURLParam("resource", r))
			}
			tok, err := conf.Exchange(ctx, q.Get("code"), opts...)
			if err != nil {
				return errors.New(oauthSays(err))
			}
			if err := granted(c, tok); err != nil {
				return err
			}
			h.Tok, h.Ended = tok, false
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.signing[id] != at {
				return errors.New("it was cancelled")
			}
			return s.hold(id, c, h)
		}()
		title, text := "Signed in", "agentyard can use "+who+" now. You can close this page."
		if err != nil {
			title, text = "Not signed in", "agentyard couldn't sign in to "+who+": "+err.Error()+". Go back to agentyard to try again."
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Referrer-Policy", "no-referrer")
		fmt.Fprintf(w, `<!doctype html><meta name="viewport" content="width=device-width"><meta name="color-scheme" content="light dark"><title>%s</title><body style="font:16px system-ui;max-width:32em;margin:20vh auto;padding:0 1em"><h1 style="font-size:1.4em">%s</h1><p>%s</p>`,
			title, title, html.EscapeString(text))
		select {
		case done <- err:
		default:
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		var err error
		select {
		case err = <-done:
		case <-ctx.Done():
			err = errors.New("nothing came back from the browser")
		}
		if err == nil && c.MCP != "" {
			ctx, cancel := context.WithTimeout(context.Background(), listFor)
			_ = s.Refresh(ctx, id) // the list says how it went
			cancel()
		}
		end, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(end) // the page is on its way
		cancel()
		_ = srv.Close()
		stop()
		s.mu.Lock()
		at.busy, at.stop = false, nil
		if err != nil {
			at.err = err.Error()
		}
		s.mu.Unlock()
	}()
	return conf.AuthCodeURL(state, opts...), nil
}

// granted checks that the user left nothing unticked that the connector
// needs.
func granted(c *Connector, tok *oauth2.Token) error {
	got, _ := tok.Extra("scope").(string)
	if !c.Sign.Google || got == "" || c.MCP != "" { // a server does what it can with what it got
		return nil
	}
	have := strings.Fields(got)
	for _, sc := range c.Sign.Scopes {
		if !slices.Contains(have, sc) {
			return fmt.Errorf("it needs all of what it asked for: sign in again and tick every box (%s is missing)", sc[strings.LastIndexByte(sc, '/')+1:])
		}
	}
	return nil
}

// register makes agentyard an app of its own at a service that lets it.
func (s *Set) register(c *Connector, back string) (client, secret, method string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), listFor)
	defer cancel()
	r, err := oauthex.RegisterClient(ctx, c.Sign.Register, &oauthex.ClientRegistrationMetadata{ClientName: "agentyard", ClientURI: "https://github.com/guptap504/agentyard", ApplicationType: "native",
		RedirectURIs: []string{back}, GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"}, TokenEndpointAuthMethod: "none", Scope: strings.Join(c.Sign.Scopes, " ")}, s.client)
	if err != nil {
		return "", "", "", fmt.Errorf("%s didn't let agentyard register itself: %s. Make an app there, and give its client ID", c.Title, clip(oneLine(err.Error()), 300))
	}
	return r.ClientID, r.ClientSecret, r.TokenEndpointAuthMethod, nil
}

// resourced adds the resource that a service's tokens are for to what's asked
// of it as they're renewed.
type resourced struct {
	to       http.RoundTripper
	resource string
}

func (r resourced) RoundTrip(q *http.Request) (*http.Response, error) {
	if q.Method != http.MethodPost || q.Body == nil {
		return r.to.RoundTrip(q)
	}
	b, err := io.ReadAll(q.Body)
	q.Body.Close()
	if err != nil {
		return nil, err
	}
	b = append(b, "&resource="+url.QueryEscape(r.resource)...)
	q = q.Clone(q.Context())
	q.Body, q.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	q.GetBody = nil
	return r.to.RoundTrip(q)
}

func oauthConf(c *Connector, h held) *oauth2.Config {
	style := oauth2.AuthStyleAutoDetect
	switch {
	case h.Method == "client_secret_basic":
		style = oauth2.AuthStyleInHeader
	case h.Method != "" || h.ClientSecret == "":
		style = oauth2.AuthStyleInParams
	}
	return &oauth2.Config{ClientID: h.ClientID, ClientSecret: h.ClientSecret, Scopes: c.Sign.Scopes,
		Endpoint: oauth2.Endpoint{AuthURL: c.Sign.Authorize, TokenURL: c.Sign.Token, AuthStyle: style}}
}

// oauthSays is what a service said was wrong, without what was sent to it.
func oauthSays(err error) string {
	if re, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		return clip(oneLine(strings.TrimSpace(re.ErrorCode+" "+re.ErrorDescription)+" (HTTP "+re.Response.Status+")"), 300)
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err.Error()
	}
	return clip(oneLine(err.Error()), 300)
}

// SignOut forgets a sign-in, and stops one that's under way. The service may
// still list agentyard as allowed.
func (s *Set) SignOut(id string) error {
	if _, err := s.find(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if at := s.signing[id]; at != nil && at.stop != nil {
		at.stop()
	}
	delete(s.signing, id)
	if err := sys.Remove(s.secretFile(id)); err != nil {
		return err
	}
	return nil
}

// sign gives what adds the sign-in of the connector id, named who, to its
// plugin c's requests, and the texts no answer may have in it.
func (s *Set) sign(ctx context.Context, id, who string, c *Connector) (func(*http.Request) error, []string, error) {
	if c.Sign.Kind == SignNone {
		return nil, nil, nil
	}
	s.renew.Lock()
	defer s.renew.Unlock() // one at a time: a service may take each refresh token once
	h := s.held(id, c)
	// keep writes what became of the sign-in, unless the user signed out, or
	// in again, meanwhile.
	keep := func(was *oauth2.Token) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if now := s.held(id, c); now.Tok == nil || now.Tok.RefreshToken != was.RefreshToken {
			return errors.New("the sign-in changed just now: try again")
		}
		return s.hold(id, c, h)
	}
	switch {
	case h.Ended:
		return nil, nil, fmt.Errorf("%s ended the user's sign-in: they need to sign in again, in agentyard, Connectors", who)
	case !h.in():
		return nil, nil, fmt.Errorf("the user isn't signed in to %s: they can, in agentyard, Connectors", who)
	case h.Key != "":
		return func(r *http.Request) error { c.Sign.put(r, h.Key); return nil }, []string{h.Key}, nil
	}
	if !h.Tok.Valid() {
		client := s.client
		if r := c.Sign.Params["resource"]; r != "" {
			client = &http.Client{Transport: resourced{cmp.Or[http.RoundTripper](s.client.Transport, http.DefaultTransport), r}}
		}
		ctx, cancel := context.WithTimeout(context.WithValue(ctx, oauth2.HTTPClient, client), oneRequest)
		defer cancel()
		was := h.Tok
		tok, err := oauthConf(c, h).TokenSource(ctx, was).Token()
		if err != nil {
			var re *oauth2.RetrieveError
			if was.RefreshToken == "" || errors.As(err, &re) && (re.ErrorCode == "invalid_grant" || re.ErrorCode == "unauthorized_client" || re.ErrorCode == "invalid_client") {
				h.Tok, h.Ended = nil, true
				_ = keep(was)
				return nil, nil, fmt.Errorf("%s ended the user's sign-in: they need to sign in again, in agentyard, Connectors", who)
			}
			return nil, nil, fmt.Errorf("signing in to %s: %s", who, oauthSays(err))
		}
		h.Tok = tok
		if err := keep(was); err != nil {
			return nil, nil, err
		}
	}
	tok := h.Tok
	return func(r *http.Request) error { tok.SetAuthHeader(r); return nil }, []string{tok.AccessToken, tok.RefreshToken, h.ClientSecret}, nil
}
