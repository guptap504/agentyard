package browser

import (
	"time"

	"github.com/guptap504/agentyard/desktop/ui/app"
)

// NewAt is New by another clock.
func NewAt(a *app.App, now func() time.Time, after func(time.Duration, func()) func()) app.Feature {
	return with(a, clock{now, after})
}

var Address = address

const (
	KeepLast, KeepFor = keepLast, keepFor
	SaveAfter         = saveAfter
)

// Hurry makes agents' calls give up soon.
func Hurry(step, stuck time.Duration) (back func()) {
	s, u := stepWait, stuckFor
	stepWait, stuckFor = step, stuck
	return func() { stepWait, stuckFor = s, u }
}

const MaxHistory = maxHistory

// Been is a page of a history, for tests.
type Been = visited

// Past is a history of its own.
type Past struct{ h *history }

func PastOf(now time.Time, pages ...Been) Past {
	b := &browser{clock: clock{now: func() time.Time { return now }}, files: openFiles(""), been: map[string]*history{}}
	h := b.past("")
	for _, v := range pages {
		if v.read() {
			h.pages[v.URL] = &v
		}
	}
	return Past{h}
}

func (p Past) Find(typed string) (out []string) {
	for _, v := range p.h.find(typed) {
		out = append(out, v.URL)
	}
	return out
}

func (p Past) Complete(typed string) (rest, to string) {
	c := p.h.complete(typed)
	return c.rest, c.to
}

var Readable = readable

// Files writes and reads a history's file.
type Files struct{ f *files }

func FilesIn(dir string) Files { return Files{openFiles(dir)} }
func (x Files) Keep(n int, pages ...*Been) error {
	return x.f.keep("", n, savedHistory{Pages: pages})
}
func (x Files) Read() []*Been { return x.f.history("").Pages }
