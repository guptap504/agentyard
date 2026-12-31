package editor

import (
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui/syntax"
)

// markdownLine holds the parsed blockquote and list prefix of a Markdown
// line.
type markdownLine struct {
	indent    string
	quote     string
	pad       string
	marker    string
	number    int
	delimiter byte
	task      bool
	ordered   bool
	list      bool
	end       int
}

// parseMarkdownLine parses any leading blockquote and list item marker
// from s, reporting whether s starts with either.
func parseMarkdownLine(s string) (markdownLine, bool) {
	var p markdownLine
	n := len(s)
	i := markdownSpaceLen(s, 0)
	p.indent = s[:i]
	q := i
	for i < n && s[i] == '>' {
		i++
		if i < n && markdownSpace(s[i]) {
			i++
		}
	}
	p.quote = s[q:i]
	q = i
	i += markdownSpaceLen(s, i)
	p.pad = s[q:i]
	if i >= n {
		p.end = i
		return p, p.quote != ""
	}
	switch c := s[i]; {
	case markdownBreak(s[i:]):
		p.end = i
		return p, p.quote != ""
	case strings.ContainsRune("*+-", rune(c)) && i+1 < n && markdownSpace(s[i+1]):
		start := i
		i++
		i += markdownSpaceLen(s, i)
		if i+2 < n && s[i] == '[' && (s[i+1] == ' ' || s[i+1] == 'x' || s[i+1] == 'X') && s[i+2] == ']' && i+3 < n && markdownSpace(s[i+3]) {
			p.marker, p.task, p.list = s[start:i+3], true, true
			i += 3
		} else {
			p.marker, p.list = s[start:i], true
		}
	case c >= '0' && c <= '9':
		start := i
		for i < n && i-start < 9 && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i >= n || s[i] != '.' && s[i] != ')' || i+1 >= n || !markdownSpace(s[i+1]) {
			return p, p.quote != ""
		}
		p.number, _ = strconv.Atoi(s[start:i])
		p.delimiter = s[i]
		i++
		p.marker, p.ordered, p.list = s[start:i], true, true
	default:
		p.end = i
		return p, p.quote != ""
	}
	i += markdownSpaceLen(s, i)
	p.end = i
	return p, true
}

// markdownBreak reports whether s is a thematic break: three or more of
// the same '*', '-' or '_', with only spaces or tabs between them.
func markdownBreak(s string) bool {
	if s == "" || !strings.ContainsRune("*-_", rune(s[0])) {
		return false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == s[0]:
			n++
		case !markdownSpace(s[i]):
			return false
		}
	}
	return n >= 3
}

// markdownSpaceLen returns the number of leading spaces or tabs in s[i:].
func markdownSpaceLen(s string, i int) int {
	start := i
	for i < len(s) && markdownSpace(s[i]) {
		i++
	}
	return i - start
}

// markdownSpace reports whether c is a space or tab.
func markdownSpace(c byte) bool { return c == ' ' || c == '\t' }

// continuation returns the prefix to insert on the new line after Enter.
func (p markdownLine) continuation() string {
	if !p.list {
		return strings.TrimRight(p.indent+p.quote, " \t") + " "
	}
	marker := strings.TrimRight(p.marker, " \t")
	switch {
	case p.task:
		marker = marker[:len(marker)-2] + " ]"
	case p.ordered:
		marker = strconv.Itoa(p.number+1) + string(p.delimiter)
	}
	return p.indent + p.quote + p.pad + marker + " "
}

// active reports whether the parsed line is an active Markdown quote or
// list item in ed (4-space indented items require a shallower or matching
// parent item in the same quote context).
func (p markdownLine) active(ed *editor, line int) bool {
	if !p.list {
		return p.quote != ""
	}
	if indentWidth(p.listIndent(), ed.tabSize()) < 4 {
		return true
	}
	r := &ed.view.text
	width := indentWidth(p.listIndent(), ed.tabSize())
	for i := line - 1; i >= 0; i-- {
		q, ok := parseMarkdownLine(r.Line(i))
		if ok && q.list && q.quote == p.quote && (p.quote == "" || q.indent == p.indent) && indentWidth(q.listIndent(), ed.tabSize()) <= width {
			return true
		}
	}
	return false
}

// listIndent returns the indentation columns governing list nesting.
func (p markdownLine) listIndent() string {
	if p.quote != "" {
		return p.pad
	}
	return p.indent
}

// markdownNewline continues lists and blockquotes on Enter in Markdown
// buffers, or clears an empty item's marker in place.
func (ed *editor) markdownNewline() bool {
	l := ed.language()
	if l == nil || l.Name != "Markdown" {
		return false
	}
	r := &ed.view.text
	var edits []Edit
	for _, s := range ed.sels {
		if !s.empty() {
			return false
		}
		line := r.LineOf(s.head)
		text := r.Line(line)
		p, ok := parseMarkdownLine(text)
		if !ok || !p.active(ed, line) || s.head < r.LineStart(line)+p.end || ed.markdownFenced(line) {
			return false
		}
		a := r.LineStart(line)
		if s.head == a+len(text) && text[p.end:] == "" {
			clearFrom := a
			if p.quote != "" && p.list {
				clearFrom = a + len(p.indent) + len(p.quote)
			}
			edits = append(edits, Edit{Start: clearFrom, End: s.head, Text: ""})
			continue
		}
		cont := p.continuation()
		if p.list && !p.task {
			if _, qPrefix, rest := stripMarkdownQuotes(text); p.end >= len(qPrefix) {
				if _, fl, _, isFence := parseMarkdownFenceOpenLine(rest, ed.tabSize()); isFence && s.head >= a+p.end+fl {
					cont = qPrefix + strings.Repeat(" ", markdownColumnWidth(rest[:p.end-len(qPrefix)], ed.tabSize()))
				}
			}
		}
		edits = append(edits, Edit{Start: s.head, End: s.head, Text: "\n" + cont})
	}
	sels := slices.Clone(ed.sels)
	ok := ed.apply(edits, editOther, func(move func(int, bias) int) []sel {
		for i := range sels {
			sels[i].collapse(move(sels[i].head, biasRight))
		}
		return sels
	})
	if ok {
		ed.dropAutoclosedMarkdownFences()
	}
	return ok
}

// markdownFenced reports whether line lies inside a fenced code block.
func (ed *editor) markdownFenced(line int) bool {
	h, ok := ed.highlighter().(*tokenHighlighter)
	if ok {
		if state, final := h.stateOf(line); final {
			return syntax.MarkdownFenced(state)
		}
	}
	l := ed.language()
	if l == nil || l.Tokenizer == nil {
		return false
	}
	r := &ed.view.text
	var state uint64
	for i := range line {
		_, state = l.Tokenizer.Tokenize(r.Line(i), state, nil)
	}
	return syntax.MarkdownFenced(state)
}

// isMarkdownAutoPairLang reports whether l is a Markdown-family language
// whose fenced code blocks should be auto-paired distinctly from inline code.
func isMarkdownAutoPairLang(l *Language) bool {
	return l != nil && (l.Name == "Markdown" || l.Name == "MDX")
}

// isAutoclosedMarkdownFence reports whether closeStr is a closing fence line
// inserted by autoPairMarkdownBacktick.
func isAutoclosedMarkdownFence(closeStr string) bool {
	return strings.HasPrefix(closeStr, "\n") && strings.HasSuffix(closeStr, "```")
}

// autoclosedMarkdownFenceAt returns the auto-inserted Markdown closing fence
// string anchored at off, if any.
func (ed *editor) autoclosedMarkdownFenceAt(off int) (string, bool) {
	for i := len(ed.autoclosed) - 1; i >= 0; i-- {
		a := ed.autoclosed[i]
		if a.at == off && isAutoclosedMarkdownFence(a.close) {
			return a.close, true
		}
	}
	return "", false
}

// dropAutoclosedMarkdownFences clears tracked Markdown closing fences once
// the user moves past the opening fence line (for example on Enter).
func (ed *editor) dropAutoclosedMarkdownFences() {
	ed.autoclosed = slices.DeleteFunc(ed.autoclosed, func(a autoclose) bool {
		return isAutoclosedMarkdownFence(a.close)
	})
}

type fenceBackspace struct {
	selID    int
	oldClose string
	newClose string
}

// updateAutoclosedMarkdownFences removes or shrinks tracked Markdown closing
// fences after a fence-aware Backspace edit succeeds.
func (ed *editor) updateAutoclosedMarkdownFences(updates []fenceBackspace) {
	ed.autoclosed = slices.DeleteFunc(ed.autoclosed, func(a autoclose) bool {
		for _, u := range updates {
			if a.sel == u.selID && a.close == u.oldClose && u.newClose == "" {
				return true
			}
		}
		return false
	})
	for i := range ed.autoclosed {
		for _, u := range updates {
			if u.newClose != "" && ed.autoclosed[i].sel == u.selID && ed.autoclosed[i].close == u.oldClose {
				ed.autoclosed[i].close = u.newClose
				break
			}
		}
	}
}

// markdownAutoFenceAt reports whether off sits immediately between a freshly
// auto-paired opening fence of 3+ backticks (outside any earlier unclosed
// fence) and its matching auto-inserted closing fence line.
func (ed *editor) markdownAutoFenceAt(off int) (closeStr string, n int, ok bool) {
	closeStr, ok = ed.autoclosedMarkdownFenceAt(off)
	if !ok {
		return "", 0, false
	}
	r := &ed.view.text
	if r.Slice(off, off+len(closeStr)) != closeStr {
		return "", 0, false
	}
	line := r.LineOf(off)
	before := r.Slice(r.LineStart(line), off)
	n = markdownTrailingBackticks(before)
	if n < 3 {
		return "", 0, false
	}
	qd, closePrefix, ok := markdownFencePrefixForHead(before[:len(before)-n], ed.tabSize())
	if !ok || closeStr != "\n"+closePrefix+strings.Repeat("`", n) {
		return "", 0, false
	}
	if open, openQD := ed.markdownFenceOpenBefore(line); open && qd >= openQD {
		return "", 0, false
	}
	return closeStr, n, true
}

// markdownTrailingBackticks returns how many contiguous '`' bytes end s.
func markdownTrailingBackticks(s string) int {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '`'; i-- {
		n++
	}
	return n
}

// stripMarkdownQuotes strips leading CommonMark blockquote markers ('>') from
// s, returning the quote nesting depth, exact quote prefix, and remainder.
func stripMarkdownQuotes(s string) (depth int, prefix, rest string) {
	i := 0
	n := len(s)
	for {
		j := i
		spaces := 0
		for j < n && s[j] == ' ' && spaces < 3 {
			j++
			spaces++
		}
		if j >= n || s[j] != '>' {
			return depth, s[:i], s[i:]
		}
		depth++
		j++
		if j < n && markdownSpace(s[j]) {
			j++
		}
		i = j
	}
}

// markdownColumnWidth returns the display column width of an ASCII prefix s
// (indentation and optional list marker) using tabSize-column tab stops.
func markdownColumnWidth(s string, tabSize int) int {
	if tabSize <= 0 {
		tabSize = 4
	}
	col := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\t' {
			col += tabSize - col%tabSize
		} else {
			col++
		}
	}
	return col
}

// parseMarkdownFenceOpenLine reports whether rest (after stripping leading
// blockquotes) opens a fenced code block, returning the fence character, run
// length, opening indent column width, and ok.
func parseMarkdownFenceOpenLine(rest string, tabSize int) (ch byte, length, indentCol int, ok bool) {
	i := markdownSpaceLen(rest, 0)
	indentCol = indentWidth(rest[:i], tabSize)
	if i < len(rest) {
		if p, has := parseMarkdownLine(rest); has && p.list && !p.task {
			i = p.end
			indentCol = markdownColumnWidth(rest[:i], tabSize)
		}
	}
	if i >= len(rest) {
		return 0, 0, 0, false
	}
	ch = rest[i]
	if ch != '`' && ch != '~' {
		return 0, 0, 0, false
	}
	j := i
	for j < len(rest) && rest[j] == ch {
		j++
	}
	length = j - i
	if length < 3 {
		return 0, 0, 0, false
	}
	if ch == '`' && strings.IndexByte(rest[j:], '`') >= 0 {
		return 0, 0, 0, false
	}
	return ch, length, indentCol, true
}

// isMarkdownFenceCloseLine reports whether rest (after stripping leading
// blockquotes) closes an open fence of character ch, minimum length minLen,
// and opening indent column width openIndent.
func isMarkdownFenceCloseLine(rest string, ch byte, minLen, openIndent, tabSize int) bool {
	i := markdownSpaceLen(rest, 0)
	if indentWidth(rest[:i], tabSize) > openIndent+3 {
		return false
	}
	if i >= len(rest) || rest[i] != ch {
		return false
	}
	j := i
	for j < len(rest) && rest[j] == ch {
		j++
	}
	if j-i < minLen {
		return false
	}
	return strings.Trim(rest[j:], " \t") == ""
}

// markdownFenceOpenBefore scans lines [0, line) to determine whether an
// unclosed fenced code block is open entering line, along with the blockquote
// nesting depth at which that fence was opened. Scanning line prefixes directly
// works for both built-in tokenizers and custom HighlighterFunc grammars.
func (ed *editor) markdownFenceOpenBefore(line int) (open bool, openQuoteDepth int) {
	r := &ed.view.text
	tabSize := ed.tabSize()
	var (
		ch         byte
		length     int
		openIndent int
	)
	for i := range line {
		qd, _, rest := stripMarkdownQuotes(r.Line(i))
		if open {
			if qd < openQuoteDepth {
				open = false
			} else if qd == openQuoteDepth && isMarkdownFenceCloseLine(rest, ch, length, openIndent, tabSize) {
				open = false
				continue
			} else {
				continue
			}
		}
		if fc, fl, fi, ok := parseMarkdownFenceOpenLine(rest, tabSize); ok {
			open = true
			openQuoteDepth = qd
			ch = fc
			length = fl
			openIndent = fi
		}
	}
	return open, openQuoteDepth
}

// markdownFencePrefixForHead checks whether head (the text before an opening
// backtick run on the current line) is a valid Markdown fence line prefix
// (indentation, blockquotes, or a non-task list item marker), returning the
// line's blockquote depth and the prefix for the closing fence line.
func markdownFencePrefixForHead(head string, tabSize int) (quoteDepth int, closePrefix string, ok bool) {
	qd, qPrefix, rest := stripMarkdownQuotes(head)
	if markdownSpaceLen(rest, 0) == len(rest) {
		return qd, head, true
	}
	if p, has := parseMarkdownLine(rest); has && p.list && !p.task && p.end == len(rest) {
		return qd, qPrefix + strings.Repeat(" ", markdownColumnWidth(rest, tabSize)), true
	}
	return 0, "", false
}

// markdownFenceOpenPrefix checks whether before (the text on the current line
// before the caret) ends with exactly two backticks preceded only by a valid
// Markdown fence line prefix (indentation, blockquotes, or a list item marker).
// When ok is true, it returns the line's blockquote depth and the prefix to use
// on the auto-inserted closing fence line.
func markdownFenceOpenPrefix(before string, tabSize int) (quoteDepth int, closePrefix string, ok bool) {
	if markdownTrailingBackticks(before) != 2 {
		return 0, "", false
	}
	return markdownFencePrefixForHead(before[:len(before)-2], tabSize)
}

// autoPairMarkdownBacktick handles backtick typing after an existing backtick
// in Markdown buffers so inline code spans and triple-backtick fenced code
// blocks do not collide.
//
// It returns (false, false) when no caret is preceded by a backtick, letting
// standard single-backtick inline-code auto-pairing run.
// It returns (true, true) when it completed or extended a fenced code block.
// It returns (true, false) when auto-pairing must be suppressed so a single
// literal backtick is inserted (e.g. closing an unclosed fence or typing
// consecutive backticks mid-line).
func (ed *editor) autoPairMarkdownBacktick(pair *BracketPair) (handled, paired bool) {
	r := &ed.view.text
	anyPrevBacktick := false
	for _, s := range ed.sels {
		if prev, _ := r.RuneBefore(s.head); prev == '`' {
			anyPrevBacktick = true
			break
		}
	}
	if !anyPrevBacktick {
		return false, false
	}

	// Typing a 4th+ backtick immediately before a freshly auto-paired closing
	// fence extends both opening and closing fences by one backtick.
	allExtend := true
	extendClosers := make([]string, len(ed.sels))
	for i, s := range ed.sels {
		closeStr, _, ok := ed.markdownAutoFenceAt(s.head)
		if !ok {
			allExtend = false
			break
		}
		extendClosers[i] = closeStr
	}
	if allExtend {
		edits := make([]Edit, len(ed.sels))
		newClosers := make([]string, len(ed.sels))
		for i, s := range ed.sels {
			newClosers[i] = extendClosers[i] + "`"
			edits[i] = Edit{
				Start: s.head,
				End:   s.head + len(extendClosers[i]),
				Text:  "`" + newClosers[i],
			}
		}
		sels := slices.Clone(ed.sels)
		ok := ed.apply(edits, editOther, func(move func(int, bias) int) []sel {
			delta := 0
			for i := range sels {
				s := &sels[i]
				pos := s.head + delta + 1
				delta += 2
				s.collapse(pos)
			}
			return sels
		})
		if !ok {
			return true, false
		}
		ed.autoclosed = slices.DeleteFunc(ed.autoclosed, func(a autoclose) bool {
			for i, s := range ed.sels {
				if a.sel == s.id && a.close == extendClosers[i] {
					return true
				}
			}
			return false
		})
		for i, s := range ed.sels {
			ed.autoclosed = append(ed.autoclosed, autoclose{sel: s.id, at: s.head, close: newClosers[i]})
		}
		ed.afterTyping("`")
		return true, true
	}

	// Typing the 3rd backtick at a valid fence-opening position outside any
	// unclosed fenced code block inserts a complete closing fence line.
	tabSize := ed.tabSize()
	allOpen := true
	closeStrings := make([]string, len(ed.sels))
	for i, s := range ed.sels {
		line := r.LineOf(s.head)
		a := r.LineStart(line)
		z := r.LineEnd(line)
		before := r.Slice(a, s.head)
		after := r.Slice(s.head, z)
		if strings.Trim(after, " \t") != "" {
			allOpen = false
			break
		}
		qd, closePrefix, ok := markdownFenceOpenPrefix(before, tabSize)
		if !ok {
			allOpen = false
			break
		}
		if len(pair.NotIn) > 0 && slices.Contains(pair.NotIn, ed.tokenAt(s.head)) {
			allOpen = false
			break
		}
		if open, openQD := ed.markdownFenceOpenBefore(line); open && qd >= openQD {
			allOpen = false
			break
		}
		closeStrings[i] = "\n" + closePrefix + "```"
	}
	if allOpen {
		edits := make([]Edit, len(ed.sels))
		for i, s := range ed.sels {
			edits[i] = Edit{
				Start: s.head,
				End:   s.head,
				Text:  "`" + closeStrings[i],
			}
		}
		sels := slices.Clone(ed.sels)
		ok := ed.apply(edits, editOther, func(move func(int, bias) int) []sel {
			delta := 0
			for i := range sels {
				s := &sels[i]
				pos := s.head + delta + 1
				delta += 1 + len(closeStrings[i])
				s.collapse(pos)
			}
			return sels
		})
		if !ok {
			return true, false
		}
		for i, s := range ed.sels {
			ed.autoclosed = append(ed.autoclosed, autoclose{sel: s.id, at: s.head, close: closeStrings[i]})
		}
		ed.afterTyping("`")
		return true, true
	}

	// Caret follows a backtick (closing an unclosed fence, mid-line
	// multi-backtick code span, or 4th+ backtick on a manual fence): insert a
	// plain literal backtick without single-backtick auto-pairing.
	return true, false
}
