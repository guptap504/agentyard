// Package links finds the links and paths in what programs and agents write:
// one way for terminals (desktop/term puts their rows together) and for the
// code in Markdown. It looks at no file: what's found may not be there.
package links

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// Start starts a path or link of its own, or an item of a list.
	Start = regexp.MustCompile(`^(?:~?[/\\]|\.{1,2}/|[A-Za-z]:[\\/]|[A-Za-z][A-Za-z0-9+.-]*://|[-*+•◦▪·–—>$#%❯›✓✗✔✘]+(?:\s|$)|\d+[.)](?:\s|$))`)
	// Whole matches what ends as one of the usual kinds of file does, so that
	// nothing more of it follows.
	Whole = regexp.MustCompile(`(?i)[^/\\.]\.(?:png|jpe?g|gif|webp|svg|pdf|docx?|xlsx?|pptx?|csv|tsv|html?|css|s?css|m?[jt]sx?|json[lc]?|ya?ml|toml|md|mdx|txt|log|go|mod|sum|py|rb|rs|java|kt|swift|cc?|cpp|hh?|hpp|cs|php|lua|sh|sql|xml|zip|gz|mp[34]|mov|webm|vue|svelte|lock|ini|conf|env|patch|diff|wav)(?::\d+(?::\d+)?)?[)\]}'"` + "`" + `*,;.:!?]*$`)
)

// Quotes are pairs that programs put around paths.
var Quotes = [][2]string{{"`", "`"}, {`"`, `"`}, {"'", "'"}, {"“", "”"}, {"‘", "’"}, {"«", "»"}}

// Code is the link or path that a whole stretch of code is, such as
// `src/app.go:12`. It always shows as a link, so it has to look like nothing
// else: a word with a dot or a slash isn't enough.
func Code(code string) (string, bool) {
	text := []rune("`" + code + "`")
	if len(text) < 3 || len(text) > 1000 {
		return "", false
	}
	link, _, a, b := At(text, 1)
	if link == "" || a != 1 || b != len(text)-1 {
		return "", false
	}
	path := strings.TrimRight(link, "/\\")
	return link, address.MatchString(link) || Whole.MatchString(link) ||
		Start.MatchString(link) && strings.Count(strings.ReplaceAll(strings.TrimLeft(path, "./~"), `\`, "/"), "/") > 0
}

var (
	// address is a link with its scheme. One of the web has no letters but
	// ASCII's: others follow it in text without spaces. A file's may.
	address = regexp.MustCompile(`(?:file://[^\s"'<>` + "`" + `\x00-\x1f\x7f]+|[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>` + "`" + `\x00-\x1f\x7f-\x{10ffff}]+|mailto:[^\s"'<>` + "`" + `\x00-\x1f\x7f-\x{10ffff}]+|(?:localhost|127\.0\.0\.1|\[::1\]):\d{2,5}(?:[/?#][^\s"'<>` + "`" + `\x00-\x1f\x7f-\x{10ffff}]*)?)`)
	// word is a run without spaces, but for those a shell would take for part
	// of it. Chinese and Japanese marks end it, as no space does there.
	word = regexp.MustCompile(`(?:\\[ ()&'"\[\]$]|[^\s"'<>` + "`“”‘’«»" + `，。；：！？、（）【】《》「」『』])+`)
	// place is where in a file a path ends: as compilers, TypeScript and
	// GitHub write it.
	place = regexp.MustCompile(`(?::(\d+)(?::(\d+))?:?|\((\d+)(?:,\s?(\d+))?\)|#L(\d+)(?:C(\d+))?(?:-L?\d+(?:C\d+)?)?)$`)
	// quotedPlace is one after the quotes: "main.py":12.
	quotedPlace = regexp.MustCompile(`^:\d+(?::\d+)?`)
	// another starts one more thing in quotes, so that they hold a command.
	another = regexp.MustCompile(` (?:-|/|~/|\.{1,2}/|[|&;<>]|\$)`)
	drive   = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|\\\\[^\\/\s]+\\)`)
	inner   = regexp.MustCompile(`(?:(?:~|\.{1,2})?/[^\s:]+|[\p{L}\p{N}_.@+-]+(?:/[\p{L}\p{N}_.@+-]+)+/?|[\p{L}\p{N}_@+-][\p{L}\p{N}_.@+-]*\.[\p{L}\p{N}_]+)(?::\d+(?::\d+)?)?`)
)

// At is the link or path of text at rune i: as it's to be opened, what else
// it may be, and the runes it shows in, a up to b.
func At(text []rune, i int) (link string, or []string, a, b int) {
	s := string(text)
	at := len(string(text[:i]))
	runes := func(a, b int) (int, int) {
		n := utf8.RuneCountInString(s[:a])
		return n, n + utf8.RuneCountInString(s[a:b])
	}
	for _, m := range address.FindAllStringIndex(s, -1) {
		if m[0] > 0 && (isWord(s[m[0]-1]) || s[m[0]-1] == '.') && !strings.Contains(s[m[0]:m[1]], "://") {
			continue // notlocalhost:80
		}
		if u := trimEnd(s[m[0]:m[1]]); m[0] <= at && at < m[0]+len(u) && len(u) > 0 {
			a, b = runes(m[0], m[0]+len(u))
			return u, nil, a, b
		}
	}
	// In quotes, a path may have spaces.
	for _, q := range Quotes {
		for from := 0; ; {
			i := strings.Index(s[from:], q[0])
			if i < 0 {
				break
			}
			i += from
			in := i + len(q[0])
			n := strings.Index(s[in:], q[1])
			if n < 0 {
				break
			}
			name, end := s[in:in+n], in+n
			if q[0] == "'" && i > 0 && isWord(s[i-1]) || strings.Contains(name, "\n") || strings.TrimSpace(name) != name || name == "" {
				from = in // an apostrophe, or the end of another's
				continue
			}
			from = end + len(q[1])
			if at < in || at >= end || !strings.Contains(name, " ") || another.MatchString(name) || !strings.ContainsAny(name, `/\`) && !Whole.MatchString(name) {
				continue
			}
			p, ok := tidy(name + quotedPlace.FindString(s[from:]))
			if !ok {
				continue
			}
			if w, _, _ := strings.Cut(name, " "); !Start.MatchString(name) && (!Whole.MatchString(name) || strings.ContainsAny(name, "\"'=`") ||
				!strings.Contains(w, "/") && (q[0] == "`" || strings.Contains(name, "/"))) {
				continue // words, or a command: go run main.go
			}
			a, b = runes(in, end)
			if bare, _, _, _ := bareAt(s, at, runes); bare != "" && bare != p {
				or = []string{bare}
			}
			return p, or, a, b
		}
	}
	return bareAt(s, at, runes)
}

func bareAt(s string, at int, runes func(a, b int) (int, int)) (link string, or []string, a, b int) {
	for _, m := range word.FindAllStringIndex(s, -1) {
		if at < m[0] || at >= m[1] {
			continue
		}
		tok := s[m[0]:m[1]]
		if m[1] < len(s) && (s[m[1]] == '"' || s[m[1]] == '\'') && m[0] > 0 && s[m[0]-1] == s[m[1]] {
			if pl := quotedPlace.FindString(s[m[1]+1:]); pl != "" { // its place is after the quotes
				if p, ok := tidy(tok + pl); ok {
					a, b = runes(m[0], m[1])
					return p, nil, a, b
				}
			}
		}
		if p, x, y := pathOf(tok); p != "" {
			if x += m[0]; at >= x && at < m[0]+y {
				a, b = runes(x, m[0]+y)
				return p, nil, a, b
			}
			return "", nil, 0, 0
		}
		for _, n := range inner.FindAllStringIndex(tok, -1) {
			if p, x, y := pathOf(tok[n[0]:n[1]]); p != "" && at >= m[0]+n[0]+x && at < m[0]+n[0]+y {
				a, b = runes(m[0]+n[0]+x, m[0]+n[0]+y)
				return p, nil, a, b
			}
		}
	}
	return "", nil, 0, 0
}

func isWord(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// trimEnd is s without what ends the sentence or the brackets around it.
func trimEnd(s string) string {
	for s != "" {
		switch c := s[len(s)-1]; c {
		case '.', ',', ';', ':', '!', '?', '*':
			s = s[:len(s)-1]
			continue
		case ')', ']', '}':
			if strings.Count(s, map[byte]string{')': "(", ']': "[", '}': "{"}[c]) < strings.Count(s, string(c)) {
				s = s[:len(s)-1]
				continue
			}
		}
		return s
	}
	return s
}

// pathOf is the path that a word is, and the bytes of it that it shows in; ""
// when it's no path.
func pathOf(tok string) (path string, a, b int) {
	a = len(tok) - len(strings.TrimLeft(tok, "([{*"))
	// The option or variable whose value it is isn't part of it.
	if i := strings.IndexByte(tok[a:], '='); i >= 0 && !strings.Contains(tok[a:a+i], "/") {
		a += i + 1
	}
	b = a + len(balanced(tok[a:]))
	if strings.HasSuffix(tok[a:b], ")") && !place.MatchString(tok[a:b]) { // the call it's given to: write(notes.md)
		if i := strings.IndexByte(tok[a:b], '('); i > 0 && !strings.Contains(tok[a:a+i], "/") && !strings.Contains(tok[a:a+i], ".") {
			a, b = a+i+1, b-1
		}
	}
	for b > a && strings.IndexByte(",;.!?*]", tok[b-1]) >= 0 {
		b--
	}
	if !place.MatchString(tok[a:b]) {
		b = a + len(trimEnd(tok[a:b]))
	} else if tok[b-1] == ':' {
		b-- // the colon after main.go:12:3: ends what a compiler says
	}
	if b <= a {
		return "", 0, 0
	}
	p, ok := tidy(tok[a:b])
	if !ok {
		return "", 0, 0
	}
	return p, a, b
}

// balanced is s up to a closing bracket it did not open.
func balanced(s string) string {
	var depth [3]int
	for i, r := range s {
		if k := strings.IndexRune("([{", r); k >= 0 {
			depth[k]++
		} else if k := strings.IndexRune(")]}", r); k >= 0 {
			if depth[k]--; depth[k] < 0 {
				return s[:i]
			}
		}
	}
	return s
}

var escaped = regexp.MustCompile(`\\([ ()&'"\[\]$])`)

// tidy is a path with its place written :line:col, and without the
// backslashes a shell needs; ok is false for what isn't a path: words, a
// version, a time.
func tidy(name string) (path string, ok bool) {
	line, col := 0, 0
	if m := place.FindStringSubmatch(name); m != nil && len(m[0]) < len(name) {
		name = name[:len(name)-len(m[0])]
		for i := 1; i < len(m); i += 2 {
			if m[i] != "" {
				line, _ = strconv.Atoi(m[i])
				col, _ = strconv.Atoi(m[i+1])
			}
		}
	}
	windows := drive.MatchString(name)
	var rest string
	if windows {
		rest = name[2:]
	} else {
		name = escaped.ReplaceAllString(name, "$1")
		rest = name
	}
	if strings.ContainsAny(rest, ":\x00\r\n") || !strings.ContainsFunc(name, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return "", false
	}
	if !windows && !strings.Contains(name, "/") {
		dot := strings.LastIndexByte(name, '.')
		if !strings.ContainsFunc(name, unicode.IsLetter) || line == 0 && (dot < 0 || dot == len(name)-1) {
			return "", false
		}
	}
	if line > 0 {
		name += ":" + strconv.Itoa(line)
		if col > 0 {
			name += ":" + strconv.Itoa(col)
		}
	}
	return name, true
}
