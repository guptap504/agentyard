package chat

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/plaintext"
)

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func escape(s string) string { return escaper.Replace(s) }

var (
	bold    = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	heading = regexp.MustCompile(`(?m)^#{1,6} +(.+)$`)
)

// style is how a service writes what agents do in Markdown: bold, headings and
// code. All else stays as it's written.
type style struct {
	escape          func(string) string
	bold, code, pre [2]string
}

func (y style) of(text string) string {
	var b strings.Builder
	words := func(s string) {
		for {
			before, after, ok := strings.Cut(s, "`")
			b.WriteString(bold.ReplaceAllString(heading.ReplaceAllString(y.escape(before), "**$1**"), y.bold[0]+"$1"+y.bold[1]))
			if !ok {
				return
			}
			code, rest, ok := strings.Cut(after, "`")
			if !ok || code == "" || strings.Contains(code, "\n") {
				b.WriteByte('`') // no code begins here
				s = after
				continue
			}
			b.WriteString(y.code[0] + y.escape(code) + y.code[1])
			s = rest
		}
	}
	var plain, code []string
	in := false
	flush := func() {
		if len(plain) > 0 {
			words(strings.Join(plain, "\n"))
			plain = nil
		}
	}
	for l := range strings.SplitSeq(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "```") {
			if in {
				code = append(code, l)
			} else {
				plain = append(plain, l)
			}
			continue
		}
		if in {
			b.WriteString(y.pre[0] + y.escape(strings.Join(code, "\n")) + y.pre[1] + "\n")
			code = nil
		} else {
			if len(plain) > 0 {
				plain = append(plain, "")
			}
			flush()
		}
		in = !in
	}
	if in {
		b.WriteString(y.pre[0] + y.escape(strings.Join(code, "\n")) + y.pre[1])
	}
	flush()
	return strings.TrimSpace(b.String())
}

// parts is a text in messages of at most most each, parted between lines
// where it can be. A block of code that's parted goes on as one.
func parts(text string, most int) []string {
	var out []string
	var b strings.Builder
	n, fence := 0, ""
	end := func() {
		if strings.TrimSpace(b.String()) == "" {
			return
		}
		if fence != "" {
			b.WriteString("\n```")
		}
		out = append(out, strings.Trim(b.String(), "\n"))
		b.Reset()
		if n = 0; fence != "" {
			b.WriteString(fence)
			n = units(fence)
		}
	}
	for l := range strings.SplitSeq(text, "\n") {
		for _, piece := range pieces(l, most-200) {
			if n+units(piece)+5 > most {
				end()
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
				n++
			}
			b.WriteString(piece)
			n += units(piece)
		}
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "```") {
			if fence == "" {
				fence = cut(t, 40)
			} else {
				fence = ""
			}
		}
	}
	fence = ""
	end()
	return out
}

// pieces is a line in parts that fit a message.
func pieces(l string, most int) []string {
	if units(l) <= most {
		return []string{l}
	}
	var out []string
	r := []rune(l)
	for len(r) > most/2 {
		out = append(out, string(r[:most/2]))
		r = r[most/2:]
	}
	return append(out, string(r))
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// safe is a text that somebody else wrote, with what doesn't show in it
// shown.
func safe(s string) string { return strings.TrimSpace(plaintext.Visible(s)) }

const screenLines = 22

var (
	frame    = regexp.MustCompile(`^[\s│┃║▌▎]+|[\s│┃║▐]+$`)
	rule     = regexp.MustCompile(`[─━═▀▄╌┄]{12,}`)
	envelope = regexp.MustCompile(`(breaking is any contract change|is discarded with this worker)\.\)$|\(agentyard: task t-[^)]*\.\)$`)
)

// unframed is a screen without the frames around it, which take a phone's
// width, and without what agentyard adds to a task.
func unframed(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimRight(plaintext.Visible(l), " \t")
		in := frame.FindString(l)
		if !strings.HasPrefix(l, in) {
			in = ""
		}
		if l = rule.ReplaceAllString(frame.ReplaceAllString(l, ""), "────────────"); strings.Trim(l, "─") != "" {
			l = strings.Repeat(" ", utf8.RuneCountInString(in)) + l
		}
		out = append(out, l)
	}
	// Its end is enough: the rest may have scrolled off.
	for i, o := range slices.Backward(out) {
		if !strings.HasSuffix(o, ".)") {
			continue
		}
		before := strings.Join(strings.Fields(strings.Join(out[max(0, i-20):i+1], " ")), " ")
		if envelope.MatchString(before) && strings.TrimSpace(strings.Join(out[i+1:], "")) != "" {
			out = out[i+1:]
			break
		}
	}
	least := -1
	for _, l := range out {
		if n := len(l) - len(strings.TrimLeft(l, " ")); strings.Trim(l, "─") != "" && (least < 0 || n < least) {
			least = n
		}
	}
	for i, l := range out {
		if strings.Trim(l, "─") != "" {
			out[i] = l[least:]
		}
	}
	return out
}

// screenOf is the end of a screen, so that it fits in a message.
func screenOf(lines []string, most int) string {
	out := []string{}
	blank := false
	for _, l := range unframed(lines) {
		if l == "" && blank {
			continue
		}
		blank = l == ""
		out = append(out, cut(l, 200))
	}
	out = out[max(0, len(out)-screenLines):]
	for len(out) > 1 && units(strings.Join(out, "\n")) > most-600 {
		out = out[1:]
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

var choice = regexp.MustCompile(`^[\s│┃|❯›>▶●○•*]*\[?([1-9])[.)]\s+(\S.*?)\]?[\s│┃|]*$`)

// choices are the numbered answers a screen offers: the last run from 1 up.
func choices(lines []string) []button {
	var out []button
	for _, l := range lines {
		m := choice.FindStringSubmatch(plaintext.Visible(l))
		if m == nil {
			continue
		}
		n := int(m[1][0] - '0')
		if n == 1 {
			out = nil
		}
		if n == len(out)+1 {
			out = append(out, button{Text: cut(m[1]+". "+m[2], 40), Do: "key:" + m[1]})
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}
