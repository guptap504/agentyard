package matrix

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// use is what a process uses now. Private is its memory that's its alone
// (macOS: the footprint; Linux: its proportional share; Windows: private
// bytes); -1 is what this system doesn't say.
type use struct {
	RSS, Private float64 // KiB
	CPU          float64 // seconds since it started
	Threads, FDs int
}

// sampler writes what the test's processes use to a CSV every 2 seconds, a
// line for each part, and the disk of the test's folders every 30:
//
//	t_s,part,agent,pids,rss_kb,pss_kb,cpu_s,threads,fds
type sampler struct {
	w     *world
	mu    sync.Mutex
	out   *os.File
	began time.Time
	stop  chan struct{}
	done  chan struct{}
	last  []line
	kept  []point
	there *os.File // the same of another machine
}

// line is a part's sums at one time; cell its agent.
type line struct {
	Part, Agent string
	PIDs        int
	use
}

// point is a phase's end, for the summary.
type point struct {
	What  string
	Lines []line
	Disk  map[string]int64
}

const sampleHead = "t_s,part,agent,pids,rss_kb,pss_kb,cpu_s,threads,fds"

// sampled samples until the test ends, to AGENTYARD_MATRIX_RES/<test>.csv;
// with no such variable nothing is measured.
func (w *world) sampled() {
	dir := os.Getenv("AGENTYARD_MATRIX_RES")
	if dir == "" || w.s != nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, w.t.Name()+".csv"))
	if err != nil {
		w.t.Fatal(err)
	}
	s := &sampler{w: w, out: f, began: time.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	fmt.Fprintln(f, sampleHead)
	go s.run()
	w.t.Cleanup(s.end)
	w.s = s
}

func (s *sampler) end() {
	close(s.stop)
	<-s.done
	s.out.Close()
}

func (s *sampler) run() {
	defer close(s.done)
	for i := 0; ; i++ {
		s.once(i%15 == 0)
		select {
		case <-s.stop:
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *sampler) once(disk bool) {
	ls, err := s.w.parts()
	s.mu.Lock()
	defer s.mu.Unlock()
	t := time.Since(s.began).Seconds()
	if err != nil {
		fmt.Fprintf(s.out, "%.1f,mark,sampling failed: %s,,,,,,\n", t, clean(err.Error()))
		return
	}
	s.last = ls
	or := func(v float64) string {
		if v < 0 {
			return ""
		}
		return fmt.Sprintf("%.0f", v)
	}
	for _, l := range ls {
		fmt.Fprintf(s.out, "%.1f,%s,%s,%d,%s,%s,%.2f,%d,%s\n", t, l.Part, clean(l.Agent), l.PIDs, or(l.RSS), or(l.Private), l.CPU, l.Threads, or(float64(l.FDs)))
	}
	if disk {
		for d, kb := range s.w.disk() {
			fmt.Fprintf(s.out, "%.1f,disk,%s,,%d,,,,\n", t, d, kb)
		}
	}
}

func clean(s string) string { return strings.NewReplacer(",", ";", "\n", " ").Replace(s) }

// mark notes what is so from now on.
func (s *sampler) mark(what string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	line := fmt.Sprintf("%.1f,mark,%s,,,,,,\n", time.Since(s.began).Seconds(), clean(what))
	fmt.Fprint(s.out, line)
	if s.there != nil {
		fmt.Fprint(s.there, line)
	}
}

// settle marks a phase, lets it be for a while and keeps its end.
func (s *sampler) settle(what string, long time.Duration) {
	s.mark(what)
	before := s.now()
	time.Sleep(long)
	after := s.now()
	for i, l := range after { // the CPU it takes at rest, not what it took to get here
		cpu := l.CPU
		for _, b := range before {
			if b.Part == l.Part && b.Agent == l.Agent {
				cpu -= b.CPU
			}
		}
		after[i].CPU = max(0, cpu/long.Seconds()*100)
	}
	s.kept = append(s.kept, point{What: what, Lines: after, Disk: s.w.disk()})
}

func (s *sampler) now() []line {
	s.once(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.last)
}

// summary is a table of the phases: private memory where it's known.
func (s *sampler) summary() string {
	parts := []string{"app", "daemon", "rex", "agent", "vm", "other"}
	var b strings.Builder
	b.WriteString("Each part: processes, MB (private where the system says, else resident), CPU % of one core at rest, threads, open files.\n\n| phase | " + strings.Join(parts, " | ") + " | disk MB |\n|" + strings.Repeat("---|", len(parts)+2) + "\n")
	for _, p := range s.kept {
		b.WriteString("| " + p.What + " |")
		for _, name := range parts {
			var sum line
			for _, l := range p.Lines {
				if l.Part != name {
					continue
				}
				sum.PIDs += l.PIDs
				sum.CPU += l.CPU
				sum.Threads += l.Threads
				sum.FDs += max(0, l.FDs)
				if l.Private >= 0 {
					sum.Private += l.Private
				} else {
					sum.Private += l.RSS
				}
			}
			if sum.PIDs == 0 {
				b.WriteString(" - |")
				continue
			}
			fmt.Fprintf(&b, " %d: %.0f MB, %.1f%%, %d, %d |", sum.PIDs, sum.Private/1024, sum.CPU, sum.Threads, sum.FDs)
		}
		fmt.Fprintf(&b, " h %d, m %d, v %d, a %d |\n", p.Disk["h"]/1024, p.Disk["m"]/1024, p.Disk["v"]/1024, p.Disk["a"]/1024)
	}
	return b.String()
}

// parts is what each part of agentyard uses. The CPU of a process that ended
// isn't counted any more, so a part's can fall.
func (w *world) parts() ([]line, error) {
	is, _, err := w.whose()
	if err != nil {
		return nil, err
	}
	var pids []int
	for pid := range is {
		pids = append(pids, pid)
	}
	return sumUp(is, pids)
}

// whose says of each process of this run what it's part of, by its PID.
func (w *world) whose() (map[int]string, []proc, error) {
	all, err := procs()
	if err != nil {
		return nil, nil, err
	}
	is, app := map[int]string{}, 0
	if w.cmd != nil && w.cmd.Process != nil {
		app = w.cmd.Process.Pid
	}
	st := w.in("m", "state") + string(os.PathSeparator)
	for _, p := range all {
		switch _, state, in := strings.Cut(p.Env+" ", st); {
		case p.PID == os.Getpid():
			is[p.PID] = "test"
		case p.PID == app:
			is[p.PID] = "app"
		case strings.HasPrefix(p.Command, w.bin+" daemon"):
			is[p.PID] = "daemon"
		case !strings.Contains(p.Command+p.Env, w.in("m")) && !strings.Contains(p.Command, w.in("v")):
		case strings.Contains(p.Command, " server run ") && strings.Contains(p.Command, w.in("m", "rex")):
			is[p.PID] = "rex"
		case strings.Contains(p.Command, "_boot-vm"):
			is[p.PID] = "vm"
		case strings.HasPrefix(p.Command, "runsc-"): // gVisor's own, which nothing of ours is the parent of
			is[p.PID] = "sandbox"
		case strings.Contains(p.Command, " events"):
			is[p.PID] = "other,rex events" // the daemon's own clients
		case in:
			name, _, _ := strings.Cut(state, string(os.PathSeparator))
			name, _, _ = strings.Cut(name, " ")
			is[p.PID] = "agent," + strings.Trim(name, `"'`)
		}
	}
	for _, p := range all { // a harness that hides its environment (Codex on Linux) has a helper that doesn't
		if a := is[p.PID]; strings.HasPrefix(a, "agent,") && strings.Contains(p.Command, " guest mcp") && is[p.Parent] == "" {
			is[p.Parent] = a
		}
	}
	for grew := true; grew; { // a child is its parent's, unless it's known itself
		grew = false
		for _, p := range all {
			if of := is[p.Parent]; is[p.PID] == "" && of != "" && of != "test" {
				if of == "daemon" || of == "rex" || of == "app" {
					of = "other," + of + "'s child"
				}
				is[p.PID], grew = of, true
			}
		}
	}
	return is, all, nil
}

func sumUp(is map[int]string, pids []int) ([]line, error) {
	uses, err := usesOf(pids)
	if err != nil {
		return nil, err
	}
	sums := map[string]line{}
	for pid, u := range uses {
		l, seen := sums[is[pid]]
		l.Part, l.Agent, _ = strings.Cut(is[pid], ",")
		if !seen {
			l.use = u
		} else {
			l.RSS, l.CPU, l.Threads = l.RSS+u.RSS, l.CPU+u.CPU, l.Threads+u.Threads
			if l.Private = l.Private + u.Private; u.Private < 0 {
				l.Private = -1
			}
			if l.FDs = l.FDs + u.FDs; u.FDs < 0 {
				l.FDs = -1
			}
		}
		l.PIDs++
		sums[is[pid]] = l
	}
	var out []line
	for _, l := range sums {
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b line) int { return strings.Compare(a.Part+","+a.Agent, b.Part+","+b.Agent) })
	return out, nil
}

// disk is what the test's folders take on disk, in KiB: h the home (the
// harnesses' own files), m agentyard's, v smolvm's, a the app's.
func (w *world) disk() map[string]int64 {
	out := map[string]int64{}
	for _, d := range []string{"h", "m", "v", "a"} {
		var sum int64
		_ = filepath.WalkDir(w.in(d), func(p string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				if i, err := e.Info(); err == nil {
					sum += blocks(i)
				}
			}
			return nil
		})
		out[d] = sum / 1024
	}
	return out
}

// TestResources measures what agentyard uses as agents come and go, all by
// clicks. AGENTYARD_MATRIX_RES is the folder for its CSV. It adds no more
// agents once fewer than AGENTYARD_MATRIX_KEEP_FREE MB (3072) can be had.
func TestResources(t *testing.T) {
	if os.Getenv("AGENTYARD_MATRIX_RES") == "" {
		t.Skip("AGENTYARD_MATRIX_RES isn't set")
	}
	many := names("n", 12)
	w := newWorld(t, many)
	w.open()
	s := w.s
	rest := time.Minute
	keep := 3072 // MB
	if n, err := strconv.Atoi(os.Getenv("AGENTYARD_MATRIX_KEEP_FREE")); err == nil {
		keep = n
	}
	s.settle("idle", rest)
	var on []cell
	for i, n := range many {
		if free := freeMemory(); free >= 0 && free < keep {
			t.Logf("only %d MB of memory free: no more agents than %d", free, i)
			break
		}
		c := cell{Name: n, Harness: usual, Isolation: "none", Login: "api_key"}
		if err := w.start(c); err != nil {
			w.picture(n)
			t.Errorf("%s: %v", n, err)
			break
		}
		if _, err := w.hello(c); err != nil {
			t.Errorf("%s: %v", n, err)
		}
		on = append(on, c)
		if i+1 == 1 || i+1 == 5 || i+1 == len(many) {
			s.settle(fmt.Sprintf("agents %d", i+1), rest)
		}
	}
	if len(on) == 0 {
		t.Fatal("no agent")
	}
	if k := len(on); k != 1 && k != 5 && k != len(many) {
		s.settle(fmt.Sprintf("agents %d", k), rest)
	}
	shells, most := 0, 20
	if n, err := strconv.Atoi(os.Getenv("AGENTYARD_MATRIX_SHELLS")); err == nil {
		most = n
	}
	if err := w.show(on[0].Name); err != nil {
		t.Error(err)
	}
	for shells < most {
		if err := w.newShell(on[0], shells+2); err != nil {
			t.Errorf("shell %d: %v", shells+1, err)
			break
		}
		shells++
	}
	s.settle(fmt.Sprintf("terminals %d", shells), rest)
	for _, c := range on {
		if err := w.remove(c, w.in("w", c.Name)); err != nil {
			t.Errorf("removing %s: %v", c.Name, err)
		}
	}
	s.settle("deleted", rest)
	s.settle("idle 5 min end", 5*time.Minute)
	b, _ := json.Marshal(s.kept)
	_ = os.WriteFile(filepath.Join(os.Getenv("AGENTYARD_MATRIX_RES"), "phases.json"), b, 0o644)
	t.Log("\n" + s.summary())
}

// newShell opens one more shell of an agent by its + button, until its
// session has n windows.
func (w *world) newShell(c cell, n int) error {
	label := "New shell, where " + c.Name + " runs"
	if c.Host != "" {
		label += " (on " + c.Host + ")"
	}
	if err := w.click(want{Role: "button", Label: label}); err != nil {
		return err
	}
	return w.until(20*time.Second, fmt.Sprintf("%d windows", n), func() (bool, string) {
		got := len(w.inRex(c.Name))
		return got >= n, fmt.Sprint(got)
	})
}
