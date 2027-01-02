package projectfs

// Search finds a text in a project's files: the app's "Find in Files". Like
// the rest of the package it's the user's, never an agent's.
//
// What bounds it, whatever the project and the query:
//
//   - MaxMatches lines are returned, the first in the files' order, and More
//     says that there are others. The search ends as soon as it has them.
//   - A file over MaxEncoded isn't searched: the editor couldn't open it.
//     One at a time of those over a megabyte is in memory.
//   - A file with a NUL byte is taken for binary and passed over, as the
//     editor does.
//   - A link is never followed, in the project or out of it: what it leads to
//     in the project is found under its own name, and nothing outside is
//     read (the files are opened through an os.Root of the folder).
//   - A line's text comes back cut to MaxLineText around the match.
//   - A regular expression is Go's (RE2): its time grows with the text and
//     with its own size, never faster. Its program is at most maxProgram
//     instructions and it looks at the first maxRegexpLine bytes of a line,
//     so the worst of them is through with a line in a fraction of a second.
//   - SearchTime in all; then what was found in the files searched so far
//     comes back, with Part set.
//   - The context ends it between two files or two lines.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxMatches is the most lines a search returns.
	MaxMatches = 300
	// MaxLineText is the most of a line that comes back, in bytes of the file.
	MaxLineText = 240
	// MaxQuery is the longest text searched for, in bytes.
	MaxQuery = 1000
	// SearchTime is how long a search may take.
	SearchTime = 10 * time.Second

	maxProgram    = 1000     // a regular expression's instructions
	maxRegexpLine = 16 << 10 // how far into a line one looks
	smallFile     = 1 << 20  // above it, one file at a time is in memory
	lineLead      = 40       // what's kept before a match far into a long line
)

// Query is a text to find. Capitals count only if Text has one ("smart
// case"), or always with Case. Without them ASCII's letters find ASCII's
// capitals; letters beyond it, and those of a regular expression, find theirs
// by Unicode's rules (where ſ is an s, too).
type Query struct {
	Text   string `json:"text"`
	Case   bool   `json:"case,omitempty"`   // capitals and small letters differ
	Word   bool   `json:"word,omitempty"`   // whole words only: no letter, digit or _ on either side
	Regexp bool   `json:"regexp,omitempty"` // Text is a regular expression (Go's syntax), matched within a line
}

// Short says that there's too little to search for: nothing, blanks, or one
// character of ASCII that isn't a whole word. One letter is on nearly every
// line, so its answer is always "more than MaxMatches" from the first files,
// and it's what the first key of every search would ask; as a whole word (a
// variable named i) it's a search like another.
func (q Query) Short() bool {
	return strings.TrimSpace(q.Text) == "" || len(q.Text) < 2 && !q.Word
}

// Match is a line that has the text.
type Match struct {
	Path string `json:"path"` // in the folder, with forward slashes
	Line int    `json:"line"` // from 1
	// Col is where the match starts in the line and Len how long it is, in
	// bytes (after a byte order mark, which the editor leaves out too).
	Col int `json:"col"`
	Len int `json:"len"`
	// Text is the line without its end, or MaxLineText of it around the
	// match with … where it's cut; a byte that isn't UTF-8 is U+FFFD and a
	// control character a space. The match is Text[Start:End].
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// Found is a search's answer.
type Found struct {
	Matches []Match `json:"matches"`
	More    bool    `json:"more,omitempty"` // there are more than MaxMatches
	Files   int     `json:"files"`          // searched
	Of      int     `json:"of"`             // files there are
	Large   int     `json:"large,omitempty"`
	// Part: not every file was searched, as time ran out or the project has
	// more files than are listed.
	Part bool `json:"part,omitempty"`
	// Bad is why the query can't be searched for, in words for the user: a
	// regular expression that isn't one.
	Bad string `json:"bad,omitempty"`
}

// matcher is a query made ready.
type matcher struct {
	lit    []byte // the text itself, in small letters with fold
	fold   bool   // ASCII's capitals count as small letters
	word   bool
	re     *regexp.Regexp // instead of lit; with word, its first group is the match
	prefix []byte         // re: every match starts with it
}

// compile makes a query ready; bad says why it can't be, and neither that
// there's nothing to search for.
func (q Query) compile() (m *matcher, bad string) {
	text := q.Text
	switch {
	case q.Short():
		return nil, ""
	case len(text) > MaxQuery:
		return nil, "That's too long to search for."
	case !utf8.ValidString(text):
		return nil, "That isn't text."
	case strings.ContainsAny(text, "\n\r\x00"):
		return nil, "A search is within a line."
	}
	if q.Regexp {
		if _, err := syntax.Parse(text, syntax.Perl); err != nil {
			return nil, "That isn't a regular expression: " + regexpError(err)
		}
	}
	fold := !q.Case && !hasCapital(text, q.Regexp)
	lower := strings.ToLower(text)
	cased := lower != strings.ToUpper(text) // it has letters that come in two cases
	if !q.Regexp && (!fold || !cased || ascii(text)) {
		m = &matcher{lit: []byte(text), word: q.Word}
		if fold && cased {
			m.lit, m.fold = []byte(lower), true
		}
		return m, ""
	}
	// A regular expression, or letters beyond ASCII whatever their case.
	expr, flags := text, ""
	if !q.Regexp {
		expr = regexp.QuoteMeta(text)
	}
	if fold {
		flags = "(?i)"
	}
	m = &matcher{word: q.Word}
	whole := flags + expr
	if q.Word {
		const edge = `[^\pL\pN\pM_]`
		whole = flags + `(?:^|` + edge + `)(` + expr + `)(?:$|` + edge + `)`
	}
	var err error
	if m.re, err = regexp.Compile(whole); err != nil {
		return nil, "That isn't a regular expression: " + regexpError(err)
	}
	if tree, err := syntax.Parse(whole, syntax.Perl); err == nil {
		if prog, err := syntax.Compile(tree.Simplify()); err != nil || len(prog.Inst) > maxProgram {
			return nil, "That regular expression is too large to search with."
		}
	}
	if inner, err := regexp.Compile(flags + expr); err == nil {
		p, _ := inner.LiteralPrefix()
		m.prefix = []byte(p)
	}
	return m, ""
}

func regexpError(err error) string {
	if se, ok := errors.AsType[*syntax.Error](err); ok {
		if se.Expr == "" {
			return string(se.Code)
		}
		return string(se.Code) + ": " + se.Expr
	}
	return strings.TrimPrefix(err.Error(), "error parsing regexp: ")
}

// hasCapital says whether a text asks for its case: it has a capital letter.
// In a regular expression that's one it matches, not one of its own signs:
// \W, \S, \pL, a flag ((?U)) or a group's name ask for nothing.
func hasCapital(text string, expr bool) bool {
	if !expr {
		return strings.ContainsFunc(text, unicode.IsUpper)
	}
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		i += n
		switch {
		case r == '\\' && i < len(text):
			e, n := utf8.DecodeRuneInString(text[i:])
			i += n
			if e == 'p' || e == 'P' || e == 'x' {
				if end := strings.IndexByte(text[i:], '}'); strings.HasPrefix(text[i:], "{") && end > 0 {
					i += end + 1
				} else if e != 'x' && i < len(text) {
					_, n := utf8.DecodeRuneInString(text[i:])
					i += n
				}
			}
		case r == '(' && strings.HasPrefix(text[i:], "?"):
			if end := strings.IndexAny(text[i:], ":)>"); end > 0 {
				i += end
			}
		case unicode.IsUpper(r):
			return true
		}
	}
	return false
}

func ascii(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

var lowerTable = func() (t [256]byte) {
	for i := range t {
		t[i] = byte(i)
		if 'A' <= i && i <= 'Z' {
			t[i] = byte(i) + 'a' - 'A'
		}
	}
	return t
}()

func wordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

// wordAt says whether data[at:end], in a line from start to stop, has no word
// character on either side.
func wordAt(data []byte, start, at, end, stop int) bool {
	if at > start {
		if r, _ := utf8.DecodeLastRune(data[start:at]); wordRune(r) {
			return false
		}
	}
	if end < stop {
		if r, _ := utf8.DecodeRune(data[end:stop]); wordRune(r) {
			return false
		}
	}
	return true
}

// scan is the lines of a file's content that match, up to max of them; low is
// room for a copy in small letters, kept between files. It stops early, with
// what it has, once stop is set.
func (m *matcher) scan(name string, data []byte, low *[]byte, max int, stop *atomic.Bool) []Match {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(data) == 0 || bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	if m.re != nil {
		return m.scanRegexp(name, data, max, stop)
	}
	hay := data
	if m.fold {
		if cap(*low) < len(data) {
			*low = make([]byte, len(data))
		}
		hay = (*low)[:len(data)]
		for i, b := range data {
			hay[i] = lowerTable[b]
		}
	}
	var out []Match
	// The line that from is in starts at start and ends before end (found
	// once the line has a candidate); line is its number.
	from, start, end, line := 0, 0, -1, 1
	for len(out) < max && !stop.Load() {
		i := bytes.Index(hay[from:], m.lit)
		if i < 0 {
			break
		}
		at := from + i
		if n := bytes.Count(data[from:at], []byte{'\n'}); n > 0 || end < 0 {
			line += n
			if n > 0 {
				start = from + bytes.LastIndexByte(data[from:at], '\n') + 1
			}
			if end = bytes.IndexByte(data[at:], '\n'); end < 0 {
				end = len(data)
			} else {
				end += at
			}
		}
		if m.word && !wordAt(data, start, at, at+len(m.lit), end) {
			from = at + 1
			continue
		}
		out = append(out, match(name, line, data[start:end], at-start, len(m.lit)))
		if end >= len(data) {
			break
		}
		from, start, end, line = end+1, end+1, -1, line+1
	}
	return out
}

func (m *matcher) scanRegexp(name string, data []byte, max int, stop *atomic.Bool) []Match {
	var out []Match
	for from, line := 0, 1; from < len(data) && len(out) < max && !stop.Load(); line++ {
		if len(m.prefix) > 0 { // on to the next line that may match
			i := bytes.Index(data[from:], m.prefix)
			if i < 0 {
				break
			}
			if n := bytes.Count(data[from:from+i], []byte{'\n'}); n > 0 {
				line += n
				from += bytes.LastIndexByte(data[from:from+i], '\n') + 1
			}
		}
		end := bytes.IndexByte(data[from:], '\n')
		if end < 0 {
			end = len(data)
		} else {
			end += from
		}
		text := bytes.TrimSuffix(data[from:end], []byte{'\r'})
		if len(text) > maxRegexpLine {
			text = text[:runeStart(text, maxRegexpLine)]
		}
		var loc []int
		if m.word {
			if loc = m.re.FindSubmatchIndex(text); loc != nil {
				loc = loc[2:4]
			}
		} else {
			loc = m.re.FindIndex(text)
		}
		if loc != nil {
			out = append(out, match(name, line, data[from:end], loc[0], loc[1]-loc[0]))
		}
		from = end + 1
	}
	return out
}

// runeStart is i, or the start of the character of text that i is in.
func runeStart(text []byte, i int) int {
	for n := 0; n < utf8.UTFMax-1 && i > 0 && i < len(text) && !utf8.RuneStart(text[i]); n++ {
		i--
	}
	return i
}

// match is a line's match, with the part of the line that's shown.
func match(name string, line int, text []byte, col, n int) Match {
	text = bytes.TrimSuffix(text, []byte{'\r'})
	col = min(col, len(text))
	n = min(n, len(text)-col)
	from, to := 0, len(text)
	if to > MaxLineText {
		if col+n > MaxLineText-lineLead {
			from = runeStart(text, max(0, col-lineLead))
		}
		to = runeStart(text, min(len(text), from+MaxLineText))
	}
	var b strings.Builder
	if from > 0 {
		b.WriteString("…")
	}
	shown(&b, text[from:col])
	m := Match{Path: name, Line: line, Col: col, Len: n, Start: b.Len()}
	shown(&b, text[col:max(col, min(col+n, to))])
	m.End = b.Len()
	if col+n < to {
		shown(&b, text[col+n:to])
	}
	if to < len(text) {
		b.WriteString("…")
	}
	m.Text = b.String()
	return m
}

// shown writes text as it's shown: no control characters, and only UTF-8.
func shown(b *strings.Builder, text []byte) {
	for len(text) > 0 {
		r, n := utf8.DecodeRune(text)
		switch {
		case r == utf8.RuneError && n == 1:
			b.WriteRune(utf8.RuneError)
		case r < 0x20 || r == 0x7f || 0x80 <= r && r < 0xa0:
			b.WriteByte(' ')
		default:
			b.Write(text[:n])
		}
		text = text[n:]
	}
}

// Search finds q in the files named (paths in the folder with forward
// slashes, as vcs.Files lists them): the first MaxMatches lines in the
// names' order, each file's by line. It reads them a few at a time, on this
// machine's processors.
//
// A query that can't be searched for comes back as Found.Bad, not as an
// error; one that's Short finds nothing. A file that's gone, unreadable or
// not a regular file is passed over.
func (f *FS) Search(ctx context.Context, names []string, q Query) (Found, error) {
	return f.search(ctx, names, q, SearchTime)
}

func (f *FS) search(ctx context.Context, names []string, q Query, limit time.Duration) (Found, error) {
	root, err := f.openRoot()
	if err != nil {
		return Found{Matches: []Match{}, Of: len(names)}, err
	}
	defer root.Close()
	at, err := filepath.Rel(f.top, f.root)
	if err != nil {
		return Found{Matches: []Match{}, Of: len(names)}, err
	}
	s := &search{units: len(names)}
	s.look = func(_ context.Context, i int, r *room) []Match { return s.file(root, at, names[i], r) }
	return s.run(ctx, len(names), q, limit)
}

// Blobs are texts to search that come many at a time: a branch's files, which
// git reads. Each is named, as Search's files are.
type Blobs struct {
	Names []string
	Sizes []int64 // below 0: it can't be read
	// Read is those from a to b, in their order; nil for one that can't be.
	Read func(ctx context.Context, a, b int) ([][]byte, error)
}

// readAtOnce is how much is asked of Blobs.Read at a time, unless one alone
// is larger.
const readAtOnce = 8 << 20

// Search is FS.Search over blobs. What can't be read makes the answer Part.
func (b Blobs) Search(ctx context.Context, q Query) (Found, error) {
	type span struct{ a, b int }
	var spans []span
	var some int64 // in the last span
	missing := false
	for i, n := range b.Sizes {
		missing = missing || n < 0
		if n > MaxEncoded {
			n = 0 // it isn't read
		}
		if len(spans) == 0 || some+n > readAtOnce || i-spans[len(spans)-1].a >= 20_000 {
			spans, some = append(spans, span{i, i}), 0
		}
		spans[len(spans)-1].b, some = i+1, some+max(n, 0)
	}
	s := &search{units: len(spans)}
	s.look = func(ctx context.Context, i int, r *room) (out []Match) {
		var at []int
		for k := spans[i].a; k < spans[i].b; k++ {
			if b.Sizes[k] > MaxEncoded {
				s.large.Add(1)
			} else if b.Sizes[k] >= 0 {
				at = append(at, k)
			}
		}
		if len(at) == 0 {
			return nil
		}
		texts, err := b.Read(ctx, at[0], at[len(at)-1]+1)
		if err != nil {
			s.failed.Store(true)
			return nil
		}
		for _, k := range at {
			if s.stop.Load() || len(out) > MaxMatches {
				break
			}
			if text := texts[k-at[0]]; text != nil {
				out = append(out, s.m.scan(b.Names[k], text, &r.low, MaxMatches+1, &s.stop)...)
				s.done.Add(1)
			}
		}
		return out
	}
	f, err := s.run(ctx, len(b.Names), q, SearchTime)
	f.Part = (f.Part || missing || s.failed.Load()) && !f.More
	return f, err
}

func (s *search) run(ctx context.Context, files int, q Query, limit time.Duration) (Found, error) {
	out := Found{Matches: []Match{}, Of: files}
	m, bad := q.compile()
	if m == nil || ctx.Err() != nil {
		out.Bad = bad
		return out, ctx.Err()
	}
	timed, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	s.m, s.cut = m, s.units
	defer context.AfterFunc(timed, func() { s.stop.Store(true) })()
	var wg sync.WaitGroup
	for range max(1, min(8, runtime.GOMAXPROCS(0), s.units)) {
		wg.Go(func() { s.work(timed) })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	// Every file before cut was searched, so what they have comes first in
	// any search, however the files were shared out.
	s.cut = min(s.cut, int(s.next.Load()))
	slices.SortFunc(s.hits, func(a, b fileHits) int { return a.i - b.i })
	for _, h := range s.hits {
		if h.i < s.cut {
			out.Matches = append(out.Matches, h.matches...)
		}
	}
	if len(out.Matches) > MaxMatches {
		out.Matches, out.More = out.Matches[:MaxMatches], true
	}
	out.Files, out.Large = int(s.done.Load()), int(s.large.Load())
	out.Part = s.cut < s.units && !out.More
	return out, nil
}

// search is one search as its workers share it.
type search struct {
	m     *matcher
	units int // what the workers take one at a time: a file, or a few
	// look searches one of them.
	look   func(ctx context.Context, i int, r *room) []Match
	next   atomic.Int64 // the next unit to take
	found  atomic.Int64 // lines so far
	done   atomic.Int64 // files searched
	large  atomic.Int64 // files too large to search
	stop   atomic.Bool  // out of time, or cancelled: leave the file at hand
	failed atomic.Bool  // something couldn't be read

	big sync.Mutex // held for a file over smallFile

	mu   sync.Mutex
	hits []fileHits
	cut  int // the first unit that was left unfinished
}

type fileHits struct {
	i       int // the unit
	matches []Match
}

// room is a worker's own, kept from one file to the next.
type room struct{ buf, low []byte }

// work takes files in their order until there are none, or lines enough: the
// files taken by then are finished, so that the first MaxMatches lines are the
// same whichever worker had which file.
func (s *search) work(ctx context.Context) {
	var r room
	for !s.stop.Load() && s.found.Load() <= MaxMatches {
		i := int(s.next.Add(1)) - 1
		if i >= s.units {
			return
		}
		ms := s.look(ctx, i, &r)
		s.mu.Lock()
		if s.stop.Load() {
			s.cut = min(s.cut, i)
		} else if len(ms) > 0 {
			s.hits = append(s.hits, fileHits{i, ms})
		}
		s.mu.Unlock()
		s.found.Add(int64(len(ms)))
	}
}

// file searches one file, of the folder at in root.
func (s *search) file(root *os.Root, at, name string, r *room) []Match {
	buf, low := &r.buf, &r.low
	if strings.ContainsRune(name, 0) {
		return nil
	}
	p := filepath.FromSlash(name)
	if at != "." {
		p = at + string(filepath.Separator) + p // not Join, which makes another name's out of some
	}
	// A link isn't followed, wherever it leads; and what a link was put in
	// place of since, the root keeps inside the folder.
	fi, err := root.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	if fi.Size() > MaxEncoded {
		s.large.Add(1)
		return nil
	}
	fh, err := root.OpenFile(p, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil
	}
	defer fh.Close()
	if fi, err = fh.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	var data []byte
	if fi.Size() <= smallFile {
		data, err = readUpTo(fh, buf, int(fi.Size()), smallFile)
	}
	if fi.Size() > smallFile || err == errGrew {
		s.big.Lock()
		defer s.big.Unlock()
		if s.stop.Load() {
			return nil
		}
		if _, err := fh.Seek(0, io.SeekStart); err != nil {
			return nil
		}
		// Not the worker's room: these are let go as the search ends.
		var big room
		buf, low = &big.buf, &big.low
		if data, err = readUpTo(fh, buf, int(fi.Size()), MaxEncoded); err == errGrew {
			s.large.Add(1)
		}
	}
	if err != nil {
		return nil
	}
	ms := s.m.scan(name, data, low, MaxMatches+1, &s.stop)
	s.done.Add(1)
	return ms
}

var errGrew = errors.New("the file grew past what's read")

// readUpTo reads a file of about size bytes into buf's room, which it grows:
// all of it, or errGrew if it has more than most.
func readUpTo(fh *os.File, buf *[]byte, size, most int) ([]byte, error) {
	if cap(*buf) < size+1 {
		*buf = make([]byte, min(most+1, size+size/4+512))
	}
	b := (*buf)[:cap(*buf)]
	n := 0
	for {
		if n == len(b) {
			if n > most {
				return nil, errGrew
			}
			b = append(b, make([]byte, min(most+1-n, n+512))...)
			*buf = b
		}
		k, err := fh.Read(b[n:])
		n += k
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if n > most {
		return nil, errGrew
	}
	return b[:n], nil
}

// SearchTexts is Search over texts in memory, in the names' order: what a
// test of the app's side of it searches.
func SearchTexts(names []string, text func(name string) string, q Query) Found {
	out := Found{Matches: []Match{}, Of: len(names)}
	m, bad := q.compile()
	if m == nil {
		out.Bad = bad
		return out
	}
	var low []byte
	var never atomic.Bool
	for _, name := range names {
		out.Matches = append(out.Matches, m.scan(name, []byte(text(name)), &low, MaxMatches+1, &never)...)
		out.Files++
		if len(out.Matches) > MaxMatches {
			out.Matches, out.More = out.Matches[:MaxMatches], true
			break
		}
	}
	return out
}
