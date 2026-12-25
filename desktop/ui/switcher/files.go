package switcher

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// Files is a project's files, made ready to be searched by name. Making one
// takes a moment for a big project; a search takes milliseconds.
type Files struct {
	names, lower []string
}

// NewFiles takes paths with forward slashes.
func NewFiles(names []string) *Files {
	f := &Files{names, make([]string, len(names))}
	for i, n := range names {
		f.lower[i] = strings.ToLower(n)
	}
	return f
}

func (f *Files) Len() int { return len(f.names) }

// Line takes the line off a name: "main.go:12" is main.go and 12.
func Line(q string) (string, int) {
	name, at, _ := strings.Cut(strings.TrimSpace(q), ":")
	at, _, _ = strings.Cut(at, ":") // a compiler's "main.go:12:3"
	n, err := strconv.Atoi(at)
	if err != nil || n < 0 {
		n = 0
	}
	return name, n
}

type scored struct {
	i, n int
}

// Find is the n files that match a search best. Each of its words has to be
// in the path, its letters in order at least; the file's own name counts for
// more than its folders.
func (f *Files) Find(q string, n int) []string {
	words := strings.Fields(strings.ToLower(strings.ReplaceAll(q, `\`, "/")))
	var top []scored
	better := func(a, b scored) int {
		if a.n != b.n {
			return b.n - a.n
		}
		if d := len(f.names[a.i]) - len(f.names[b.i]); d != 0 {
			return d
		}
		return a.i - b.i
	}
next:
	for i, p := range f.lower {
		x := scored{i: i}
		if len(words) == 0 {
			x.n = -strings.Count(p, "/") // the top's first
		}
		base := p[strings.LastIndexByte(p, '/')+1:]
		for _, w := range words {
			s := score(p, base, w)
			if s < 0 {
				continue next
			}
			x.n += s
		}
		if len(top) == n && better(x, top[n-1]) > 0 {
			continue
		}
		at, _ := slices.BinarySearchFunc(top, x, better)
		if len(top) == n {
			top = top[:n-1]
		}
		top = slices.Insert(top, at, x)
	}
	out := make([]string, len(top))
	for i, x := range top {
		out[i] = f.names[x.i]
	}
	return out
}

// score is how well a word of a search matches a path, -1 not at all.
func score(p, base, w string) int {
	if i := strings.Index(base, w); i >= 0 {
		switch {
		case base == w:
			return 1000
		case strings.TrimSuffix(base, path.Ext(base)) == w:
			return 950
		case i == 0:
			return 800
		case !letter(base[i-1]):
			return 700
		}
		return 600
	}
	if i := strings.Index(p, w); i >= 0 {
		if i == 0 || p[i-1] == '/' {
			return 500
		}
		return 400
	}
	if inOrder(base, w) {
		return 200
	}
	if inOrder(p, w) {
		return 100
	}
	return -1
}

func letter(b byte) bool { return 'a' <= b && b <= 'z' || b >= 0x80 }

// inOrder says that w's bytes are in s, in their order.
func inOrder(s, w string) bool {
	for i := range len(w) {
		at := strings.IndexByte(s, w[i])
		if at < 0 {
			return false
		}
		s = s[at+1:]
	}
	return true
}
