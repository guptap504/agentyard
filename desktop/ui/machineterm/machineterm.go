// Package machineterm is a machine's own terminal: shells of the user's on
// this computer or on a linked one, outside any sandbox, in tabs. They're no
// agent's, and no agent sees them. They go on when the page closes, and the
// app; the daemon of the machine has the list of them.
//
//	v := machineterm.New(a)
//	v.Page(func() string { return host }) // in a view: it fills its parent
package machineterm

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// View is the terminals of every machine. It outlives the window.
type View struct {
	a        *app.App
	machines map[string]*machine
	find     app.Finder
}

// New makes it, once for an app. Nothing is asked of a machine before its
// page shows.
func New(a *app.App) *View {
	v := &View{a: a, machines: map[string]*machine{}, find: app.NewFinder()}
	app.On(a, func(e core.HostBack) {
		if m := v.machines[e.Host]; m != nil {
			m.back()
		}
	})
	return v
}

// machine is one's shells, as last heard.
type machine struct {
	v     *View
	a     *app.App
	host  string
	list  *ui.Signal[[]core.MachineShell]
	at    *ui.Signal[string] // the window of the one on screen, kept for the next visit
	known *ui.Signal[bool]   // the machine has answered
	// opening is how many are on their way. failed is why one couldn't be
	// opened or closed, and unheard why the machine didn't say what it has.
	opening         *ui.Signal[int]
	failed, unheard *ui.Signal[string]
	early           *ui.Signal[string] // how the last one went that ended as it began

	// Calls to a machine go one after the other, so that what it answers last
	// is how it is.
	calls   []func(done func())
	looks   bool // one of those that wait looks
	closing map[string]bool

	visit *visit // while the page is on screen
}

// visit is the page on screen, which alone has terminals.
type visit struct {
	terms map[string]*app.Term
	first bool // open a shell if there is none: once
	wait  func()
}

func (v *View) machine(host string) *machine {
	m := v.machines[host]
	if m == nil {
		m = &machine{v: v, a: v.a, host: host, list: ui.NewSignalFunc[[]core.MachineShell](nil, slices.Equal), at: ui.NewSignal(""), known: ui.NewSignal(false),
			opening: ui.NewSignal(0), failed: ui.NewSignal(""), unheard: ui.NewSignal(""), early: ui.NewSignal(""), closing: map[string]bool{}}
		v.machines[host] = m
	}
	return m
}

// name is the machine in a sentence.
func (m *machine) name() string {
	if m.host == "" {
		return "this computer"
	}
	return m.host
}

// call asks the machine for something, after what it was asked before. begin,
// which may be nil, runs as it's asked.
func (m *machine) call(begin func(), work func() (core.MachineShells, error), then func(core.MachineShells, error)) {
	m.calls = append(m.calls, func(done func()) {
		if begin != nil {
			begin()
		}
		app.Go(m.a, work, func(r core.MachineShells, err error) {
			if err == nil {
				m.set(r.Shells)
				m.known.Set(true)
				m.unheard.Set("")
			}
			then(r, err)
			done()
		})
	})
	if len(m.calls) == 1 {
		m.next()
	}
}

func (m *machine) next() {
	m.calls[0](func() {
		if m.calls = m.calls[1:]; len(m.calls) > 0 {
			m.next()
		}
	})
}

// look asks which there are.
func (m *machine) look() {
	if m.looks {
		return
	}
	m.looks = true
	// What changes once it's asked needs another.
	m.call(func() { m.looks = false }, func() (core.MachineShells, error) { return m.a.Core.MachineShells(m.host) }, func(_ core.MachineShells, err error) {
		if err != nil {
			m.unheard.Set(err.Error())
			return
		}
		if v := m.visit; v != nil && v.first {
			v.first = false
			if len(m.list.Peek()) == 0 {
				m.open()
			}
		}
	})
}

// again is the page as on coming to it: what there is, or else a new one.
func (m *machine) again() {
	m.failed.Set("")
	if m.visit != nil {
		m.visit.first = true
	}
	m.look()
}

func (m *machine) open() {
	m.failed.Set("")
	m.early.Set("")
	m.opening.Set(m.opening.Peek() + 1)
	m.call(nil, func() (core.MachineShells, error) { return m.a.Core.OpenMachineShell(m.host) }, func(r core.MachineShells, err error) {
		m.opening.Set(m.opening.Peek() - 1)
		if err != nil {
			m.failed.Set(err.Error())
			return
		}
		m.show(r.Opened)
	})
}

// close ends a shell. Its tab goes at once.
func (m *machine) close(window string) {
	m.failed.Set("")
	m.early.Set("")
	m.closing[window] = true
	m.set(m.list.Peek())
	m.call(nil, func() (core.MachineShells, error) { return m.a.Core.CloseMachineShell(m.host, window) }, func(_ core.MachineShells, err error) {
		delete(m.closing, window)
		if err != nil {
			m.failed.Set(err.Error())
			m.look()
		}
	})
}

// set takes the list, without those that are being closed. With the one on
// screen gone, the one in its place shows.
func (m *machine) set(all []core.MachineShell) {
	all = slices.DeleteFunc(slices.Clone(all), func(x core.MachineShell) bool { return m.closing[x.Window] })
	at := index(m.list.Peek(), m.at.Peek())
	m.list.Set(all)
	switch {
	case len(all) == 0:
		m.at.Set("")
	case index(all, m.at.Peek()) < 0:
		m.at.Set(all[min(max(at, 0), len(all)-1)].Window)
	}
}

func (m *machine) show(window string) {
	if index(m.list.Peek(), window) >= 0 {
		m.at.Set(window)
	}
}

func index(all []core.MachineShell, window string) int {
	return slices.IndexFunc(all, func(x core.MachineShell) bool { return x.Window == window })
}

// term is the terminal on screen, or nil.
func (m *machine) term() *app.Term {
	if m.visit == nil {
		return nil
	}
	return m.visit.terms[m.at.Peek()]
}

// back is the machine answering again.
func (m *machine) back() {
	if m.visit == nil {
		return
	}
	for _, t := range m.visit.terms {
		t.Retry()
	}
	m.look()
}

// soon is how long after a key or a new title the names of the tabs are asked
// for: what was started is in front by then.
const soon = 700 * time.Millisecond

// changed has the tabs named again, as something else may run in one.
func (m *machine) changed() {
	if v, c := m.visit, m.a.Window(); v != nil && c != nil {
		v.wait()
		v.wait = c.After(soon, m.look)
	}
}

// atOnce is how soon a shell ends that never worked.
const atOnce = 3 * time.Second

// newTerm makes the terminal of a shell.
func (m *machine) newTerm(window string) *app.Term {
	made := time.Now()
	var t *app.Term
	t = m.a.MachineTerminal(m.host, window, func() {
		if m.visit == nil || m.visit.terms[window] != t {
			return
		}
		if time.Since(made) < atOnce {
			m.early.Set(t.Status.Peek().Why)
		}
		m.look()
	}, m.changed)
	return t
}

// do does the shortcuts of an agent's tabs for these.
func (m *machine) do(act keys.Action) bool {
	all := m.list.Peek()
	at := index(all, m.at.Peek())
	switch act {
	case keys.NewShell:
		m.open()
	case keys.CloseWindow:
		if at < 0 {
			return false
		}
		m.close(all[at].Window)
	case keys.NextWindow, keys.PrevWindow:
		if len(all) < 2 {
			m.a.Hint("There's no other tab here", "")
			break
		}
		by := map[bool]int{true: 1, false: len(all) - 1}[act == keys.NextWindow]
		m.show(all[(at+by)%len(all)].Window)
	case keys.Find:
		return m.v.find.Show(m.term())
	default:
		i := act.Place()
		if i < 0 {
			return false
		}
		if i >= len(all) {
			m.a.Hint(fmt.Sprintf("There's no tab %d here", i+1), "")
			break
		}
		m.show(all[i].Window)
	}
	return true
}

// title is a tab's: what runs in front of the shell, else the folder it's in,
// else its number. Programs choose the first two.
func title(x core.MachineShell) string {
	t := x.Program
	if t == "" {
		t = base(x.Dir)
	}
	if t == "" {
		t = x.Label
	}
	if r := []rune(t); len(r) > 100 {
		t = string(r[:100]) + "…"
	}
	if t = strings.TrimSpace(kit.Visible(t)); t == "" {
		return "shell"
	}
	return t
}

// base is the last part of a folder on a machine of any system.
func base(dir string) string {
	if t := strings.TrimRight(dir, `/\`); t != "" {
		return t[strings.LastIndexAny(t, `/\`)+1:]
	}
	return dir
}
