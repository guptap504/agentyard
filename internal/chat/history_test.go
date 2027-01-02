package chat

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// history is what happens to a computer, the machine that stands in for it and
// the link between them, by chance, while the user writes. What was done is
// noted, for when something's wrong.
type history struct {
	*box
	rnd       *rand.Rand
	did       []string
	up, there bool // the computer runs, the other machine does
	wrote     []string
	began     time.Time
}

func (h *history) note(what string) {
	h.did = append(h.did, fmt.Sprintf("%5d ms  %s", time.Since(h.began).Milliseconds(), what))
}

// linked tells the computer what it would see of the other machine's agents.
func (h *history) linked() {
	h.mu.Lock()
	on := !h.cut && h.there
	h.mu.Unlock()
	h.rig.y.do(func() {
		if h.rig.y.live["far@box"] = (registry.Live{State: state.Idle}); !on {
			h.rig.y.live["far@box"] = registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown}
		}
	})
}

// killed ends a machine at once: what it still wrote to its disk as it ended
// isn't there.
func (h *history) killed(home string, end func()) {
	kept := filepath.Join(h.T.TempDir(), "kept")
	if err := os.CopyFS(kept, os.DirFS(home)); err != nil {
		h.Fatal(err)
	}
	end()
	if err := os.RemoveAll(home); err != nil {
		h.Fatal(err)
	}
	if err := os.CopyFS(home, os.DirFS(kept)); err != nil {
		h.Fatal(err)
	}
}

func (h *history) cuts(on bool) { h.set(func() { h.cut = on || !h.there }) }

func (h *history) step() {
	switch h.rnd.IntN(14) {
	case 0, 1, 2, 3, 4:
		to := []string{"web", "web", "web/report", "far@box"}[h.rnd.IntN(4)]
		m := fmt.Sprintf("m%d", len(h.wrote))
		h.wrote = append(h.wrote, to+": "+m)
		h.note("wrote " + to + " " + m)
		h.tg.write(mine, "@"+to+" "+m)
	case 5:
		if h.up {
			if h.rnd.IntN(2) == 0 {
				h.note("the computer is off")
				h.rig.end()
			} else {
				h.note("the computer is killed")
				h.killed(h.mac, h.rig.end)
			}
			h.up = false
		}
	case 6, 7:
		if !h.up {
			h.note("the computer is back")
			h.rig.start()
			h.up = true
		}
	case 8:
		cut := h.rnd.IntN(2) == 0
		h.note(fmt.Sprint("the link is down: ", cut))
		h.cuts(cut)
		h.linked()
	case 9:
		if h.there {
			h.there = false
			h.cuts(true)
			h.linked()
			if h.rnd.IntN(2) == 0 {
				h.note("box is off")
				h.end()
			} else {
				h.note("box is killed")
				h.killed(h.home, h.end)
			}
		} else {
			h.note("box is on")
			h.begin()
			h.there = true
			h.cuts(false)
			h.linked()
		}
	case 10:
		h.note("answers are lost for a moment")
		h.set(func() { h.lose = true })
		time.Sleep(time.Duration(h.rnd.Int64N(int64(gone / 2))))
		h.set(func() { h.lose = false })
	case 11, 12: // what's for its agent then waits at both
		h.note("box's agents can't be seen, though box can be asked")
		h.rig.y.do(func() {
			h.rig.y.live["far@box"] = registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown}
		})
	case 13:
		h.note("a while goes by")
		time.Sleep(time.Duration(h.rnd.IntN(3000)) * time.Millisecond)
	}
	time.Sleep(time.Duration(h.rnd.IntN(200)) * time.Millisecond)
}

// got is every message that an agent got, by who it's for as the computer
// calls it.
func (h *history) got() []string {
	var out []string
	h.rig.y.do(func() { out = append(out, h.rig.y.sent...) })
	h.y.do(func() {
		for _, s := range h.y.sent {
			to, m, _ := strings.Cut(s, ": ")
			out = append(out, to+"@box: "+m)
		}
	})
	slices.Sort(out)
	return out
}

// Whatever happens to the two machines and the link, in any order: once they
// see each other again, the computer alone listens, and each message got to
// its agent, once. AGENTYARD_HISTORIES is how many are tried, and
// AGENTYARD_HISTORY the one to try.
func TestHistories(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("AGENTYARD_HISTORIES"))
	n = max(n, 40)
	first := uint64(1)
	if n > 40 {
		first = uint64(time.Now().UnixNano() % 1e9)
	}
	if one, err := strconv.ParseUint(os.Getenv("AGENTYARD_HISTORY"), 10, 64); err == nil {
		first, n = one, 1
	}
	sem := make(chan bool, 4)
	for seed := first; seed < first+uint64(n); seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			sem <- true
			defer func() { <-sem }()
			clocked(t, func(t *testing.T) { testHistory(t, seed) })
		})
	}
}

func testHistory(t *testing.T, seed uint64) {
	h := &history{box: newBox(t), rnd: rand.New(rand.NewPCG(seed, 0)), up: true, there: true, began: time.Now()}
	for range 6 + h.rnd.IntN(25) {
		h.step()
	}
	h.note("all is well again")
	if !h.there {
		h.begin()
		h.there = true
	}
	h.set(func() { h.cut = false })
	h.linked()
	if !h.up {
		h.rig.start()
	}
	want := slices.Sorted(slices.Values(h.wrote))
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && !slices.Equal(h.got(), want); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(3 * gone)
	wrong := ""
	if got := h.got(); !slices.Equal(got, want) {
		count := map[string]int{}
		for _, m := range want {
			count[m]--
		}
		for _, m := range got {
			count[m]++
		}
		for m, n := range count {
			if n != 0 {
				wrong += fmt.Sprintf("%s got there %d times\n", m, n+1)
			}
		}
	}
	h.svc.sync.Lock()
	for _, x := range h.svc.stands {
		if x.room != nil {
			wrong += "box still listens\n"
		}
	}
	h.svc.sync.Unlock()
	if i := h.info(); !i.On || i.Trouble != "" || !i.Stands {
		wrong += fmt.Sprintf("the computer: %+v\n", i)
	}
	if wrong != "" {
		t.Errorf("history %d:\n%s\n%s\n%s", seed, wrong, strings.Join(h.did, "\n"), h.tg.all())
	}
}
