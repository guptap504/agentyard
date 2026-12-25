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
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// TestRemoteAsks is an agent of each harness that asks something of its own
// at its first start (Claude's "Make auto mode your default permission
// mode?", Codex's about the folder): the app says that it needs you for as
// long as you don't answer, a task sent meanwhile isn't typed into the
// question, and it's done after. One that asks nothing just starts.
func TestRemoteAsks(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	var cells []cell
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	for i, h := range harness.Names() {
		if len(only) == 0 || slices.Contains(only, h) {
			cells = append(cells, cell{Name: fmt.Sprintf("s%02d", i+1), Harness: h, Isolation: "none", Login: "forward", Host: farHost})
		}
	}
	w := farWorld(t, target, cells)
	if w == nil {
		return
	}
	setup := &ran{w: w, row: row{cell: cell{Name: "machine", Host: farHost}}}
	setup.do("add the machine", true, func() (string, error) { return "", w.addMachine(farHost, "far") })
	rows := []row{setup.row}
	for _, c := range cells {
		if setup.bad {
			break
		}
		rows = append(rows, w.asks(t, c))
	}
	setup.do("remove the machine", false, func() (string, error) { return "", w.removeMachine(farHost) })
	t.Log("\n" + table(rows[:1]) + "\n" + table(rows[1:]))
}

func (w *world) asks(t *testing.T, c cell) row {
	c.Model = w.about[c.Harness].Model
	r := &ran{w: w, row: row{cell: c}}
	seen := func() string { // the question its window shows, if any
		s, _ := w.screenOf(c)
		for _, a := range w.about[c.Harness].Asks {
			if strings.Contains(s, a.Sees) {
				return a.Sees
			}
		}
		return ""
	}
	question := ""
	r.do("asks", true, func() (string, error) {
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
		up := time.Time{}
		return "", w.until(5*time.Minute, "its question", func() (bool, string) {
			card, err := w.card(c.addr())
			if err != nil {
				return false, err.Error()
			}
			switch why := reason(card); {
			case card.State != state.Unknown:
			case why == state.ReasonLinkDown || why == state.ReasonNotShared:
				t.Logf("%s: %s", c.Harness, why)
			default:
				s, _ := w.screenOf(c)
				t.Errorf("%s: unknown (%s) while it starts; its window: %s", c.Harness, why, tail(s, 300))
			}
			if card.State != state.Idle {
				up = time.Time{}
			} else if up.IsZero() {
				up = time.Now()
			}
			question = seen()
			s, _ := w.screenOf(c)
			return question != "" || !up.IsZero() && time.Since(up) > 10*time.Second, string(card.State) + ": " + tail(s, 500)
		})
	})
	if r.bad {
		return r.row
	}
	if question == "" {
		if w.about[c.Harness].SilentOn == goos && w.far.set.SSH == "" {
			return r.row
		}
		r.do("asks nothing", false, func() (string, error) { return w.hello(c) })
		if len(w.about[c.Harness].Menus) > 0 {
			r.do("link", false, func() (string, error) { return "", errors.Join(w.link(c.addr(), mate), w.far.allow(mate, c.Name)) })
		}
		w.ownMenus(r, c)
		return r.row
	}
	// needs: it does all the while, in the list and in the app's own count.
	needs := func(long time.Duration) error {
		for end := time.Now().Add(long); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			card, err := w.card(c.addr())
			if err != nil {
				return err
			}
			if seen() == "" {
				s, _ := w.screenOf(c)
				return errors.New("the question went: " + tail(s, 500))
			}
			if card.State != state.Blocked {
				return fmt.Errorf("%s while it asks", card.State)
			}
		}
		_, err := w.find(want{Role: "button", Label: "Next agent that needs you"}, 5*time.Second)
		return err
	}
	r.do("needs you", false, func() (string, error) {
		from := time.Now()
		if err := w.until(time.Minute, "blocked", func() (bool, string) { // one that asks before it's up: once it's late
			card, err := w.card(c.addr())
			if err != nil {
				return false, err.Error()
			}
			return card.State == state.Blocked, string(card.State)
		}); err != nil {
			return "", err
		}
		return fmt.Sprintf("%q, blocked within %s", question, time.Since(from).Round(time.Second)), needs(5 * time.Second)
	})
	w.picture("asks-" + c.Name)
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
		if _, err := w.ready(c, time.Minute); err != nil { // the user answers it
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
	w.ownMenus(r, c)
	return r.row
}

func (w *world) ownMenus(r *ran, c cell) {
	for _, m := range w.about[c.Harness].Menus {
		r.do(m, false, func() (string, error) { return w.ownMenu(c, m) })
	}
}

// ownMenu opens a menu of its harness in the agent's window, by its command:
// that's no news, and the user isn't told of it. A task sent meanwhile waits
// for it to close where its status tells of it, and then it needs the user.
func (w *world) ownMenu(c cell, command string) (string, error) {
	before, _ := w.screenOf(c)
	if err := w.types(c.addr(), command); err != nil {
		return "", err
	}
	time.Sleep(500 * time.Millisecond) // for its list of commands
	if err := w.types(c.addr(), "", "Enter"); err != nil {
		return "", err
	}
	quiet := func(long time.Duration) error {
		for end := time.Now().Add(long); time.Now().Before(end); time.Sleep(150 * time.Millisecond) {
			card, err := w.card(c.addr())
			if err != nil {
				return err
			}
			if card.State != state.Idle {
				return fmt.Errorf("%s (%s) in a menu you opened", card.State, reason(card))
			}
			if t := w.texts(); strings.Contains(t, "needs you") || strings.Contains(t, "need you") {
				return errors.New("the app says that somebody needs you: " + tail(t, 500))
			}
		}
		return nil
	}
	if err := quiet(8 * time.Second); err != nil {
		w.picture("menu-" + c.Name)
		return "", err
	}
	menu, _ := w.screenOf(c)
	if menu == before {
		return "", errors.New("no menu: " + tail(menu, 400))
	}
	w.picture("menu-" + c.Name)
	from := w.logAt()
	if err := w.types(mate, "ask-"+c.addr(), "Enter"); err != nil {
		return "", err
	}
	done := func() bool { return strings.Contains(w.log(from), `\"status\":\"completed\"`) }
	failed := func() bool { return strings.Contains(w.log(from), `\"status\":\"failed\"`) }
	if err := w.until(30*time.Second, "it needs you once a task waits, or the task done", func() (bool, string) {
		card, err := w.card(c.addr())
		return done() || failed() || err == nil && card.State == state.Blocked, string(card.State)
	}); err != nil {
		return "", err
	}
	if done() { // its status says idle in there, so it got the task
		return "read as idle, and took the task: " + tail(menu, 150), nil
	}
	if failed() { // the same, and typing it there did nothing: the sender is told
		return "read as idle, and the task couldn't be delivered: " + tail(menu, 150), w.types(c.addr(), "", "Escape")
	}
	time.Sleep(5 * time.Second)
	if now, _ := w.screenOf(c); now != menu {
		return "", errors.New("something was typed into the menu: " + tail(now, 500))
	}
	if err := w.types(c.addr(), "", "Escape"); err != nil {
		return "", err
	}
	return "held the task: " + tail(menu, 150), w.until(time.Minute, "the task done", func() (bool, string) {
		s, _ := w.screenOf(c)
		return done(), tail(s, 400)
	})
}

func reason(c registry.Card) state.Reason {
	if c.StateReason == nil {
		return ""
	}
	return state.Reason(*c.StateReason)
}
