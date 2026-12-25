package code

import (
	"bytes"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

// MyGo's lexers know a word before a bracket as a function and a
// language's words as keywords, no more. Two things are told apart here on
// top of them, by the words of the line alone: the name a line defines from
// the names it calls, and the keywords that steer (if, for, return) from
// those that declare. Both are of a kind MyGo has that code never is, which
// the theme colours for them (theme.go).
const (
	// Definition is the name of a function or a method where it's
	// defined: a heading, of the code under it.
	Definition = editor.TokenHeading
	// Control is a keyword that steers: a tag's kind, and its colour.
	Control = editor.TokenTag
)

func set(words string) map[string]bool {
	out := map[string]bool{}
	for w := range strings.FieldsSeq(words) {
		out[w] = true
	}
	return out
}

var (
	steers    = set("if else elif elsif elseif unless then fi for foreach while until do done loop switch case esac match when select break continue return yield goto fallthrough defer go range try catch except finally throw raise await next redo retry")
	fnWords   = set("func def fn function fun sub proc")
	typeWords = set("class struct interface trait enum type module mod namespace object record protocol extension union")
	modifiers = set("export default pub public private protected internal static async abstract final sealed open override virtual inline unsafe extern const data partial local declare readonly get set")
	binders   = set("let var val")
	// notNames start no definition, and are no name of one.
	notNames = set("new return typeof sizeof delete in of not and or is as import from package use using with lock synchronized fixed assert print echo super this self extends implements where function catch")
)

// plain are the languages with nothing to define: data, pages and queries.
var plain = set("Markdown JSON YAML TOML SQL CSS HTML XML Diff Dockerfile Makefile INI CMake Protobuf GraphQL Nix HCL ERB Jinja")

// bare are the languages whose methods are defined with no word for it, as
// name(…) {. In the others such a line is a call with a block.
var bare = set("JavaScript TypeScript Java C C++ C# Dart Shell")

// longest is how much of a line is read for what it defines.
const longest = 512

func identByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= utf8.RuneSelf
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func ident(s string, i int) int {
	if i < len(s) && s[i] >= '0' && s[i] <= '9' {
		return i
	}
	for i < len(s) && identByte(s[i]) {
		i++
	}
	return i
}

// closing is where the bracket at i closes, or -1.
func closing(s string, i int) int {
	depth := 0
	for ; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// definition is the name a line defines, as line[from:to], if the line
// starts a function, a method (fn) or a type; to is 0 if it starts none. It
// reads the words the line starts with, in any language that has them: what
// it's wrong about is only coloured, or named above the text, as one.
func definition(line string, bare bool) (from, to int, fn bool) {
	if len(line) > longest {
		line = line[:longest]
	}
	i := skipSpace(line, 0)
	for range 8 {
		j := ident(line, i)
		if j == i {
			return 0, 0, false
		}
		w := line[i:j]
		k := skipSpace(line, j)
		switch {
		case w == "impl" && (k > j || j < len(line) && line[j] == '<'): // Rust's: all that's implemented names it
			to = len(line)
			if b := strings.IndexByte(line, '{'); b >= 0 {
				to = b
			}
			if b := strings.Index(line[:to], " where "); b >= 0 {
				to = b
			}
			to = len(strings.TrimRight(line[:to], " \t"))
			if to <= k {
				return 0, 0, false
			}
			return i, to, false
		case fnWords[w] || typeWords[w]:
			if k == j && (k == len(line) || line[k] != '(' && line[k] != '*') {
				return 0, 0, false // a name of its own, as type = 1
			}
			if k < len(line) && line[k] == '(' && w == "func" { // Go's receiver
				if k = closing(line, k); k < 0 {
					return 0, 0, false
				}
				k = skipSpace(line, k+1)
			}
			if k < len(line) && line[k] == '*' {
				k = skipSpace(line, k+1)
			}
			from, to = k, ident(line, k)
			for to > from { // Type.name, self.name, a::b
				n := to
				if strings.HasPrefix(line[n:], "::") {
					n++
				} else if n >= len(line) || line[n] != '.' && line[n] != '-' { // and Get-Thing
					break
				}
				e := ident(line, n+1)
				if e == n+1 {
					break
				}
				to = e
			}
			if to == from || notNames[line[from:to]] || steers[line[from:to]] {
				return 0, 0, false
			}
			return from, to, fnWords[w]
		case (modifiers[w] || binders[w]) && k > j && k < len(line) && (identByte(line[k]) || line[k] == '*'):
			i = k
		case w == "pub" && k < len(line) && line[k] == '(': // pub(crate)
			if k = closing(line, k); k < 0 {
				return 0, 0, false
			}
			i = skipSpace(line, k+1)
		default:
			return undeclared(line, i, j, bare)
		}
	}
	return 0, 0, false
}

// undeclared is the name of a function with no word that says it's one: one
// that's a value, name = (…) => {, and where there are such, a method,
// name(…) {. The first word of what's left of the line is line[i:j].
func undeclared(line string, i, j int, bare bool) (from, to int, fn bool) {
	if w := line[i:j]; notNames[w] || steers[w] {
		return 0, 0, false
	}
	end := strings.TrimRight(line, " \t\r")
	if k := skipSpace(line, j); k < len(end) && line[k] == '=' && k+1 < len(end) && line[k+1] != '=' && line[k+1] != '>' {
		rest := strings.TrimLeft(end[k+1:], " \t")
		arrow := strings.HasSuffix(end, "=> {") || strings.HasSuffix(end, "=>")
		if strings.HasPrefix(rest, "function") || arrow && (strings.HasPrefix(rest, "(") || strings.HasPrefix(rest, "async") || ident(rest, 0) > 0) {
			return i, j, true
		}
		return 0, 0, false
	}
	if !bare || !strings.HasSuffix(end, "{") {
		return 0, 0, false
	}
	p := i
	for ; p < len(end) && end[p] != '('; p++ {
		if c := end[p]; !identByte(c) && !strings.ContainsRune(" \t<>[],:*&~?", rune(c)) {
			return 0, 0, false
		}
	}
	if p == len(end) {
		return 0, 0, false
	}
	to = p
	for to > i && (end[to-1] == ' ' || end[to-1] == '\t') {
		to--
	}
	from = to
	for from > i && identByte(end[from-1]) {
		from--
	}
	if from == to || end[from] >= '0' && end[from] <= '9' || notNames[end[from:to]] || steers[end[from:to]] {
		return 0, 0, false
	}
	q := closing(end, p)
	if q < 0 {
		return 0, 0, false
	}
	for _, c := range []byte(end[q+1 : len(end)-1]) {
		if !identByte(c) && !strings.ContainsRune(" \t<>[],:*&?|-", rune(c)) {
			return 0, 0, false
		}
	}
	return from, to, true
}

// refined is a language's tokenizer, with definitions and the keywords that
// steer told apart.
type refined struct {
	in   editor.Tokenizer
	bare bool
}

func (r refined) Tokenize(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	first := len(tokens)
	tokens, state = r.in.Tokenize(line, state, tokens)
	names, impl, at := false, false, 0
	for i := first; i < len(tokens); i++ {
		t := &tokens[i]
		switch t.Kind {
		case editor.TokenKeyword:
			if at > t.End || t.End > len(line) {
				break
			}
			switch w := line[at:t.End]; {
			case w == "impl":
				impl = true
			case w == "for" && impl: // Rust's impl … for …, which steers nothing
			case steers[w], w == "default" && strings.HasPrefix(line[t.End:], ":"):
				t.Kind = Control
			}
		case editor.TokenFunction, editor.TokenVariable, editor.TokenType, editor.TokenProperty:
			names = true
		}
		at = t.End
	}
	if !names {
		return tokens, state
	}
	from, to, fn := definition(line, r.bare)
	if to == 0 {
		return tokens, state
	}
	at = 0
	for i := first; i < len(tokens); i++ {
		t := &tokens[i]
		if t.End == to && at >= from {
			switch {
			case !fn && t.Kind == editor.TokenVariable:
				t.Kind = editor.TokenType // a type's name where it's defined is one
			case fn && (t.Kind == editor.TokenFunction || t.Kind == editor.TokenVariable || t.Kind == editor.TokenType || t.Kind == editor.TokenProperty):
				t.Kind = Definition
			}
			break
		}
		if t.End >= to {
			break
		}
		at = t.End
	}
	return tokens, state
}

var (
	refineLock sync.Mutex
	refinedOf  = map[*editor.Language]*editor.Language{}
)

// refine is a language with its tokenizer refined: the same one each time,
// and MyGo's own left as it is, for what else shows code with it.
func refine(l *editor.Language) *editor.Language {
	if l == nil || l.Tokenizer == nil || plain[l.Name] {
		return l
	}
	refineLock.Lock()
	defer refineLock.Unlock()
	if r, ok := refinedOf[l]; ok {
		return r
	}
	c := *l
	c.Tokenizer = refined{in: l.Tokenizer, bare: bare[l.Name]}
	refinedOf[l] = &c
	return &c
}

// ---- the scope

// scopeReach is how many lines above the caret are read for what it's in.
const scopeReach = 1500

// scopeBlock is how many lines are read at a time, and scopeBytes how long
// they may be together.
const (
	scopeBlock = 96
	scopeBytes = 64 << 10
)

// scratch is where the lines are read to.
var scratch = sync.Pool{New: func() any { b := make([]byte, 0, 4<<10); return &b }}

// scopeNames is how many are named: a line deeper in than that is known by
// the nearest.
const scopeNames = 5

// Scope names what a line of the text is in, the outermost first: the
// functions, methods and types whose lines above it are indented less, the
// nearest scopeNames of them. It goes by the indentation and by the words
// those lines start with, so for code written tidily; nil where it can't
// say.
func Scope(b *editor.Buffer, line int) []string {
	l := b.Language()
	if l == nil || plain[l.Name] {
		return nil
	}
	sn := b.Snapshot()
	line = min(line, sn.LineCount()-1)
	var names []string
	// in is the indentation looked for less than; more is set where the
	// line that ends what's above, as ) error {, is at hand: what it ends
	// starts no further in.
	in, more := -1, false
	// The lines are read a block at a time, the nearest first: most of the
	// time one block has it all.
	kept := scratch.Get().(*[]byte)
	defer scratch.Put(kept)
	block, low := (*kept)[:0], line+1
	for i := line; i >= 0 && line-i < scopeReach; i-- {
		if i < low {
			low = max(i-scopeBlock+1, 0)
			from, to := sn.LineStart(low), sn.LineEnd(i)
			if to-from > scopeBytes {
				break // lines that long are no code to be in
			}
			block = (*kept)[:0]
			sn.Chunks(from, to, func(text string) bool { block = append(block, text...); return true })
			*kept = block[:0]
		}
		text := block
		if k := bytes.LastIndexByte(block, '\n'); k >= 0 && i > low {
			text, block = block[k+1:], block[:k]
		}
		w, blank := indentation(text)
		if blank {
			continue
		}
		ends, opens := edges(text)
		if in < 0 {
			in = w
			if ends && opens {
				more = true
				continue
			}
			if i != line && !opens {
				if w == 0 {
					break
				}
				continue // a line beside the caret's, not around it
			}
		} else if w < in || more && w <= in {
			in = w
			if more = ends && opens; more {
				continue
			}
		} else {
			continue
		}
		if len(names) < scopeNames {
			text := string(text[:min(len(text), longest)])
			if from, to, _ := definition(text, bare[l.Name]); to > 0 {
				name := text[from:to]
				if len(name) > 48 {
					name = name[:48] + "…"
				}
				names = append(names, Name(strings.ToValidUTF8(name, "\uFFFD")))
			}
		}
		if in == 0 {
			break
		}
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return names
}

// indentation is how far in a line starts, a tab as 4, and whether it's blank.
func indentation(text []byte) (w int, blank bool) {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case ' ':
			w++
		case '\t':
			w += 4
		case '\r':
		default:
			return w, false
		}
	}
	return 0, true
}

// edges says that a line starts by closing a bracket, and ends by opening
// what's under it.
func edges(text []byte) (ends, opens bool) {
	t := bytes.TrimSpace(text)
	if len(t) == 0 {
		return false, false
	}
	return strings.IndexByte(")]}", t[0]) >= 0, strings.IndexByte("{([:", t[len(t)-1]) >= 0 || bytes.HasSuffix(t, []byte("=>")) || bytes.HasSuffix(t, []byte(" do")) || bytes.HasSuffix(t, []byte(" then"))
}
