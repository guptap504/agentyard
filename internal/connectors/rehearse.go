package connectors

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/pluginindex"
)

// What an agent that writes a plugin works with. It runs where the agent
// does, and reaches nothing: no service, and nobody's sign-in.

// Checked is how a plugin's script did.
type Checked struct {
	Plugin  string   `json:"plugin"` // with the folder it's in
	OK      bool     `json:"ok"`
	Problem *Problem `json:"problem,omitempty"`
	*Connector
	Count int `json:"tool_count,omitempty"` // of a plugin among others, whose declaration is left out
}

// CheckAt checks what's at a path, as agentyard does when a plugin is added
// and shared: a script, a plugin's folder, or a folder of those such as a
// clone of the plugins repository.
func CheckAt(ctx context.Context, path string) ([]Checked, error) {
	if src, name, err := scriptAt(path); err == nil {
		out := Checked{Plugin: name}
		c, err := Load(ctx, src)
		if err == nil {
			out.Plugin = c.Name
			err = c.shareable(cmp.Or(name, c.Name))
		}
		if err != nil {
			out.Problem = problem(err)
		} else {
			short := *c
			short.Setup = "" // the agent wrote it, and it's long
			out.OK, out.Connector = true, &short
		}
		return []Checked{out}, nil
	} else if !errors.Is(err, errNoScript) {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	all, err := pluginindex.Places(root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Checked
	some := false // folders with no script are a mistake only among plugins
	for _, at := range all {
		name := at.Name
		x := Checked{Plugin: filepath.ToSlash(at.Path())}
		src, err := readScript(root, at)
		some = some || err == nil
		var c *Connector
		if err == nil {
			c, err = Load(ctx, src)
		}
		if err == nil {
			err = c.shareable(name)
		}
		if err == nil {
			err = at.Named()
		}
		if err == nil && seen[name] {
			err = errors.New("another folder has a plugin of this name")
		}
		seen[name] = true
		if err != nil {
			x.Problem = problem(err)
		} else {
			x.OK, x.Count = true, len(c.Tools)
		}
		out = append(out, x)
	}
	if !some {
		return nil, fmt.Errorf("there's no plugin in %s: one is <name>/<name>.lua", shownPath(path))
	}
	return out, nil
}

var errNoScript = errors.New("no script")

func shownPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// scriptAt is the script at a path, its own or that of the plugin's folder
// there, and the name of the folder ("" for a script that's in none of its
// name). errNoScript is a folder that's no plugin's.
func scriptAt(path string) (source, name string, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", "", err
	}
	if fi.IsDir() {
		name = filepath.Base(abs)
		abs = filepath.Join(abs, name+".lua")
		if fi, err = os.Stat(abs); err != nil {
			return "", "", errNoScript
		}
	} else if dir := filepath.Base(filepath.Dir(abs)); dir+".lua" == filepath.Base(abs) {
		name = dir
	}
	if !fi.Mode().IsRegular() || filepath.Ext(abs) != ".lua" {
		return "", "", fmt.Errorf("%s isn't a plugin: that's a .lua file, or its folder", path)
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSource+1)) // Load says that it's too long
	return string(b), name, err
}

// Answer is what the service is to say to a request.
type Answer struct {
	Method  string            // any if ""
	Address string            // any if "". A query in it has to be in the request too.
	Status  int               // 200 if 0
	Headers map[string]string // a Content-Type is guessed if there's none
	Body    string
}

// Rehearsal is how a tool did with those.
type Rehearsal struct {
	Output  string   `json:"output"` // what an agent would get
	Problem *Problem `json:"problem,omitempty"`
	Changes bool     `json:"changes_something"` // it's a tool the user may want to be asked about
	Printed []string `json:"printed,omitempty"`
	Sent    []Sent   `json:"requests"`
	Unused  []string `json:"unused_answers,omitempty"`
}

// ChatRehearsal is how a function of a plugin's chat did.
type ChatRehearsal struct {
	Gave any `json:"gave"` // what it returned
	// Fail is what it said with fail { … }.
	Fail    *ChatFail      `json:"fail,omitempty"`
	Problem *Problem       `json:"problem,omitempty"`
	Kept    map[string]any `json:"kept,omitempty"` // what keep has after it
	// What it did with the connection.
	Ready    bool     `json:"socket_ready,omitempty"`
	Every    float64  `json:"socket_every,omitempty"`
	SentText []string `json:"socket_sent,omitempty"`
	Heard    []any    `json:"heard,omitempty"`
	Printed  []string `json:"printed,omitempty"`
	Sent     []Sent   `json:"requests"`
	Unused   []string `json:"unused_answers,omitempty"`
}

// ChatFail is a fail { … } of a script.
type ChatFail struct {
	Kind string  `json:"kind,omitempty"`
	Text string  `json:"text"`
	Wait float64 `json:"wait,omitempty"`
}

// ChatTry is which function of a chat to run, and with what.
type ChatTry struct {
	Function string
	At       ChatAt
	Input    []any          // what comes after at
	Kept     map[string]any // what keep has before it
}

// Sent is a request as the service would have got it.
type Sent struct {
	Method  string            `json:"method"`
	Address string            `json:"address"`
	SignIn  bool              `json:"with_sign_in"` // the user's is on it
	Second  bool              `json:"with_second_key,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Status  int               `json:"answered,omitempty"` // 0: there was no answer for it
}

const (
	standIn    = "stand-in-for-the-sign-in" // what a rehearsal signs in with
	standIn2   = "stand-in-for-the-second-key"
	maxAnswers = 200
)

// Rehearse runs a tool of the script at path with answers in place of the
// service. Everything else is as it is for an agent.
func Rehearse(ctx context.Context, path, tool string, input json.RawMessage, answers []Answer) (*Rehearsal, error) {
	src, _, err := scriptAt(path)
	if errors.Is(err, errNoScript) {
		err = fmt.Errorf("%s isn't a plugin: give its .lua file, or its folder", shownPath(path))
	}
	if err != nil {
		return nil, err
	}
	if len(answers) > maxAnswers {
		return nil, fmt.Errorf("at most %d answers", maxAnswers)
	}
	out := &Rehearsal{Sent: []Sent{}}
	fail := func(err error) (*Rehearsal, error) { out.Problem = problem(err); return out, nil }
	c, err := Load(ctx, src)
	if err != nil {
		return fail(err)
	}
	if c.MCP != "" {
		return nil, errors.New("its tools are the MCP server's, so there's nothing of its own to try: the user can try it in the app, Connectors")
	}
	t, ok := c.Tool(tool)
	if !ok {
		var names []string
		for _, t := range c.Tools {
			names = append(names, t.Name)
		}
		return nil, fmt.Errorf("it has no tool %q: it has %s", tool, strings.Join(names, ", "))
	}
	out.Changes = t.Write
	in, err := t.arguments(input)
	if err != nil {
		return fail(err)
	}
	st := newStage(c, answers, out)
	tried := &Tried{}
	x, err := newRun(ctx, &caller{c: c, tool: t, client: &http.Client{Transport: st}, auth: standInAuth(c), secret: []string{standIn}, tried: tried})
	if err != nil {
		return nil, err
	}
	out.Output, err = x.call(src, in)
	out.Printed = tried.Printed
	if err != nil {
		out.Problem = problem(err)
	}
	out.Unused = st.unused()
	return out, nil
}

// standInAuth signs requests in with the stand-in.
func standInAuth(c *Connector) func(*http.Request) error {
	switch c.Sign.Kind {
	case SignKey:
		return func(r *http.Request) error { c.Sign.put(r, standIn); return nil }
	case SignOAuth:
		return func(r *http.Request) error { r.Header.Set("Authorization", "Bearer "+standIn); return nil }
	}
	return nil
}

func newStage(c *Connector, answers []Answer, out *Rehearsal) *stage {
	st := &stage{answers: answers, used: make([]bool, len(answers)), header: "Authorization", sign: c.Sign, out: out}
	if c.Sign.Kind == SignKey {
		st.header = c.Sign.Header
	}
	return st
}

func (s *stage) unused() (out []string) {
	for i, a := range s.answers {
		if !s.used[i] {
			out = append(out, strings.TrimSpace(cmp.Or(a.Method, "any")+" "+cmp.Or(a.Address, "address")))
		}
	}
	return out
}

// Arguments are what a chat's function gets after at, from JSON: a list, or
// the one there is. What receive gets is text.
func (t *ChatTry) Arguments(raw json.RawMessage) error {
	if raw = bytes.TrimSpace(raw); len(raw) == 0 {
		return nil
	}
	v, err := decodeJSON(raw)
	if err != nil {
		return err
	}
	l, ok := v.([]any)
	if !ok {
		l = []any{v}
	}
	if t.Function == "receive" && len(l) > 0 {
		if _, ok := l[0].(string); !ok {
			b, err := json.Marshal(l[0])
			if err != nil {
				return err
			}
			l[0] = string(b)
		}
	}
	t.Input = l
	return nil
}

// RehearseChat runs one function of the chat of the script at path, with
// answers in place of the service, and nothing at the other end of its
// connection.
func RehearseChat(ctx context.Context, path string, try ChatTry, answers []Answer) (*ChatRehearsal, error) {
	src, _, err := scriptAt(path)
	if errors.Is(err, errNoScript) {
		err = fmt.Errorf("%s isn't a plugin: give its .lua file, or its folder", shownPath(path))
	}
	if err != nil {
		return nil, err
	}
	if len(answers) > maxAnswers {
		return nil, fmt.Errorf("at most %d answers", maxAnswers)
	}
	out := &ChatRehearsal{Sent: []Sent{}}
	c, err := Load(ctx, src)
	if err != nil {
		out.Problem = problem(err)
		return out, nil
	}
	if c.Chat != ChatOwn {
		return nil, fmt.Errorf("%s has no chat { … }", c.Title)
	}
	second := ""
	if c.Second != nil {
		second = standIn2
	}
	b, err := NewBot(ctx, src, standIn, second, nil)
	if err != nil {
		return nil, err
	}
	if !b.Has(try.Function) {
		return nil, fmt.Errorf("its chat has no %q: it has %s", try.Function, strings.Join(c.chatHas, ", "))
	}
	b.At(try.At)
	for k, v := range try.Kept {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		b.kept[k] = raw
		b.size += len(k) + len(raw)
	}
	var did Rehearsal
	st := newStage(c, answers, &did)
	b.client = &http.Client{Transport: st}
	var w *wire
	if try.Function == "receive" || try.Function == "beat" {
		w = &wire{
			send: func(s string) error {
				out.SentText = append(out.SentText, clip(hideStandIn(s), maxAnswered))
				return nil
			},
			ready: func() { out.Ready = true },
			every: func(d time.Duration) { out.Every = d.Seconds() },
			hear:  func(v any) { out.Heard = append(out.Heard, v) },
		}
	}
	tried := &Tried{}
	out.Gave, err = b.try(ctx, w, tried, try.Function, try.Input...)
	out.Printed, out.Unused = tried.Printed, st.unused()
	if did.Sent != nil {
		out.Sent = did.Sent
	}
	if e, ok := errors.AsType[*ChatError](err); ok {
		out.Fail = &ChatFail{Kind: e.Kind, Text: e.Text, Wait: e.Wait.Seconds()}
	} else if err != nil {
		out.Problem = problem(err)
	}
	for k, raw := range b.kept {
		if out.Kept == nil {
			out.Kept = map[string]any{}
		}
		out.Kept[k] = json.RawMessage(raw)
	}
	return out, nil
}

func hideStandIn(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, standIn2, hidden), standIn, hidden)
}

// stage answers requests in the service's place. A script makes one at a
// time.
type stage struct {
	answers []Answer
	used    []bool
	header  string // of the sign-in
	sign    Sign
	out     *Rehearsal
}

func (s *stage) RoundTrip(r *http.Request) (*http.Response, error) {
	sent := Sent{Method: r.Method, Address: clip(strings.ReplaceAll(r.URL.String(), standIn, hidden), maxPrint), Headers: map[string]string{}}
	sent.Second = strings.HasSuffix(r.Header.Get("Authorization"), standIn2)
	// An answer's address is the one the script gives, or the one shown.
	asked, shown := *r, *r
	if before := strings.Replace(s.sign.Path, keyMark, standIn, 1); before != "" && strings.HasPrefix(r.URL.Path, before) {
		sent.SignIn = true
		u, v := *r.URL, *r.URL
		u.Path, u.RawPath = strings.TrimPrefix(u.Path, before), strings.TrimPrefix(u.EscapedPath(), before)
		v.Path, v.RawPath = strings.Replace(v.Path, standIn, hidden, 1), strings.Replace(v.EscapedPath(), standIn, url.PathEscape(hidden), 1)
		asked.URL, shown.URL = &u, &v
	} else {
		sent.SignIn = s.header != "" && strings.Contains(r.Header.Get(s.header), standIn)
	}
	for k := range r.Header {
		if k != "User-Agent" && k != "Referer" && !strings.EqualFold(k, s.header) && !(sent.Second && k == "Authorization") && (k != "Accept" || r.Header.Get(k) != "application/json") {
			sent.Headers[k] = r.Header.Get(k)
		}
	}
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			return nil, err
		}
		if sent.Body = clip(string(b), maxAnswered); !utf8.Valid(b) {
			sent.Body = fmt.Sprintf("(%d bytes that aren't text)", len(b))
		}
	}
	at := -1 // the first that wasn't used, else the last that was
	for i, a := range s.answers {
		if a.fits(&asked) || a.fits(&shown) {
			if at = i; !s.used[i] {
				break
			}
		}
	}
	if at < 0 {
		s.out.Sent = append(s.out.Sent, sent)
		return nil, fmt.Errorf("answers has none that fits %s %s", r.Method, clip(r.URL.String(), 300))
	}
	a := s.answers[at]
	s.used[at] = true
	sent.Status = cmp.Or(a.Status, http.StatusOK)
	s.out.Sent = append(s.out.Sent, sent)
	h := http.Header{}
	for _, k := range slices.Sorted(maps.Keys(a.Headers)) {
		h.Set(k, a.Headers[k])
	}
	if b := bytes.TrimSpace([]byte(a.Body)); h.Get("Content-Type") == "" && len(b) > 0 {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		if (b[0] == '{' || b[0] == '[') && json.Valid(b) {
			h.Set("Content-Type", "application/json")
		}
	}
	return &http.Response{StatusCode: sent.Status, Status: strings.TrimSpace(fmt.Sprintf("%d %s", sent.Status, http.StatusText(sent.Status))),
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: h, Body: io.NopCloser(strings.NewReader(a.Body)), ContentLength: int64(len(a.Body)), Request: r}, nil
}

func (a Answer) fits(r *http.Request) bool {
	if a.Method != "" && !strings.EqualFold(a.Method, r.Method) {
		return false
	}
	if a.Address == "" {
		return true
	}
	u, err := url.Parse(a.Address)
	if err != nil || !strings.EqualFold(u.Host, r.URL.Host) || !slices.Equal(parts(u), parts(r.URL)) {
		return false
	}
	have := r.URL.Query()
	for k, vs := range u.Query() {
		if !slices.Equal(have[k], vs) {
			return false
		}
	}
	return true
}

// parts is a path's, each unescaped: a / that's part of a name stays apart
// from one between two.
func parts(u *url.URL) []string {
	l := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	for i := range l {
		if s, err := url.PathUnescape(l[i]); err == nil {
			l[i] = s
		}
	}
	return l
}

// Check says what is wrong with it, before anything runs.
func (a Answer) Check() error {
	if a.Address != "" {
		if u, err := url.Parse(a.Address); err != nil || u.Host == "" {
			return fmt.Errorf("%q is no address: give all of it, such as https://api.example.com/items", a.Address)
		}
	}
	if a.Status != 0 && (a.Status < 200 || a.Status > 599) {
		return fmt.Errorf("%d is no status a service answers with", a.Status)
	}
	return nil
}
