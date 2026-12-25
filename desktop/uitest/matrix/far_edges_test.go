package matrix

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestRemoteEdges is what goes wrong with a machine: the connection cut
// while it's set up, while an agent is made and while a task runs; the
// machine added twice and under names it can't have; and removed with agents
// on it. The variables are TestRemote's.
func TestRemoteEdges(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	c := cell{Name: "e01", Harness: harness.DefaultName(), Isolation: "none", Login: "reuse", Host: farHost}
	w := farWorld(t, target, []cell{c})
	if w == nil {
		return
	}
	const setUp, title = "Set it up", "Add a machine"
	field := func(l string) want { return want{Role: "textField", Label: l} }
	button := func(l string) want { return want{Role: "button", Label: l} }

	r := &ran{w: w, row: row{cell: cell{Name: "machine", Host: farHost}}}
	r.do("cut while it's set up", true, func() (string, error) {
		w.pass.Store(true)
		defer w.pass.Store(false)
		if err := errors.Join(w.click(button("Add a machine…")), w.fill(field("SSH host"), "far"), w.fill(field("Name"), farHost), w.click(button(setUp))); err != nil {
			return "", err
		}
		if w.far.set.SSH != "" {
			time.Sleep(1500 * time.Millisecond)
		} else {
			time.Sleep(500 * time.Millisecond) // it's all set up in a second here
		}
		n := w.far.cut(false)
		if _, err := w.find(button("Try again"), 2*time.Minute); err != nil {
			return "", errors.Join(err, errors.New(tail(w.texts(), 600)))
		}
		said := w.texts()
		w.far.mend()
		if err := w.click(button("Try again")); err != nil {
			return "", err
		}
		if _, err := w.find(button("Done"), 5*time.Minute); err != nil {
			return "", errors.Join(err, errors.New(tail(w.texts(), 900)))
		}
		_, said, _ = strings.Cut(said, title)
		return fmt.Sprintf("%d connections cut; it said: %s", n, tail(said, 350)), w.click(button("Done"))
	})
	if r.bad {
		w.far.mend()
		t.FailNow()
	}
	r.do("added twice", false, func() (string, error) {
		if err := w.addMachine(farHost, "far"); err != nil {
			return "", err
		}
		b, _ := os.ReadFile(w.in("m", "mesh.yaml"))
		if n := strings.Count(string(b), "\n  "+farHost+":"); n != 1 {
			return "", fmt.Errorf("mesh.yaml has it %d times:\n%s", n, b)
		}
		return "", nil
	})
	for _, x := range []struct{ target, name, says string }{
		{"far", mate, mate + " is already an agent's name here"},
		{"elsewhere", farHost, farHost + " is another machine here already"},
		{"far", "local", "local means this computer"},
		{"far", "Two Words", "The name is lowercase letters"},
		{"-oProxyCommand=touch", "opt", "Write user@host"},
	} {
		r.do("refused: "+x.target+" as "+x.name, false, func() (string, error) {
			defer w.clear()
			if err := errors.Join(w.click(button("Add a machine…")), w.fill(field("SSH host"), x.target), w.fill(field("Name"), x.name)); err != nil {
				return "", err
			}
			if err := w.until(5*time.Second, "why not", func() (bool, string) { return strings.Contains(w.texts(), x.says), tail(w.texts(), 400) }); err != nil {
				return "", err
			}
			n, err := w.find(button(setUp), time.Second)
			if err == nil && !n.Is("disabled") {
				err = errors.New("Set it up can be pressed all the same")
			}
			return x.says, err
		})
	}
	r.do("the same machine as another name", false, func() (string, error) {
		defer w.clear()
		if err := errors.Join(w.click(button("Add a machine…")), w.fill(field("SSH host"), "far"), w.fill(field("Name"), "twin")); err != nil {
			return "", err
		}
		n, err := w.find(button(setUp), time.Second)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Set it up is offered: %v", !n.Is("disabled")), nil
	})
	r.do("isolation that isn't there says why", false, func() (string, error) { return w.whyNot(c) })

	e := &ran{w: w, row: row{cell: c}}
	w.logins()
	if err := w.far.logins(c.Harness); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second) // the form just said that there's none, and does for a moment
	dir, had, err := w.project(c)
	if err != nil {
		t.Fatal(err)
	}
	w.pass.Store(true)
	e.do("cut while it's added", true, func() (string, error) {
		if err := errors.Join(w.form(c, dir), w.add(c)); err != nil {
			return "", err
		}
		n := w.far.cut(false)
		time.Sleep(15 * time.Second)
		said := w.said()
		w.far.mend()
		if n == 0 {
			return "", errors.New("there was no connection to cut")
		}
		if err := w.until(time.Minute, "the link back", func() (bool, string) { return w.linkUp(), "it's down" }); err != nil {
			return said, err
		}
		again := want{Role: "button", Label: "Add and start", In: dialog}
		if w.has(again) {
			said += " | the form is still there, and adds it again"
			if err := w.click(again); err != nil {
				return said, err
			}
		}
		if err := w.until(time.Minute, "it's listed", func() (bool, string) { return w.inList(c.addr()), "it isn't: " + w.said() }); err != nil {
			return said, err
		}
		w.clear()
		if err := w.show(c.addr()); err != nil {
			return said, err
		}
		// Its page says so, and has it opened again: started, if it isn't.
		for _, does := range []string{"Open ", "Start "} {
			if w.has(button(does + c.Name)) {
				said += " | its page: " + w.said()
				// Gone by now, the app has opened it itself, as it does once
				// the link is back.
				if err := w.click(button(does + c.Name)); err != nil && w.has(button(does+c.Name)) {
					return said, err
				}
				break
			}
		}
		note, err := w.ready(c, 5*time.Minute)
		return fmt.Sprintf("%d connections cut; it said: %s; %s", n, tail(said, 500), note), err
	})
	w.pass.Store(false)
	e.do("mesh.yaml", false, func() (string, error) { return "", w.inMesh(c, dir) })
	e.do("hello", false, func() (string, error) { return w.hello(c) })
	e.do("link", true, func() (string, error) {
		note, err := "", w.link(c.addr(), mate)
		if err != nil { // a click as the list opens may miss it
			note, err = "twice: "+err.Error(), w.link(c.addr(), mate)
		}
		return note, errors.Join(err, w.far.allow(mate, c.Name))
	})
	for _, hang := range []bool{false, true} {
		what := "cut while a task runs"
		if hang {
			what = "the connection hangs while a task runs"
		}
		e.do(what, false, func() (string, error) { return w.taskCut(c, hang) })
		e.do("hello after "+what, false, func() (string, error) { return w.hello(c) })
	}
	e.do("the machine removed with it on it", true, func() (string, error) {
		if err := w.removeMachine(farHost); err != nil {
			return "", err
		}
		if w.inList(c.addr()) {
			return "", errors.New("it's still listed here")
		}
		if err := w.gone(want{Role: "button", Label: c.Name, In: "Agents"}, 10*time.Second); err != nil {
			return "", err
		}
		if ps, err := w.far.of(c.Name); err != nil || len(ps) > 0 {
			return "", fmt.Errorf("its agent still runs there: %v %v", ps, err)
		}
		b, _ := os.ReadFile(w.in("m", "mesh.yaml"))
		if strings.Contains(string(b), c.addr()) {
			return "", fmt.Errorf("mesh.yaml still names it:\n%s", b)
		}
		return "", nil
	})
	e.do("the machine added again", true, func() (string, error) {
		if err := w.addMachine(farHost, "far"); err != nil {
			return "", err
		}
		w.pass.Store(true) // its harness went with the machine's folder
		defer w.pass.Store(false)
		if err := errors.Join(w.form(c, dir), w.add(c)); err != nil {
			return "", err
		}
		return w.ready(c, 5*time.Minute)
	})
	e.do("hello again", false, func() (string, error) { return w.hello(c) })
	e.do("remove", false, func() (string, error) { return "", w.remove(c, dir) })
	e.do("project untouched", false, func() (string, error) {
		if d := differ(had, w.contentsOf(c, dir)); d != "" {
			return "", errors.New(d)
		}
		return "", nil
	})
	r.do("remove the machine", false, func() (string, error) { return "", w.removeMachine(farHost) })
	t.Log("\n" + table([]row{r.row}) + "\n" + table([]row{e.row}))
}

// whyNot is what the form says of each isolation the cell's machine lacks.
func (w *world) whyNot(c cell) (string, error) {
	defer w.clear()
	if err := errors.Join(w.click(c.addButton()), w.click(want{Role: "tab", Label: "Isolation & login", In: dialog})); err != nil {
		return "", err
	}
	if _, err := w.find(want{Role: "radio", Label: "No isolation", In: "Isolation"}, 20*time.Second); err != nil {
		return "", err
	}
	nodes, err := w.c.Tree()
	if err != nil {
		return "", err
	}
	var said []string
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range isolations {
			if !yield(id) {
				return
			}
		}
	}) {
		label := isolations[id]
		n, ok := see(nodes, want{Role: "radio", Label: label, In: "Isolation"})
		switch {
		case !ok:
			return "", errors.New("the form has no " + label)
		case !n.Is("disabled"):
			said = append(said, label+": offered")
			continue
		}
		why := w.near(nodes, n, "Unavailable: ")
		if why == "" {
			return "", errors.New(label + " can't be chosen and nothing says why")
		}
		said = append(said, label+": "+why)
	}
	return strings.Join(said, "; "), nil
}

// taskCut has the mate send the cell's agent a task, cuts the connection as
// soon as there is one, and wants it done once, and only once, after.
func (w *world) taskCut(c cell, hang bool) (string, error) {
	had := map[string]bool{}
	s, err := w.status()
	if err != nil {
		return "", err
	}
	for _, t := range s.Tasks {
		had[t.TaskID] = true
	}
	from := w.logAt()
	if err := w.types(mate, "ask-"+c.addr(), "Enter"); err != nil {
		return "", err
	}
	id, was := "", ""
	start, again := time.Now(), false
	if err := w.until(time.Minute, "a task", func() (bool, string) {
		s, err := w.status()
		if err != nil {
			return false, err.Error()
		}
		for _, t := range s.Tasks {
			if !had[t.TaskID] && t.To == c.addr() {
				id, was = t.TaskID, string(t.Status)
				return true, ""
			}
		}
		screen, _ := w.screenOf(cell{Name: mate})
		if !again && time.Since(start) > 15*time.Second && w.askedModel(from, "ask-"+c.addr()) == "" {
			again = true // what's typed as its window opens is dropped
			_ = w.types(mate, "ask-"+c.addr(), "Enter")
		}
		return false, "none; " + tail(screen, 500)
	}); err != nil {
		return "", err
	}
	n := w.far.cut(hang)
	long := 20 * time.Second
	if hang {
		long = 70 * time.Second // ssh's own patience is 45 s
	}
	time.Sleep(long)
	during := ""
	if s, err := w.status(); err == nil {
		for _, t := range s.Tasks {
			if t.TaskID == id {
				during = string(t.Status)
			}
		}
	}
	w.far.mend()
	err = w.until(2*time.Minute, "the task done", func() (bool, string) {
		s, err := w.status()
		if err != nil {
			return false, err.Error()
		}
		for _, t := range s.Tasks {
			if t.TaskID == id {
				return t.Status == "completed", fmt.Sprintf("%s is %s", id, t.Status)
			}
		}
		return false, id + " is gone"
	})
	asked := 0
	for l := range strings.Lines(w.log(from)) {
		if strings.Contains(l, " MODEL ") && strings.Contains(l, " turn=0") && strings.Contains(l, "task "+id+"]") {
			asked++
		}
	}
	if err == nil && asked > 1 {
		err = fmt.Errorf("the agent was asked %d times", asked)
	}
	if err == nil { // and its reply reached the one who asked
		err = w.until(20*time.Second, "the reply at the mate's model", func() (bool, string) {
			for l := range strings.Lines(w.log(from)) {
				if strings.Contains(l, " MODEL ") && strings.Contains(l, ` result="{\"task_id\":\"`+id+`\",\"status\":\"completed\"`) {
					return true, ""
				}
			}
			screen, _ := w.screenOf(cell{Name: mate})
			return false, tail(screen, 500)
		})
	}
	return fmt.Sprintf("%s was %s; %d connections cut; %s without them, completed after", id, was, n, or(during, "unknown")), err
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

// TestRemoteCuts adds agents on a machine and cuts the connection a little
// later into it each time: whatever the machine has afterwards is what's
// shown here, and one that isn't there can be added.
func TestRemoteCuts(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	var cells []cell
	for _, n := range names("k", 12) {
		cells = append(cells, cell{Name: n, Harness: harness.DefaultName(), Isolation: "none", Login: "api_key", Host: farHost})
	}
	w := farWorld(t, target, cells)
	if w == nil {
		return
	}
	if err := w.addMachine(farHost, "far"); err != nil {
		t.Fatal(err)
	}
	step := 4 * time.Millisecond
	if w.far.set.SSH != "" {
		step = 40 * time.Millisecond // a real round trip
	}
	for i, c := range cells {
		dir, _, err := w.project(c)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(w.form(c, dir), w.click(want{Role: "button", Label: "Review", In: dialog})); err != nil {
			t.Fatal(err)
		}
		add, err := w.find(want{Role: "button", Label: "Add and start " + c.Name, In: dialog}, 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.c.Input(map[string]any{"type": "click", "x": add.Bounds.X + add.Bounds.Width/2, "y": add.Bounds.Y + add.Bounds.Height/2, "clicks": 1}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(i) * step)
		n := w.far.cut(false)
		time.Sleep(3 * time.Second)
		said := tail(w.said(), 300)
		w.far.mend()
		err = w.until(45*time.Second, "the link back", func() (bool, string) { return w.linkUp(), "it's down" })
		if w.has(want{Role: "button", Label: "Add and start " + c.Name, In: dialog}) { // it says to try again
			said += " | again, as the form says"
			err = errors.Join(err, w.click(want{Role: "button", Label: "Add and start " + c.Name, In: dialog}))
		}
		if err != nil {
			t.Error(c.Name, ": ", err)
		}
		err = w.until(45*time.Second, "the same here as there", func() (bool, string) {
			b, err := w.far.run("cat ~/@AY/mesh.yaml", "")
			there, here := strings.Contains(b, "\n  "+c.Name+":"), w.inList(c.addr())
			linked := w.linkUp()
			return err == nil && linked && there == here, fmt.Sprintf("there: %v, here: %v, linked: %v", there, here, linked)
		})
		t.Logf("%s: cut %v after the click (%d): said %q; listed %v; %v", c.Name, time.Duration(i)*step, n, said, w.inList(c.addr()), err)
		if err != nil {
			t.Error(c.Name, ": ", err)
			w.picture(c.Name)
		}
		w.clear()
		_ = w.stopFar(c)
	}
}

// linkUp says whether the daemon's link to the machine is up.
func (w *world) linkUp() bool {
	s, err := w.status()
	if err != nil {
		return false
	}
	for _, l := range s.Links {
		if l.Host == farHost {
			return l.Up
		}
	}
	return false
}

// stopFar stops an agent on the machine, which else goes on starting.
func (w *world) stopFar(c cell) error {
	_, err := w.far.run(farAy+" stop "+c.Name, "")
	return err
}
