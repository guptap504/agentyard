package linktest

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/link"
)

// shelf is what a daemon shares: some with all hosts, some with one. Each card
// says whom it's for.
type shelf struct {
	mu    sync.Mutex
	cards map[string]map[string]int // host → agent → how often it changed
}

func (s *shelf) show(host string, owner bool) []link.Card {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []link.Card{}
	for name, v := range s.cards[host] {
		yes := v%2 == 0
		out = append(out, link.Card{Name: name, Kind: "project", Harness: "h", State: fmt.Sprint("v", v), Description: fmt.Sprintf("for %s, owner %t", host, owner), Stale: &yes, Inbox: &link.Inbox{Queued: v},
			Trace: &link.Trace{Local: "tr-9"}, Task: &link.TaskRef{ID: "t-4", OriginHost: host, OriginID: "t-77"}})
	}
	return out
}

func (s *shelf) change(r *rand.Rand, host string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cards == nil {
		s.cards = map[string]map[string]int{}
	}
	if s.cards[host] == nil {
		s.cards[host] = map[string]int{}
	}
	name := []string{"web", "api", "web/review", "web/review#2", "a.b", "тест", "x*>"}[r.IntN(7)]
	if r.IntN(3) == 0 {
		delete(s.cards[host], name)
	} else {
		s.cards[host][name]++
	}
}

// seen is cards as text, by name.
func seen(cards []link.Card) string {
	var out []string
	for _, c := range cards {
		task, trace := "", ""
		if c.Task != nil {
			task = c.Task.Local
		}
		if c.Trace != nil {
			trace = c.Trace.Local
		}
		b, _ := json.Marshal(c.Inbox)
		out = append(out, fmt.Sprintf("%s %s %q %v %s task %s trace %s", c.Name, c.State, c.Description, c.Stale != nil && *c.Stale, b, task, trace))
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// shared waits until at has of from exactly what from shares with it.
func (n *network) shared(t *testing.T, at, from *daemon, s *shelf) {
	t.Helper()
	owner := slices.ContainsFunc(hostsNow(at), func(h string) bool { return h == ">"+from.name })
	want := s.show(at.name, owner)
	for i := range want { // as it reads there: the trace from's, the task at's own
		want[i].Trace.Local, want[i].Task.Local = "tr-9@"+from.name, "t-77"
	}
	var got string
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		at.book.mu.Lock()
		got = seen(at.cards[from.name])
		at.book.mu.Unlock()
		if got == seen(want) {
			break
		}
		if time.Now().After(end) {
			t.Errorf("%s has of %s\n%s\nand should have\n%s", at.name, from.name, got, seen(want))
			return
		}
	}
	at.book.mu.Lock()
	defer at.book.mu.Unlock()
	if agents := at.agents[from.name]; owner && !slices.Equal(agents, []string{from.name + "-one", from.name + "-two"}) {
		t.Errorf("%s knows %q as the agents of %s", at.name, agents, from.name)
	} else if !owner && agents != nil {
		t.Errorf("%s was told %s's agents, %q, and isn't their owner", at.name, from.name, agents)
	}
}

func hostsNow(d *daemon) (out []string) {
	d.hmu.Lock()
	defer d.hmu.Unlock()
	for _, h := range d.hosts {
		if h.URL != "" {
			out = append(out, ">"+h.Name)
		} else {
			out = append(out, h.Name)
		}
	}
	return out
}

// Cards come, change and go while the links do too: each host ends up with
// what's shared with it, and never had a card that was for another.
func TestCards(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		n, a, b, c := three(t)
		quickly(a, b, c)
		shelves := map[*daemon]*shelf{}
		for _, d := range []*daemon{a, b, c} {
			s := &shelf{}
			shelves[d], d.shares = s, s.show
			d.peek = func(host string, cards []link.Card) {
				for _, x := range cards {
					if !strings.HasPrefix(x.Description, "for "+d.name+", ") {
						d.wrong = append(d.wrong, fmt.Sprintf("it has a card of %s that's %s", host, x.Description))
					}
				}
			}
		}
		n.faults(breaking(r, pick(10, 30, 100)))
		for _, d := range []*daemon{b, a, c} {
			d.start()
		}
		for range pick(100, 400, 3000) {
			d := []*daemon{a, b, b, c}[r.IntN(4)]
			for _, host := range hostsNow(d) {
				shelves[d].change(r, strings.TrimPrefix(host, ">"))
			}
			d.link().CardsChanged()
			if r.IntN(15) == 0 {
				n.cut()
			}
			if r.IntN(60) == 0 {
				d.close()
				d.start()
			}
			time.Sleep(time.Duration(r.IntN(6)) * time.Millisecond)
		}
		for _, x := range [][2]*daemon{{a, b}, {b, a}, {c, b}, {b, c}} {
			n.shared(t, x[0], x[1], shelves[x[1]])
		}
		// The last card goes too.
		for d, s := range shelves {
			s.mu.Lock()
			s.cards = nil
			s.mu.Unlock()
			d.link().CardsChanged()
		}
		for _, x := range [][2]*daemon{{a, b}, {b, a}, {c, b}, {b, c}} {
			n.shared(t, x[0], x[1], shelves[x[1]])
		}
		n.check(t)
	})
}

// A daemon that takes a moment to list its cards as the link comes up, while
// one of them changes: what it listed first doesn't win.
func TestCardsListedSlowly(t *testing.T) {
	t.Parallel()
	whole(t)
	n, a, b := pair(t)
	s := &shelf{cards: map[string]map[string]int{"a": {"web": 1}}}
	var listed atomic.Bool
	listing := make(chan struct{})
	b.shares = func(host string, owner bool) []link.Card {
		cards := s.show(host, owner)
		if !listed.Swap(true) {
			close(listing)
			time.Sleep(300 * time.Millisecond)
		}
		return cards
	}
	b.start()
	a.start()
	<-listing
	s.mu.Lock()
	s.cards["a"]["web"] = 2
	s.mu.Unlock()
	b.link().CardsChanged()
	time.Sleep(500 * time.Millisecond)
	n.shared(t, a, b, s)
}

// A card changes while the line is full, so that what isn't kept is dropped:
// the other side has it once there's room, without another change.
func TestCardsWhenTheLineIsFull(t *testing.T) {
	t.Parallel()
	whole(t)
	n, a, b := pair(t)
	s := &shelf{cards: map[string]map[string]int{"a": {"web": 1, "api": 1}}}
	b.shares = s.show
	b.start()
	a.start()
	linked(t, a, b)
	n.shared(t, a, b, s)
	n.each("", "", func(l *line) { l.hold(true) })
	sent := 0
	for sent < 50_000 && b.link().SendProgress("a", link.ProgressParams{TaskID: "t-1", Message: strings.Repeat("x", 1000)}) {
		sent++
	}
	s.mu.Lock()
	s.cards["a"]["web"] = 2
	s.mu.Unlock()
	b.link().CardsChanged()
	time.Sleep(200 * time.Millisecond)
	n.each("", "", func(l *line) { l.hold(false) })
	time.Sleep(500 * time.Millisecond)
	b.link().CardsChanged() // as the daemon says every few seconds
	n.shared(t, a, b, s)
	if sent == 50_000 {
		t.Log("the line never filled")
	}
}
