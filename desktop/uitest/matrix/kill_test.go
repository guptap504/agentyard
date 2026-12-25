package matrix

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestHardKill ends the app, the daemon, Rex and two agents at one moment as
// one of them works on a task of the other's, and starts the app again: with
// nobody's help the agents run on in the same conversation, the task gets its
// answer, and the settings and shells are there. It's as near as a test comes
// to the power going; what the system hadn't written to the disk yet, which
// that loses, a kill doesn't.
func TestHardKill(t *testing.T) {
	w := newWorld(t, []string{mate, "one"})
	var held sync.Once
	var pings atomic.Int64 // the most "ping-one" in a question: with what was said before, there are two
	var armed atomic.Bool  // the home of a run before has a conversation like it
	working, let := make(chan struct{}), make(chan struct{})
	defer closeOnce(let)
	w.front.Before = func(r *http.Request) { // the task's model takes its time
		b, err := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(b))
		if n := int64(bytes.Count(b, []byte("ping-one"))); n > pings.Load() {
			pings.Store(n)
		}
		if err != nil || !armed.Load() || !bytes.Contains(b, []byte("from "+mate+" · task")) {
			return
		}
		held.Do(func() { close(working) })
		select {
		case <-let:
		case <-r.Context().Done():
		}
	}
	w.open()
	own := harness.DefaultName()
	m := cell{Name: mate, Harness: own, Isolation: "none", Login: "api_key"}
	c := cell{Name: "one", Harness: own, Isolation: "none", Login: "api_key"}
	r := &ran{w: w, row: row{cell: c}}
	r.row.Name = "hard-kill"
	was, mesh, id := map[string][]int{}, "", ""

	r.do("working", true, func() (string, error) {
		for _, x := range []cell{m, c} {
			if err := w.start(x); err != nil {
				return "", err
			}
			if _, err := w.hello(x); err != nil {
				return "", err
			}
		}
		if err := w.link(c.Name, mate); err != nil {
			return "", err
		}
		if err := w.palettePick("Theme: dark"); err != nil {
			return "", err
		}
		if err := w.show(c.Name); err != nil {
			return "", err
		}
		if err := w.newShell(c, 2); err != nil {
			return "", err
		}
		armed.Store(true)
		from := w.logAt()
		for try := 0; w.askedModel(from, "ask-"+c.Name) == ""; try++ { // its terminal may not show the window yet
			if try == 4 {
				return "", errors.New("what's typed doesn't get to the model")
			}
			if err := w.types(mate, "ask-"+c.Name, "Enter"); err != nil {
				return "", err
			}
			time.Sleep(6 * time.Second)
		}
		select {
		case <-working:
		case <-time.After(2 * time.Minute):
			return "", errors.New("the task didn't get to its model: " + tail(w.log(from), 1500))
		}
		if err := errors.Join(w.becomes(mate, time.Minute, "working"), w.becomes(c.Name, time.Minute, "working")); err != nil {
			return "", err
		}
		s, err := w.status()
		if err != nil {
			return "", err
		}
		for _, x := range s.Tasks {
			if x.To == c.Name {
				id = x.TaskID
			}
		}
		if id == "" {
			return "", errors.New("the daemon knows no task")
		}
		for _, x := range []cell{m, c} {
			if was[x.Name], err = w.pids(x, w.in("w", x.Name)); err != nil {
				return "", err
			}
		}
		b, err := os.ReadFile(w.in("m", "mesh.yaml"))
		mesh = string(b)
		return "both work, " + id, err
	})
	r.do("killed", true, func() (string, error) {
		n, err := w.killAll()
		if err != nil {
			return "", err
		}
		<-w.exit
		w.c.Close()
		return fmt.Sprint(n, " processes"), nil
	})
	closeOnce(let)
	r.do("back by themselves", true, func() (string, error) {
		at := time.Now()
		w.open()
		for _, x := range []cell{m, c} {
			if _, err := w.ready(x, 3*time.Minute); err != nil {
				return "", err
			}
			now, err := w.pids(x, w.in("w", x.Name))
			if err != nil || len(now) == 0 || overlap(was[x.Name], now) {
				return "", fmt.Errorf("%s: was %v, is %v %v", x.Name, was[x.Name], now, err)
			}
		}
		return fmt.Sprintf("after %.0f s", time.Since(at).Seconds()), nil
	})
	r.do("the task", false, func() (string, error) {
		return id, w.until(2*time.Minute, id+" completed", func() (bool, string) {
			s, err := w.status()
			if err != nil {
				return false, err.Error()
			}
			for _, x := range s.Tasks {
				if x.TaskID == id {
					return x.Status == "completed", string(x.Status) + " " + x.Error
				}
			}
			return false, "it's gone"
		})
	})
	r.do("its answer", false, func() (string, error) { // the asker waited for it when it was killed
		return "", w.until(time.Minute, "the answer told to "+mate, func() (bool, string) {
			sc, _ := w.screenOf(m)
			return w.askedModel(0, "done "+id) != "", tail(sc, 600)
		})
	})
	r.do("history", false, func() (string, error) {
		for _, x := range []cell{m, c} {
			pings.Store(0)
			if _, err := w.hello(x); err != nil {
				return "", err
			}
			// It may be at an answer still, and take this up after it.
			if err := w.until(time.Minute, x.Name+" asked with what was said before the kill", func() (bool, string) {
				sc, _ := w.screenOf(x)
				return pings.Load() >= 2, fmt.Sprintf("ping-one %d times; its window: %s", pings.Load(), tail(sc, 900))
			}); err != nil {
				return "", err
			}
		}
		return "", nil
	})
	r.do("settings", false, func() (string, error) {
		if b, err := os.ReadFile(w.in("m", "mesh.yaml")); err != nil || string(b) != mesh {
			return "", fmt.Errorf("mesh.yaml is another: %v\n%s", err, b)
		}
		return "", w.until(10*time.Second, "the theme", func() (bool, string) {
			return w.themeIs("dark"), "not the dark one"
		})
	})
	r.do("shells", false, func() (string, error) {
		return "", w.until(time.Minute, "its shell beside the agent", func() (bool, string) {
			n := len(w.inRex(c.Name))
			return n == 2, fmt.Sprint(n, " windows")
		})
	})
	t.Log("\n" + table([]row{r.row}))
	if t.Failed() {
		b, _ := os.ReadFile(w.in("m", "agentyardd.log"))
		t.Logf("the daemon's log ends:\n%s", tail(string(b), 3000))
	}
}

func closeOnce(c chan struct{}) {
	select {
	case <-c:
	default:
		close(c)
	}
}

// themeIs reads the app's own setting.
func (w *world) themeIs(name string) bool {
	b, _ := os.ReadFile(w.in("a", "prefs.json"))
	return strings.Contains(strings.Join(strings.Fields(string(b)), ""), `"theme":"`+name+`"`)
}

// killAll ends every process of this run at one moment, with no chance to do
// anything first, but for this test's own.
func (w *world) killAll() (int, error) {
	is, all, err := w.whose()
	if err != nil {
		return 0, err
	}
	at, got, self := map[int]string{}, map[int]*os.Process{}, ""
	for _, p := range all {
		if p.PID == os.Getpid() {
			self = p.Start
		}
	}
	for _, p := range all {
		if of := is[p.PID]; of != "" && of != "test" {
			if older(p.Start, self) {
				return 0, fmt.Errorf("nothing killed: %d is older than this test, so it's no part of it: %s", p.PID, w.safe(p.Command, 160))
			}
			at[p.PID] = p.Start
			if x, err := os.FindProcess(p.PID); err == nil { // on Windows it holds the PID
				got[p.PID] = x
			}
		}
	}
	if len(got) > 60 {
		return 0, fmt.Errorf("nothing killed: %d processes are more than this run can have", len(got))
	}
	if all, err = procs(); err != nil { // the same ones still?
		return 0, err
	}
	n := 0
	for _, p := range all {
		if x := got[p.PID]; x != nil && at[p.PID] == p.Start {
			_ = x.Kill()
			n++
		}
	}
	w.nothingRuns()
	return n, nil
}
