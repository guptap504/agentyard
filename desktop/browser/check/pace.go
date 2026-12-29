//go:build e2e && (darwin || windows || linux)

package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// seenAt is a picture: when it was shown, and how far the page is scrolled.
type seenAt struct {
	at float64
	y  int
	w  int // twice its width
	h  int
	of []byte // some columns of it, with looks
}

var looks bool // keep the columns, for pages that don't say where they are

// pace scrolls pages at one speed and tells how evenly they move, by the
// screen's refreshes: what a picture between two of them showed isn't seen.
func pace(u func(string) string, _, dir string) {
	if url := os.Getenv("CHECK_DRAG"); url != "" {
		if !strings.Contains(url, ":") {
			url = u("/" + url)
		}
		drag(url, dir)
		return
	}
	if url := os.Getenv("CHECK_MOVE"); url != "" {
		move(url, dir)
		return
	}
	if url := os.Getenv("CHECK_URL"); url != "" {
		visit(url, dir)
		return
	}
	for _, name := range []string{"long", "heavy"} {
		p := open(u("/" + name))
		p.title("a "+name+" page", name)
		time.Sleep(time.Second)
		from := 0
		for _, step := range []int{8, -8, 8} {
			from = scroll(p, name, from, step)
		}
		if name == "heavy" {
			slides(p)
		}
		do(p.Close)
	}
}

// slides has the page get narrower and wider in steps, as beside the app's
// sidebar, and tells the widths it was painted in.
func slides(p *seenPage) {
	for _, on := range []bool{true, false} {
		got := watched(func() {
			win.Update(func() {
				by := 256
				if on {
					by = -by
				}
				p.Slide(by)
				aside.Set(on)
			})
			time.Sleep(700 * time.Millisecond)
		})
		var at []string
		widths := map[int]bool{}
		for i, g := range got {
			if i == 0 || g.w != got[i-1].w {
				at = append(at, fmt.Sprintf("%d wide after %.0f ms", g.w/2, (g.at-got[0].at)*1000))
			}
			widths[g.w] = true
		}
		check("beside a slide the page is laid out once", func() bool { return len(widths) <= 2 && len(widths) > 0 }, func() string { return strings.Join(at, ", ") })
		fmt.Println("      ", strings.Join(at, ", "))
	}
}

// drag has the window get larger and smaller as someone drags its corner, and
// tells how far the page and its picture are behind the window at each of the
// screen's refreshes.
func drag(url, dir string) {
	p := open(url)
	defer func() { do(p.Close) }()
	check("it loads", func() bool { return p.at().Title != "" && !p.at().Loading }, func() string { return fmt.Sprintf("%+v", p.at()) })
	time.Sleep(3 * time.Second)
	do(func() { shownWidth, _ = sizeOf(p) }) // it's been on the screen for a while
	held := true
	do(func() { hold(func() bool { return held }) })
	const steps = 180
	var room, off, gaps []float64
	n, was := 0, 0.0

	var stop func() []float64
	got := watched(func() {
		stop = refreshes(func() {
			if n > 0 && n <= steps { // what the last step came to
				w, _ := sizeOf(p)
				room = append(room, math.Abs(windowWidth()-100-w))
				off = append(off, math.Abs(w-shownWidth))
				gaps = append(gaps, (now()-was)*1000)
			}
			was = now()
			if n++; n > steps {
				held = false
				return
			}
			by := 7.0
			if n/45%2 == 1 {
				by = -by
			}
			grow(by, by/2)
		})

		for until := time.Now().Add(20 * time.Second); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
			over := false
			if do(func() { over = n > steps }); over {
				break
			}
		}
		time.Sleep(time.Second)
		stop()
	})
	if len(gaps) == 0 || len(got) == 0 {
		check("the window is dragged", func() bool { return false }, func() string { return fmt.Sprintf("%d steps, %d pictures", len(gaps), len(got)) })
		return
	}
	for _, l := range [][]float64{room, off, gaps} {
		slices.Sort(l)
	}
	q := func(l []float64, at float64) float64 { return l[int(at*float64(len(l)-1))] }
	for _, x := range []struct {
		what string
		l    []float64
	}{{"px the page is behind the window", room}, {"px its picture is off", off}, {"ms between steps", gaps}} {
		fmt.Printf("      %s: middle %.0f, 90%% %.0f, most %.0f\n", x.what, q(x.l, .5), q(x.l, .9), q(x.l, 1))
	}
	picture(win, filepath.Join(dir, "dragged.png"))
	var w, h, window float64
	do(func() { w, h = sizeOf(p); window = windowWidth() })
	last := got[len(got)-1]
	fmt.Printf("      %d steps, %d pictures\n", len(gaps), len(got))
	check("in the end the page fills its room", func() bool { return fills(last.w/2, w) && fills(last.h, h) && math.Abs(window-100-w) < .01 }, func() string { return fmt.Sprint(last.w/2, last.h, w, h, window) })
}

// fills: a picture ends with a whole pixel, which a scale like 1.25 has beyond
// the room's last point.
func fills(picture int, room float64) bool {
	over := float64(picture) - room
	return over > -1 && over < 2
}

// shownWidth is of the last picture; watched keeps it.
var shownWidth float64

const scrolls = 240

func scroll(p *seenPage, name string, from, step int) int {
	n := 0
	var on []float64
	sent := map[int]float64{}
	got := watched(func() {
		stop := refreshes(func() {
			if n++; n <= scrolls {
				sent[from+n*step] = now()
				wheel(p, int32(-step))
			}
		})
		time.Sleep(4300 * time.Millisecond)
		on = stop()
	})
	to := from + scrolls*step
	var late []float64
	moves, phase := map[int]int{}, []float64{}
	j, y, last := 0, from, from
	for _, t := range on {
		for j < len(got) && got[j].at < t {
			if s, ok := sent[got[j].y]; ok && got[j].y != y {
				late = append(late, (got[j].at-s)*1000)
				phase = append(phase, (t-got[j].at)*1000)
			}
			y = got[j].y
			j++
		}
		if y != from && last != from && y != to {
			moves[(y-last)/(step/8)]++
		}
		last = y
	}
	if len(late) == 0 {
		check("a page scrolls", func() bool { return false }, func() string { return fmt.Sprint(len(got), " pictures") })
		return to
	}
	slices.Sort(late)
	slices.Sort(phase)
	uneven := 0
	var by []string
	for d, n := range moves {
		if d != 8 {
			uneven += n
		}
		by = append(by, fmt.Sprintf("%d px ×%d", d, n))
	}
	slices.Sort(by)
	fmt.Printf("      %s: %d uneven of %d (%s); scroll to picture %.1f ms (most %.1f), and %.1f to %.1f before the refresh\n",
		name, uneven, len(late), strings.Join(by, ", "), late[len(late)/2], late[len(late)-1], phase[0], phase[len(phase)-1])
	return to
}

var columns = []float64{.15, .3, .4, .5, .6, .75, .85}

// moved is how many lines b is scrolled from a, up to most.
func moved(a, b []byte, most int) int {
	h := len(a) / len(columns)
	best, least := 0, math.MaxInt
	for d := range most + 1 {
		sum := 0
		for c := range columns {
			for y := 0; y < h-most; y += 2 {
				v := int(a[c*h+y+d]) - int(b[c*h+y])
				sum += min(max(v, -v), 40) // what moves by itself counts little
			}
		}
		if sum < least {
			best, least = d, sum
		}
	}
	return best
}

// visit scrolls a page of the web down, and tells how evenly it moves.
func visit(url, dir string) {
	p := open(url)
	defer func() { do(p.Close) }()
	check("it loads", func() bool { return p.at().Title != "" && !p.at().Loading }, func() string { return fmt.Sprintf("%+v", p.at()) })
	time.Sleep(4 * time.Second)
	picture(win, filepath.Join(dir, "page.png"))
	looks = true
	n := 0
	var on []float64
	got := watched(func() {
		stop := refreshes(func() {
			if n++; n > 5 && n <= 5+scrolls {
				wheel(p, -8)
			}
		})
		time.Sleep(4300 * time.Millisecond)
		on = stop()
	})
	moves := map[int]int{}
	j, none, more := 0, 0, 0
	var last, now []byte
	for i, t := range on {
		k := j
		for j < len(got) && got[j].at < t {
			now = got[j].of
			j++
		}
		if i > 10 && i < scrolls {
			if j == k {
				none++
			} else if j > k+1 {
				more++
			}
			if len(last) == len(now) && len(now) > 0 {
				moves[moved(last, now, 60)/2]++
			}
		}
		last = now
	}
	if d := os.Getenv("CHECK_EACH"); d != "" {
		var l []string
		for i, g := range got {
			if i > 0 {
				l = append(l, fmt.Sprintf("%.0f:%d", (g.at-got[0].at)*1000, moved(got[i-1].of, g.of, 60)/2))
			}
		}
		fmt.Println(strings.Join(l, " "))
	}
	fmt.Printf("      %s\n      %d refreshes: %d without a new picture, %d with two; moved (px: times) %v\n", p.at().Title, scrolls-11, none, more, moves)
}

// move drags on a page and turns the wheel there, for a map or a drawing that
// does something with both, and tells how many refreshes had a new picture.
func move(url, dir string) {
	p := open(url)
	defer func() { do(p.Close) }()
	time.Sleep(15 * time.Second) // a map takes its time
	run := func(name string, each func(n int)) {
		n := 0
		var on []float64
		got := watched(func() {
			stop := refreshes(func() { n++; each(n) })
			time.Sleep(5 * time.Second)
			on = stop()
		})
		j, none, row, most := 0, 0, 0, 0
		for _, t := range on {
			k := j
			for j < len(got) && got[j].at < t {
				j++
			}
			if row++; j > k {
				row = 0
			} else {
				none++
			}
			most = max(most, row)
		}
		fmt.Printf("      %s: %d pictures in %d refreshes, %d without one, %d in a row at most\n", name, len(got), len(on), none, most)
	}
	x, y := 500.0, 350.0
	do(func() { grab(p, x, y) })
	run("dragged", func(n int) {
		by := 8.0
		if n/40%2 == 1 {
			by = -by
		}
		x, y = x+by, y+by/2
		pull(p, x, y)
	})
	do(func() { letGo(p, x, y) })
	picture(win, filepath.Join(dir, "moved.png"))
	fmt.Println("     ", p.at().Title)
	time.Sleep(time.Second)
	run("zoomed", func(n int) {
		by := int32(-6)
		if n/60%2 == 1 {
			by = 6
		}
		turn(p, by)
	})
	check("the page lives", func() bool { return p.mark("gone") == "" }, func() string { return p.mark("gone") })
}
