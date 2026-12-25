package matrix

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestRemoval removes agents by clicks and checks what the dialog says
// against what goes: the agent's own shells and what runs in them, never
// another's, and what's kept unless its deletion is ticked. With
// AGENTYARD_MATRIX_VM=1 also that no VM is left running that no agent uses:
// after another harness, another name in mesh.yaml, or its folder gone.
func TestRemoval(t *testing.T) {
	w := newWorld(t, []string{mate, "r1", "r2"})
	w.vms = os.Getenv("AGENTYARD_MATRIX_VM") != ""
	w.open()
	own, other := harness.DefaultName(), "" // the default, and one that needs no more than a key
	for _, h := range harness.Names() {
		if h != own && w.about[h].Model != "" && w.about[h].SilentOn != goos {
			other = h
		}
	}
	m := cell{Name: mate, Harness: own, Isolation: "none", Login: "api_key"}
	c := cell{Name: "r1", Harness: own, Isolation: "none", Login: "api_key"}
	for _, x := range []cell{m, c} {
		if err := w.start(x); err != nil {
			w.picture(x.Name)
			t.Fatal(err)
		}
	}
	dir := w.in("w", c.Name)
	r := &ran{w: w, row: row{cell: c}}
	r.row.Name = "removal"
	had := w.contentsOf(c, dir)

	r.do("shells", true, func() (string, error) {
		if err := w.running(m, 2, 7101); err != nil {
			return "", err
		}
		if err := w.show(c.Name); err != nil {
			return "", err
		}
		if err := w.newShell(c, 2); err != nil { // one at its prompt
			return "", err
		}
		return "", w.running(c, 3, 7102)
	})
	r.do("cancel", false, func() (string, error) {
		said, err := w.removing(c)
		if err != nil {
			return "", err
		}
		for _, x := range []string{"Its 2 open terminals are closed, with what runs in them: " + sleeper + ".", dir, "agentyard remove --purge deletes them"} {
			if !strings.Contains(said, x) && !(isWindows && strings.Contains(strings.ToLower(said), strings.ToLower(x))) {
				return "", fmt.Errorf("the dialog doesn't say %q: %s", x, tail(said, 900))
			}
		}
		if err := w.click(want{Role: "button", Label: "Cancel", In: removeDialog}); err != nil {
			return "", err
		}
		time.Sleep(2 * time.Second)
		if !w.inList(c.Name) || len(w.inRex(c.Name)) != 3 {
			return "", errors.New("something went all the same")
		}
		return "", nil
	})
	r.do("remove", true, func() (string, error) { return "", w.remove(c, dir) })
	r.do("others' shells stay", false, func() (string, error) {
		if n := len(w.inRex(mate)); n != 2 {
			return "", fmt.Errorf("%s has %d windows", mate, n)
		}
		if d := differ(had, w.contentsOf(c, dir)); d != "" {
			return "", errors.New("its project changed: " + d)
		}
		return "", nil
	})
	r.do("command line", false, func() (string, error) {
		out, err := w.ay("remove", mate, "--purge")
		if err != nil || !strings.Contains(out, "terminal") || !strings.Contains(strings.ToLower(out), sleeper) {
			return "", fmt.Errorf("%v: %s", err, out)
		}
		if exists(w.state(m)) {
			return "", errors.New("--purge left its state")
		}
		return strings.TrimSpace(out), w.removed(m, w.in("w", mate))
	})
	if w.vms {
		w.removesVMs(r, own, other)
	}
	t.Log("\n" + table([]row{r.row}))
}

// sleeper is a program that runs for as long as it's told. (PowerShell's
// own sleep is no program.)
var sleeper = map[bool]string{false: "sleep", true: "ping"}[isWindows]

// running opens one more shell of an agent and has the sleeper run in it.
func (w *world) running(c cell, n, seconds int) error {
	command := fmt.Sprintf("sleep %d", seconds)
	args := command
	if isWindows {
		args = fmt.Sprintf("-n %d 127.0.0.1", seconds)
		command = "ping " + args
	}
	if err := w.show(c.Name); err != nil {
		return err
	}
	if err := w.newShell(c, n); err != nil {
		return err
	}
	return w.until(30*time.Second, command+" running", func() (bool, string) {
		if ps, err := procs(); err == nil {
			for _, p := range ps {
				if c := strings.TrimSpace(p.Command); c == command || isWindows && strings.HasSuffix(c, args) {
					return true, ""
				}
			}
		}
		_ = w.types(c.Name, command, "Enter") // dropped before the terminal shows its window
		time.Sleep(2 * time.Second)
		return false, "it isn't there"
	})
}

var deletes = regexp.MustCompile(`Also delete its VM and history, [\d.,]+ [KMG]i?B\. This can't be undone\.`)

func (w *world) removesVMs(r *ran, own, other string) {
	c := cell{Name: "r2", Harness: own, Isolation: "vm", Login: "api_key", Memory: "1024"}
	dir := w.in("w", c.Name)
	off := func(what string) error {
		return w.until(time.Minute, what, func() (bool, string) {
			x, err := w.vm(c)
			return err == nil && x.State != "running", fmt.Sprint(x.Name, " ", x.State, " ", err)
		})
	}
	mesh := func(from, to string) error { // as a person's editor writes it
		b, err := os.ReadFile(w.in("m", "mesh.yaml"))
		if err != nil {
			return err
		}
		now := strings.Replace(string(b), "\n  "+from+":", "\n  "+to+":", 1)
		if now == string(b) {
			return errors.New("mesh.yaml has no " + from)
		}
		return os.WriteFile(w.in("m", "mesh.yaml"), []byte(now), 0o600)
	}
	up := func() error {
		if err := w.palette(c.Name, "Start "+c.Name); err != nil {
			return err
		}
		_, err := w.ready(c, 10*time.Minute)
		return err
	}
	r.do("VM", true, func() (string, error) {
		if err := w.start(c); err != nil {
			return "", err
		}
		return w.isolated(c, dir)
	})
	r.do("VM, another harness", false, func() (string, error) {
		next := c
		next.Harness, next.Model = other, w.about[other].Model
		w.logins(own, other)
		if err := w.changes(next, func(in string) error {
			if err := w.choose(want{Role: "popUpButton", Label: "Agent", In: in}, harnessLabel(other)); err != nil {
				return err
			}
			if err := w.fill(want{Role: "comboBox", Label: "Model", In: in}, next.Model); err != nil {
				return err
			}
			return w.isolationAndLogin(next, in)
		}); err != nil {
			return "", err
		}
		c = next
		w.pass.Store(true)
		defer w.pass.Store(false)
		if err := w.again(c, dir, 25*time.Minute); err != nil {
			return "", err
		}
		out, err := w.smolvm("machine", "ls", "--json")
		if n := strings.Count(out, "-r2-"); err != nil || n == 0 {
			return "", fmt.Errorf("%v: %s", err, tail(out, 300))
		}
		if err := w.palette(c.Name, "Stop "+c.Name); err != nil {
			return "", err
		}
		return "", off("its VM stopped with it")
	})
	r.do("VM, renamed", false, func() (string, error) {
		if err := up(); err != nil {
			return "", err
		}
		if err := mesh("r2", "r3"); err != nil {
			return "", err
		}
		defer func() { _ = mesh("r3", "r2") }()
		if err := w.until(30*time.Second, "the new name listed", func() (bool, string) { return w.inList("r3"), "it isn't" }); err != nil {
			return "", err
		}
		if x, err := w.vm(c); err != nil || x.State != "running" {
			return "", fmt.Errorf("its VM is %q %v: it should run until it's stopped", x.State, err)
		}
		if out, err := w.ay("daemon", "restart"); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		if out, err := w.ay("stop", "r2"); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		return "", off("the VM of the old name stopped with it")
	})
	r.do("VM, no folder", false, func() (string, error) {
		if err := w.until(30*time.Second, "its name back", func() (bool, string) { return w.inList("r2") && !w.inList("r3"), "it isn't" }); err != nil {
			return "", err
		}
		if err := up(); err != nil {
			return "", err
		}
		if err := os.Rename(dir, dir+"-away"); err != nil {
			return "", err
		}
		defer func() { _ = os.Rename(dir+"-away", dir) }()
		if out, err := w.ay("daemon", "restart"); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		if err := w.palette(c.Name, "Stop "+c.Name); err != nil {
			return "", err
		}
		return "", off("its VM stopped with it")
	})
	r.do("VM, removed and deleted", false, func() (string, error) {
		had := w.contentsOf(c, dir)
		said, err := w.removing(c)
		if err != nil {
			return "", err
		}
		label := deletes.FindString(said)
		if label == "" {
			return "", errors.New("the dialog doesn't offer to delete its VM: " + tail(said, 900))
		}
		if strings.Contains(said, "open terminal") {
			return "", errors.New("it's stopped, and the dialog tells of terminals: " + tail(said, 900))
		}
		if err := w.click(want{Role: "checkBox", Label: "Also delete its VM…", In: removeDialog}); err != nil {
			return "", err
		}
		if t := w.texts(); !strings.Contains(t, dir+") stays: nothing in it is deleted.") {
			return "", errors.New("it doesn't say that the project folder stays: " + tail(t, 900))
		}
		if err := w.click(want{Role: "button", Label: "Remove and delete", In: removeDialog}); err != nil {
			return "", err
		}
		if err := w.until(2*time.Minute, "its VM and state gone", func() (bool, string) {
			x, err := w.vm(c)
			return err == nil && x.Name == "" && !exists(w.state(c)), fmt.Sprint(x.Name, " ", err, " state: ", exists(w.state(c)), "; ", w.said())
		}); err != nil {
			return "", err
		}
		if d := differ(had, w.contentsOf(c, dir)); d != "" {
			return "", errors.New("its project changed: " + d)
		}
		return label, w.removed(c, dir)
	})
}
