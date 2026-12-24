package editor_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// The user types, saves, undoes and merges while the agent writes, deletes and
// brings back the same file, and saves and reads take their time. What the
// file on screen says of itself has to be so, and nothing that was typed may
// go but by the user's own hand. AGENTYARD_FUZZ=<steps> runs longer.
func TestHandsAgainstTheAgent(t *testing.T) {
	steps := 60
	if n, err := strconv.Atoi(os.Getenv("AGENTYARD_FUZZ")); err == nil {
		steps = n
	}
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { hands(t, seed, steps) })
	}
}

func hands(t *testing.T, seed uint64, steps int) {
	const file = "f.txt"
	rnd := rand.New(rand.NewPCG(seed, 7))
	ends := []string{"\n", "\r\n", "\r"}[seed%3]
	first := strings.ReplaceAll("one\ntwo\n\nthree", "\n", ends)
	r := open(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"][file] = first })
	}}, file)
	var log []string
	exists := func() (ok bool) {
		r.Daemon.Update(func(m *coretest.Mesh) { _, ok = m.Files["web"][file] })
		return ok
	}
	lf := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace
	merging := func() bool { return r.HasText("changed on disk while you were editing it") }
	text := func() string { // the buffer's
		if merging() {
			return ""
		}
		r.SetClipboard("")
		r.Key(ui.Cmd, ui.KeyA)
		r.Key(ui.Cmd, ui.KeyC)
		r.Key(0, ui.KeyRight) // at the end
		r.Settle()
		return lf(r.Clipboard())
	}
	agent := func(settle bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			now, ok := m.Files["web"][file]
			if rnd.IntN(6) == 0 && ok {
				delete(m.Files["web"], file)
				return
			}
			line := "agent" + strings.Repeat("x", len(now)%7+1) + ends
			if rnd.IntN(2) == 0 {
				m.Files["web"][file] = line + now
			} else {
				m.Files["web"][file] = now + line
			}
		})
		r.Sys.FolderChanged()
		if settle {
			r.Settle()
		}
	}
	n := 0
	typed := func() string {
		n++
		s := fmt.Sprintf("u%d.", n)
		r.Type(s)
		return s
	}
	for i := range steps {
		was := text()
		dirty := r.HasExactText("unsaved") || merging()
		op := rnd.IntN(12)
		log = append(log, fmt.Sprint(op))
		bad := func(f string, a ...any) {
			t.Helper()
			t.Fatalf("step %d (%s): %s\nbefore %q\nnow %q\ndisk %q exists %v\n%s", i, strings.Join(log, " "), fmt.Sprintf(f, a...), was, text(), disk(r, "web", file), exists(), strings.Join(r.Texts()[len(r.Texts())-min(40, len(r.Texts())):], " | "))
		}
		switch op {
		case 0, 1, 2:
			s := typed()
			r.Settle()
			if !merging() && text() != was+s {
				bad("typing %q", s)
			}
		case 3, 4:
			agent(true)
			if dirty && !merging() && was != "" && text() != was {
				bad("the agent's write changed unsaved text")
			}
		case 5, 6:
			save(r)
			if !merging() && was != "" && text() != was {
				bad("saving changed the text")
			}
		case 7: // typed while a save is on its way
			free := r.Daemon.Hold("FileWrite")
			r.Key(ui.Cmd, ui.KeyS)
			r.Frame()
			s := typed()
			if rnd.IntN(2) == 0 {
				agent(false)
			}
			free()
			r.Settle()
			if !merging() && !strings.Contains(text(), s) {
				bad("what was typed during a save went")
			}
		case 8: // typed while the agent's change is read
			free := r.Daemon.Hold("FileRead")
			agent(false)
			r.Frame()
			s := typed()
			free()
			r.Settle()
			if !merging() && !strings.Contains(text(), s) {
				bad("what was typed during a reload went")
			}
		case 9:
			r.Key(ui.Cmd, ui.KeyZ)
			if rnd.IntN(2) == 0 {
				r.Key(ui.Cmd|ui.Shift, ui.KeyZ)
			}
			r.Settle()
		case 10:
			if merging() {
				r.Click([]string{"Keep theirs", "Keep yours", "Save the merge"}[rnd.IntN(3)])
			}
		case 11:
			r.Daemon.Fail("FileWrite", errors.New("the disk is full"))
			before := disk(r, "web", file)
			save(r)
			r.Daemon.Fail("FileWrite", nil)
			if disk(r, "web", file) != before {
				bad("a failed save wrote")
			}
		}
		now := text()
		if merging() {
			continue
		}
		switch {
		case r.HasExactText("saved") && (!exists() || now != lf(disk(r, "web", file))):
			bad("it says saved")
		case r.HasExactText("unsaved") && exists() && now == lf(disk(r, "web", file)):
			bad("it says unsaved")
		case !exists() && !r.HasText("was deleted on disk"):
			bad("it doesn't say it was deleted")
		}
	}
}
