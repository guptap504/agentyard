package browser

import (
	"cmp"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// The history: the pages that the user opened, in any agent's browser, as
// they share their cookies and sign-ins; one with a profile of its own has its
// own history too. What's typed in the address field is completed from it. An
// agent's own pages aren't in it, and no tool reads it.

const (
	maxHistory  = 5000 // pages; those of least use go first
	maxVisited  = 2 << 10
	maxSuggests = 8
)

// visited is a page of it.
type visited struct {
	URL    string `json:"url"`
	Title  string `json:"title,omitempty"`
	Last   int64  `json:"last"` // Unix, in seconds
	Visits int    `json:"visits"`
	Typed  bool   `json:"typed,omitempty"` // the user typed it, or chose it as they did

	scheme string // "https"
	addr   string // what's after "://", the host as it's read: münchen.de
	host   int    // how much of addr is the host
	words  string // what a search looks in, in small letters: addr and the title
}

type savedHistory struct {
	Pages []*visited `json:"pages"`
}

// history is the main thread's.
type history struct {
	b       *browser
	profile string              // that it goes with, "" the shared one
	pages   map[string]*visited // by address
	changed *ui.Signal[int]
	version int  // of its file
	dirty   bool // it's not as its file has it
	due     bool // it's to be written soon
}

// past is the history that goes with a profile, read when it's first needed.
func (b *browser) past(profile string) *history {
	if h := b.been[profile]; h != nil {
		return h
	}
	h := &history{b: b, profile: profile, pages: map[string]*visited{}, changed: ui.NewSignal(0)}
	b.been[profile] = h
	for _, v := range b.files.history(profile).Pages {
		if v == nil || !v.read() {
			continue
		}
		v.Title, v.Visits = calm(v.Title), min(max(1, v.Visits), math.MaxInt32)
		if now := b.clock.now().Unix(); v.Last > now { // the clock was wrong
			v.Last = now
		}
		h.pages[v.URL] = v
	}
	h.trim()
	return h
}

// past is the history that the agent's browser adds to and suggests from.
func (s *tabs) past() *history { return s.b.past(s.b.a.BrowserProfile(s.agent)) }

// read takes the address apart; false for one that isn't kept: not the web's,
// a page written into its address, or one with a name and password.
func (v *visited) read() bool {
	if len(v.URL) > maxVisited || !web(v.URL) || !utf8.ValidString(v.URL) || kit.Calm(v.URL) != v.URL {
		return false
	}
	u, err := url.Parse(v.URL)
	if err != nil || u.User != nil {
		return false
	}
	v.scheme = strings.ToLower(u.Scheme)
	_, rest, _ := strings.Cut(v.URL, "://")
	if !strings.HasPrefix(rest, u.Host) { // written in a way that Chromium doesn't
		return false
	}
	host := readable(u.Host)
	v.addr, v.host = host+rest[len(u.Host):], len(host)
	v.index()
	return true
}

func (v *visited) index() {
	addr := v.addr
	if plain, err := url.PathUnescape(addr); err == nil && utf8.ValidString(plain) {
		addr = plain
	}
	v.words = strings.ToLower(strings.TrimPrefix(addr, www) + "\n" + v.Title)
}

const www = "www."

// score is how likely the user wants it again: often, and lately.
func (v *visited) score(now time.Time) float64 {
	weeks := max(0, float64(now.Unix()-v.Last)) / (7 * 24 * 3600)
	return float64(v.Visits) / (1 + weeks)
}

// note takes where a tab is. A page counts once it's there: loaded, under the
// address where a redirect ended. One that changes its address without
// another title is the same page, as a map that's dragged.
func (t *tab) note(at app.PageState) {
	if t.proxy != "" || at.URL == "" {
		return
	}
	if at.Loading {
		t.went = true
		return
	}
	if at.Error != "" {
		t.typed, t.went = false, false
		return
	}
	name := at.Title
	if name == "" { // nothing came: it was stopped, or is a download
		return
	}
	h := t.s.past()
	switch {
	case at.URL == t.noted.URL: // it loaded again, was left for a download, or has another title
		if v := h.pages[at.URL]; v != nil && v.Title != name {
			v.Title, h.dirty = name, true // it's written with the next page, as a title may be a clock
			v.index()
		}
		t.noted.Title, t.typed, t.went = name, t.typed && !t.went, false
		return
	case !t.went && name == t.noted.Title && site(at.URL) == site(t.noted.URL):
		return
	}
	h.add(at.URL, name, t.typed)
	t.noted, t.typed, t.went = at, false, false
}

func (h *history) add(to, title string, typed bool) {
	v := h.pages[to]
	if v == nil {
		if v = (&visited{URL: to}); !v.read() {
			return
		}
		h.pages[to] = v
	}
	v.Visits, v.Last, v.Title, v.Typed = min(v.Visits+1, math.MaxInt32), h.b.clock.now().Unix(), title, v.Typed || typed
	v.index()
	if len(h.pages) > maxHistory+maxHistory/10 { // not at every page
		h.trim()
	}
	h.save()
}

func (h *history) trim() {
	if len(h.pages) <= maxHistory {
		return
	}
	for _, v := range h.best(func(*visited) float64 { return 1 })[maxHistory:] {
		delete(h.pages, v.URL)
	}
}

// remove forgets a page; clear, all of them.
func (h *history) remove(url string) {
	if h.pages[url] != nil {
		delete(h.pages, url)
		h.save()
	}
}

func (h *history) clear() {
	clear(h.pages)
	h.save()
}

// best are the pages that weigh gives more than 0, the best first.
func (h *history) best(weigh func(*visited) float64) []*visited {
	type hit struct {
		v *visited
		n float64
	}
	now := h.b.clock.now()
	var hits []hit
	for _, v := range h.pages {
		if n := weigh(v); n > 0 {
			hits = append(hits, hit{v, n * v.score(now)})
		}
	}
	slices.SortFunc(hits, func(x, y hit) int {
		return cmp.Or(cmp.Compare(y.n, x.n), cmp.Compare(y.v.Last, x.v.Last), cmp.Compare(len(x.v.URL), len(y.v.URL)), strings.Compare(x.v.URL, y.v.URL))
	})
	out := make([]*visited, len(hits))
	for i, x := range hits {
		out[i] = x.v
	}
	return out
}

// find is what has every word that's typed in its address or title.
func (h *history) find(typed string) []*visited {
	words := strings.Fields(strings.ToLower(typed))
	for i, w := range words {
		for _, s := range []string{"https://", "http://"} {
			w = strings.TrimPrefix(w, s)
		}
		words[i] = strings.TrimPrefix(w, www)
	}
	return h.best(func(v *visited) float64 {
		n := 1.0
		for _, w := range words {
			i := strings.Index(v.words, w)
			switch {
			case i < 0:
				return 0
			case i == 0:
				n *= 16
			case starts(v.words, w, i):
				n *= 4
			}
		}
		return n
	})
}

// starts says that w is in text where a word begins; at is where it's first.
func starts(text, w string, at int) bool {
	for {
		before, _ := utf8.DecodeLastRuneInString(text[:at])
		if !unicode.IsLetter(before) && !unicode.IsDigit(before) {
			return true
		}
		_, n := utf8.DecodeRuneInString(text[at:])
		next := strings.Index(text[at+n:], w)
		if next < 0 || w == "" {
			return false
		}
		at += n + next
	}
}

// completion is how what's typed goes on: with rest, to be the address to.
type completion struct{ rest, to string }

// complete finds it, for the start of an address: first a site, one that the
// user typed before or came to again, so that a search for a word doesn't end
// at a page seen once; and after the site's name a page of it. An address
// that's a page already doesn't go on.
func (h *history) complete(typed string) completion {
	q, scheme := typed, ""
	if before, after, ok := strings.Cut(typed, "://"); ok {
		q, scheme = after, strings.ToLower(before)
	}
	if q == "" || strings.ContainsFunc(typed, unicode.IsSpace) {
		return completion{}
	}
	fits := func(v *visited) (rest string, ok bool) {
		if scheme != "" {
			if scheme != v.scheme {
				return "", false
			}
			return after(v.addr, q)
		}
		if rest, ok = after(strings.TrimPrefix(v.addr, www), q); !ok && len(q) > len(www) {
			rest, ok = after(v.addr, q)
		}
		return rest, ok
	}
	if i := strings.IndexAny(q, "/?#"); i >= 0 {
		whole := i == len(q)-1
		found := h.best(func(v *visited) float64 {
			rest, ok := fits(v)
			if whole = whole || ok && rest == ""; ok && (v.Typed || v.Visits > 1) {
				return 1
			}
			return 0
		})
		if whole || len(found) == 0 {
			return completion{}
		}
		rest, _ := fits(found[0])
		return completion{rest, found[0].URL}
	}
	type place struct {
		score  float64
		visits int
		typed  bool
		top    float64
		c      completion
	}
	now := h.b.clock.now()
	hosts := map[string]*place{}
	for _, v := range h.pages {
		rest, ok := fits(v)
		path := len(v.addr) - v.host
		if !ok || len(rest) <= path { // the name is typed whole
			continue
		}
		rest = rest[:len(rest)-path]
		p := hosts[rest]
		if p == nil {
			p = &place{}
			hosts[rest] = p
		}
		n := v.score(now)
		p.score, p.visits, p.typed = p.score+n, p.visits+v.Visits, p.typed || v.Typed
		if n > p.top || n == p.top && v.URL < p.c.to {
			root, _, _ := strings.Cut(v.URL[len(v.scheme)+3:], "/")
			root, _, _ = strings.Cut(root, "?")
			root, _, _ = strings.Cut(root, "#")
			p.top, p.c = n, completion{rest, v.scheme + "://" + root + "/"}
		}
	}
	var best *place
	for _, p := range hosts {
		if !p.typed && p.visits < 2 && !strings.ContainsAny(q, ".:") {
			continue
		}
		if best == nil || p.score > best.score || p.score == best.score && p.c.rest < best.c.rest {
			best = p
		}
	}
	if best == nil {
		return completion{}
	}
	return best.c
}

// after is what follows q in text, whose letters may be large or small.
func after(text, q string) (string, bool) {
	for _, r := range q {
		x, n := utf8.DecodeRuneInString(text)
		if n == 0 || x != r && unicode.ToLower(x) != unicode.ToLower(r) {
			return "", false
		}
		text = text[n:]
	}
	return text, true
}

// ---- its file

// save has it written soon.
func (h *history) save() {
	h.changed.Set(h.changed.Peek() + 1)
	h.dirty = true
	if h.due || h.b.ended {
		return
	}
	h.due = true
	h.b.clock.after(saveAfter, func() {
		h.b.a.Post(func() {
			h.due = false
			h.write(false)
		})
	})
}

// write writes it, now if the app ends.
func (h *history) write(now bool) {
	if !h.dirty {
		return
	}
	h.dirty = false
	h.version++
	n, f := h.version, h.b.files
	v := savedHistory{}
	for _, x := range h.best(func(*visited) float64 { return 1 }) {
		c := *x
		v.Pages = append(v.Pages, &c)
	}
	put := func() error { return f.keep(h.profile, n, v) }
	if now {
		_ = put() // nobody is left to tell
		return
	}
	h.b.a.Act("Keeping the browser's history", put)
}

// readable is a host as people write it: Chromium gives münchen.de as
// xn--mnchen-3ya.de.
func readable(host string) string {
	if !strings.Contains(host, "xn--") {
		return host
	}
	parts := strings.Split(host, ".")
	for i, x := range parts {
		name, port, has := strings.Cut(x, ":")
		if code, ok := strings.CutPrefix(name, "xn--"); ok {
			if plain, ok := unpuny(code); ok {
				if parts[i] = plain; has {
					parts[i] += ":" + port
				}
			}
		}
	}
	return strings.Join(parts, ".")
}

// unpuny decodes Punycode (RFC 3492), which writes any letters with a to z,
// 0 to 9 and -. False for what isn't it, or has no letters.
func unpuny(code string) (string, bool) {
	const base, tMin, tMax, skew, damp = 36, 1, 26, 38, 700
	var out []rune
	if i := strings.LastIndexByte(code, '-'); i >= 0 {
		out, code = []rune(code[:i]), code[i+1:]
	}
	n, at, bias := 128, 0, 72
	for first := true; code != ""; first = false {
		was, w := at, 1
		for k := base; ; k += base {
			if code == "" {
				return "", false
			}
			d := 0
			switch c := code[0]; {
			case c >= 'a' && c <= 'z':
				d = int(c - 'a')
			case c >= '0' && c <= '9':
				d = int(c-'0') + 26
			default:
				return "", false
			}
			code = code[1:]
			if at += d * w; at > math.MaxInt32 {
				return "", false
			}
			t := min(max(k-bias, tMin), tMax)
			if d < t {
				break
			}
			if w *= base - t; w > math.MaxInt32 {
				return "", false
			}
		}
		long := len(out) + 1
		by := (at - was) / 2
		if first {
			by = (at - was) / damp
		}
		by += by / long
		k := 0
		for ; by > (base-tMin)*tMax/2; k += base {
			by /= base - tMin
		}
		bias = k + (base-tMin+1)*by/(by+skew)
		n += at / long
		at %= long
		if r := rune(n); n > unicode.MaxRune || !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && r != '·' && r != '・' {
			return "", false
		}
		out = slices.Insert(out, at, rune(n))
		at++
	}
	return string(out), len(out) > 0
}
