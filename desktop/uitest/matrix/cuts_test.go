//go:build !windows

package matrix

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestStartCuts interrupts real starts at every moment: an agent's first
// one, which also makes its sandbox, and its later ones. Whatever happened,
// it's ready after it and answers, in one window and one sandbox, and is
// never left at starting. AGENTYARD_MATRIX_ISO is the isolations to try
// ("none"), AGENTYARD_MATRIX_TRIES how many moments for each interruption
// (3), AGENTYARD_MATRIX_SEED what they're drawn with.
func TestStartCuts(t *testing.T) {
	isos := strings.Fields(cmp.Or(os.Getenv("AGENTYARD_MATRIX_ISO"), "none"))
	tries, _ := strconv.Atoi(cmp.Or(os.Getenv("AGENTYARD_MATRIX_TRIES"), "3"))
	seed, _ := strconv.ParseUint(os.Getenv("AGENTYARD_MATRIX_SEED"), 10, 64)
	if seed == 0 {
		seed = uint64(time.Now().UnixNano() % 1e6)
	}
	t.Log("AGENTYARD_MATRIX_SEED=", seed)
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	openImages(t)
	w := newWorld(t, append([]string{mate}, isos...))
	if slices.Contains(isos, "devcontainer") {
		w.boxes = os.Getenv("AGENTYARD_MATRIX_DOCKER")
		docker, err := exec.LookPath("docker")
		if w.boxes == "" || err != nil {
			t.Skip("AGENTYARD_MATRIX_DOCKER isn't set, or no docker here")
		}
		_ = os.Remove(w.in("b", "docker")) // an earlier run's
		if err := os.Symlink(docker, w.in("b", "docker")); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.noneOfOurs)
	}
	w.vms = slices.Contains(isos, "vm")
	w.open()
	w.pass.Store(true)
	w.logins(usual)
	for _, iso := range isos {
		t.Run(iso, func(t *testing.T) {
			x := &cutter{w: w, c: cell{Name: "cut" + iso[:2], Harness: usual, Isolation: iso}, rnd: rand.New(rand.NewPCG(seed, uint64(len(iso))))}
			x.run(t, tries, only)
		})
	}
}

// cutter is one agent whose starts are cut.
type cutter struct {
	w    *world
	c    cell
	rnd  *rand.Rand
	dir  string
	rows []string
	// kills are when it killed the daemon.
	kills []time.Time
}

// cuts are what can happen to a start. undo is what a person does after it,
// nil if nobody has to do anything.
var cuts = []struct {
	name string
	do   func(x *cutter) error
	undo func(x *cutter) error
}{
	{"stopped", func(x *cutter) error { return x.stopped() }, func(x *cutter) error { x.up(); return nil }},
	{"stopped, started at once", func(x *cutter) error { return x.ay("stop", x.c.Name) }, func(x *cutter) error { x.up(); return nil }},
	// Waited for: till it has begun the old one is idle, and would get what's typed.
	{"restarted", func(x *cutter) error { _, _ = x.w.ay("restart", x.c.Name); return nil }, nil},
	{"started twice", func(x *cutter) error { x.up(); x.up(); return nil }, nil},
	{"agentyard restarts", func(x *cutter) error { return x.ay("daemon", "restart") }, nil},
	{"agentyard is killed", func(x *cutter) error { return x.killed() }, nil},
	{"all is killed", func(x *cutter) error {
		if _, err := x.w.killAll(); err != nil {
			return err
		}
		<-x.w.exit
		x.w.c.Close()
		x.w.open()
		return nil
	}, nil},
	{"its sandbox dies", func(x *cutter) error { return x.sandboxDies() }, func(x *cutter) error {
		// One that was idle has nothing to come back for: it's stopped, and
		// starts when it's wanted.
		if x.w.becomes(x.c.Name, 15*time.Second, "stopped") == nil {
			x.up()
			return x.w.becomes(x.c.Name, 20*time.Second, "starting", "building", "idle")
		}
		return nil
	}},
	{"rex is killed", func(x *cutter) error { return x.kill("rex") }, nil},
}

func (x *cutter) ay(args ...string) error {
	_, err := x.w.ay(args...)
	return err
}

// up asks for a start, and doesn't wait for it.
func (x *cutter) up() { go func() { _, _ = x.w.ay("up", x.c.Name) }() }

// stopped stops it, and checks that it is.
func (x *cutter) stopped() error {
	if err := x.ay("stop", x.c.Name); err != nil {
		return err
	}
	if err := x.w.becomes(x.c.Name, 30*time.Second, "stopped"); err != nil {
		return err
	}
	return x.w.until(30*time.Second, "nothing of it running", func() (bool, string) {
		n, err := x.boxes()
		if err != nil {
			return false, err.Error()
		}
		wins := len(x.w.inRex(x.c.Name))
		return n == 0 && wins == 0, fmt.Sprintf("%d sandboxes, %d windows", n, wins)
	})
}

// killed kills the daemon, which the app starts again: three times in ten
// minutes, and not more.
func (x *cutter) killed() error {
	if err := x.kill("daemon"); err != nil {
		return err
	}
	x.kills = slices.DeleteFunc(x.kills, func(t time.Time) bool { return time.Since(t) > 11*time.Minute })
	if x.kills = append(x.kills, time.Now()); len(x.kills) > 3 {
		return nil // the next command does
	}
	return x.w.until(20*time.Second, "the daemon back, by the app", func() (bool, string) {
		is, _, err := x.w.whose()
		return slices.Contains(slices.Collect(maps.Values(is)), "daemon"), fmt.Sprint("none runs ", err)
	})
}

// kill ends this run's own programs of a kind, with no chance to tidy up.
func (x *cutter) kill(part string) error {
	is, _, err := x.w.whose()
	if err != nil {
		return err
	}
	for pid, of := range is {
		if of == part {
			err = errors.Join(err, syscall.Kill(pid, syscall.SIGKILL))
		}
	}
	return err
}

// sandboxDies ends the agent's VM, container or sandbox from outside, if it
// has one by now; without one, all of the agent's programs.
func (x *cutter) sandboxDies() error {
	switch x.c.Isolation {
	case "devcontainer":
		if b, err := x.w.container(x.c.Name); err != nil || b.Status != "running" {
			return err
		} else if _, err := x.w.docker("kill", b.ID); err != nil && !strings.Contains(err.Error(), "not running") {
			return err
		}
		return nil
	case "vm":
		return x.kill("vm")
	case "gvisor":
		all, err := procs()
		for _, p := range all {
			if strings.Contains(p.Command, "runsc-sandbox") && strings.Contains(p.Command, x.w.in("m")) {
				_ = syscall.Kill(p.PID, syscall.SIGKILL)
			}
		}
		return err
	}
	ps, err := x.w.of(x.c)
	for _, p := range ps {
		_ = syscall.Kill(p.PID, syscall.SIGKILL)
	}
	return err
}

// boxes is how many sandboxes run for it.
func (x *cutter) boxes() (int, error) {
	switch x.c.Isolation {
	case "vm":
		is, _, err := x.w.whose()
		n := 0
		for _, of := range is {
			if of == "vm" {
				n++
			}
		}
		return n, err
	case "devcontainer":
		out, err := x.w.docker("ps", "-q", "--filter", x.w.ours())
		return len(strings.Fields(out)), err
	case "gvisor":
		b, err := x.w.sandbox(x.c.Name)
		if b.Status == "running" {
			return 1, err
		}
		return 0, err
	}
	return 0, nil
}

// well waits until it's ready, and checks that it answers and that there's
// one of it. How it got there is the note: by itself, or started again by
// hand after it said why it couldn't.
func (x *cutter) well(long time.Duration) (string, error) {
	note, began := "by itself", time.Now()
	_, err := x.w.ready(x.c, long)
	if card, e := x.w.card(x.c.Name); err != nil && e == nil && card.State == "error" && card.StartError != "" {
		note = "said: " + tail(card.StartError, 160) + "; started by hand"
		x.up()
		_ = x.w.becomes(x.c.Name, 20*time.Second, "starting", "idle")
		_, err = x.w.ready(x.c, long)
	}
	if err != nil {
		return note, err
	}
	note += fmt.Sprintf(", %.0f s", time.Since(began).Seconds())
	said, err := x.w.hello(x.c)
	if said != "" {
		note += ", " + said
	}
	if err != nil {
		return note, err
	}
	if n := len(x.w.inRex(x.c.Name)); n != 1 {
		return note, fmt.Errorf("it has %d windows", n)
	}
	n, err := x.boxes()
	if err == nil && x.c.boxed() && n != 1 {
		err = fmt.Errorf("%d sandboxes run", n)
	}
	return note, err
}

// wipe takes it out with its sandbox and adds it anew, so that the next
// start makes one.
func (x *cutter) wipe() error {
	if x.dir == "" {
		dir, _, err := x.w.project(x.c)
		if err != nil {
			return err
		}
		x.dir = dir
	} else if err := x.ay("remove", x.c.Name, "--purge"); err != nil {
		return err
	}
	return x.ay("add", x.dir, "--name", x.c.Name, "--harness", x.c.Harness, "--isolation", x.c.Isolation, "--no-detect")
}

func (x *cutter) run(t *testing.T, tries int, only []string) {
	defer func() { t.Log("\n" + strings.Join(x.rows, "\n")) }()
	// The first one of all also gets its programs and builds its image or
	// template, which takes the longest: it's cut again and again on its way.
	if err := x.wipe(); err != nil {
		t.Fatal(err)
	}
	if len(only) == 0 {
		x.up()
		for i := range cuts {
			c := cuts[(i*5+2)%len(cuts)] // in a mixed order
			x.cut(t, "very first", i, time.Duration(2+3*i)*time.Second, c.name, c.do, c.undo, false)
		}
	} else {
		x.up()
	}
	if note, err := x.well(10 * time.Minute); err != nil {
		t.Fatalf("the very first start: %s: %v", note, err)
	} else {
		x.rows = append(x.rows, "very first start | "+note)
	}
	for _, anew := range []bool{true, false} {
		kind := map[bool]string{true: "its sandbox anew", false: "again"}[anew]
		ready := func() error {
			if anew {
				if err := x.ay("stop", x.c.Name); err != nil {
					return err
				}
				return x.wipe()
			}
			return x.stopped()
		}
		if err := ready(); err != nil {
			t.Errorf("%s: %v", kind, err)
			return
		}
		at := time.Now()
		x.up()
		if note, err := x.well(3 * time.Minute); err != nil {
			t.Errorf("%s, nothing cut: %s: %v", kind, note, err)
			return
		}
		took := min(time.Since(at), 40*time.Second) // with its first answer: some cuts come after the start
		for _, c := range cuts {
			if len(only) > 0 && !slices.ContainsFunc(only, func(o string) bool { return strings.HasSuffix(strings.ReplaceAll(c.name, " ", "-"), o) }) {
				continue
			}
			for i := range tries {
				if err := ready(); err != nil {
					t.Errorf("%s, %s %d: getting there: %v", kind, c.name, i, err)
					return
				}
				// One moment in each of as many parts of it.
				part := took / time.Duration(tries)
				after := part*time.Duration(i) + time.Duration(x.rnd.Int64N(int64(part)))
				x.up()
				if !x.cut(t, kind, i, after, c.name, c.do, c.undo, true) {
					return
				}
			}
		}
	}
}

// cut lets a start go on for a while, interrupts it and, if it's to be seen
// through, checks the agent.
func (x *cutter) cut(t *testing.T, kind string, i int, after time.Duration, name string, do, undo func(*cutter) error, through bool) bool {
	time.Sleep(after)
	what := fmt.Sprintf("%s | %s | after %.1f s", kind, name, after.Seconds())
	was := "?"
	if s, err := x.w.status(); err == nil {
		was = string(s.Live[x.c.Name].State)
	}
	err := do(x)
	if err == nil && undo != nil {
		err = undo(x)
	}
	note := ""
	if err == nil && through {
		note, err = x.well(3 * time.Minute)
	}
	if err != nil {
		x.w.picture(fmt.Sprintf("%s-%s-%d", x.c.Name, strings.ReplaceAll(name, " ", "-"), i))
		b, _ := os.ReadFile(x.w.in("m", "agentyardd.log"))
		t.Errorf("%s (it was %s): %v\nthe daemon's log ends:\n%s", what, was, err, tail(string(b), 2500))
	}
	x.rows = append(x.rows, fmt.Sprintf("%s | was %s | %s | %v", what, was, note, err))
	return err == nil
}
