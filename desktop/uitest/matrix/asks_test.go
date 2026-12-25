package matrix

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/state"
)

// TestRemoteAsks is an agent whose harness, once it's up, asks something of
// its own at its first start (Claude's "Make auto mode your default permission
// mode?"): the app says that it needs you for as long as you don't answer, a
// task sent meanwhile isn't typed into the question, and it's done after.
func TestRemoteAsks(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	const question = "Make auto mode your default permission mode?"
	c := cell{Name: "s01", Harness: harness.DefaultName(), Isolation: "none", Login: "forward", Host: farHost}
	w := farWorld(t, target, []cell{c})
	if w == nil {
		return
	}
	c.Model = w.about[c.Harness].Model
	r := &ran{w: w, row: row{cell: c}}
	r.do("asks", true, func() (string, error) {
		if err := w.addMachine(farHost, "far"); err != nil {
			return "", err
		}
		w.pass.Store(true)
		defer w.pass.Store(false)
		w.logins(c.Harness)
		if err := w.standsIn(c); err != nil {
			return "", err
		}
		dir, _, err := w.project(c)
		if err != nil {
			return "", err
		}
		if err := errors.Join(w.form(c, dir), w.add(c)); err != nil {
			return "", err
		}
		return "", w.until(5*time.Minute, "its question", func() (bool, string) {
			s, err := w.screenOf(c)
			return err == nil && strings.Contains(s, question), tail(s, 500)
		})
	})
	if r.bad {
		t.FailNow()
	}
	// needs: it does all the while, in the list and in the app's own count.
	needs := func(long time.Duration) error {
		for end := time.Now().Add(long); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			card, err := w.card(c.addr())
			if err != nil {
				return err
			}
			if s, _ := w.screenOf(c); !strings.Contains(s, question) {
				return errors.New("the question went: " + tail(s, 500))
			}
			if card.State != state.Blocked {
				why := ""
				if card.StateReason != nil {
					why = *card.StateReason
				}
				return fmt.Errorf("%s (%s) while it asks", card.State, why)
			}
		}
		_, err := w.find(want{Role: "button", Label: "Next agent that needs you"}, 5*time.Second)
		return err
	}
	time.Sleep(time.Second)
	r.do("needs you", false, func() (string, error) { return "", needs(5 * time.Second) })
	w.picture("asks")
	r.do("a task waits", false, func() (string, error) {
		if err := errors.Join(w.link(c.addr(), mate), w.far.allow(mate, c.Name)); err != nil {
			return "", err
		}
		if err := w.types(mate, "ask-"+c.addr(), "Enter"); err != nil {
			return "", err
		}
		id := ""
		if err := w.until(time.Minute, "a task", func() (bool, string) {
			s, err := w.status()
			if err != nil {
				return false, err.Error()
			}
			for _, x := range s.Tasks {
				if x.To == c.addr() {
					id = x.TaskID
				}
			}
			m, _ := w.screenOf(cell{Name: mate})
			return id != "", tail(m, 300)
		}); err != nil {
			return "", err
		}
		if err := needs(12 * time.Second); err != nil {
			return "", err
		}
		// The user answers it.
		if err := w.replies(c, ask{Sees: question, Keys: []string{"Escape"}}); err != nil {
			return "", err
		}
		return id, w.until(time.Minute, "the task done", func() (bool, string) {
			s, err := w.status()
			if err != nil {
				return false, err.Error()
			}
			for _, x := range s.Tasks {
				if x.TaskID == id {
					return x.Status == "completed", string(x.Status)
				}
			}
			return false, "gone"
		})
	})
	r.do("hello", false, func() (string, error) { return w.hello(c) })
	r.do("remove the machine", false, func() (string, error) { return "", w.removeMachine(farHost) })
	t.Log("\n" + table([]row{r.row}))
}
