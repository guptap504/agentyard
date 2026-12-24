package agent

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// setup is what a machine offers an agent, for the forms: read as a form
// opens (a login's state changes while the app runs), and until then what
// every agentyard has.
type setup struct {
	a    *app.App
	host string // "" this one
	load *app.Load[core.Machine]
	none core.Machine
}

func newSetup(a *app.App, host string) *setup {
	return &setup{a: a, host: host, none: a.Core.Fallback(),
		load: app.NewLoad(a, func() (core.Machine, error) { return a.Core.Machine(host) })}
}

// read asks the machine, again after something changed there; what's shown
// stays till then.
func (m *setup) read() { m.load.Reload() }

// ready follows whether the machine has answered.
func (m *setup) ready() bool { return m.load.Ready.Get() }

func (m *setup) get() core.Machine {
	if m.load.Ready.Get() {
		return m.load.Value.Get()
	}
	return m.none
}

// key is all it offers as one value, to follow it by.
func (m *setup) key() string {
	b, _ := json.Marshal(m.get())
	return string(b)
}

// here is this computer's or the machine's name, for people.
func (m *setup) here() string {
	if m.host != "" {
		return m.host
	}
	return thisComputer(m.a)
}

func thisComputer(a *app.App) string {
	if a.Core.Info().OS == "darwin" {
		return "this Mac"
	}
	return "this computer"
}

func (m *setup) harness(id string) string {
	if id == "" {
		return m.get().DefaultHarness
	}
	return id
}

// harnessName is its name for people, or els.
func (m *setup) harnessName(id, els string) string {
	id = m.harness(id)
	for _, h := range m.get().Harnesses {
		if h.ID == id {
			return h.Label
		}
	}
	return els
}

// login is the machine's login for a harness, nil when it isn't checked.
func (m *setup) login(harness string) *core.Login {
	all, id := m.get().Logins, m.harness(harness)
	for i := range all {
		if all[i].Harness == id {
			return &all[i]
		}
	}
	return nil
}

// isolation is the one an agent gets: its own, else the machine's best (the
// mesh defaults could still choose, which the form can't see).
func (m *setup) isolation(id string) string {
	if id == "" {
		return m.get().Default
	}
	return id
}

func (m *setup) sandbox(id string) core.Sandbox { return sandboxOf(m.get(), id) }

func sandboxOf(mc core.Machine, id string) core.Sandbox {
	for _, x := range mc.Sandboxes {
		if x.ID == id {
			return x
		}
	}
	return core.Sandbox{ID: id, Label: id}
}

// asksForLogin: the machine has no login to reuse and none is chosen, so the
// form asks rather than defaults. (A machine this computer forwards its login
// to has one to reuse.)
func (m *setup) asksForLogin(harness, auth string) bool {
	l := m.login(harness)
	return m.ready() && l != nil && l.Known && !l.Here && !l.Forwarding && auth == ""
}

// needsVM says that the harness can't run in the isolation chosen.
func (m *setup) needsVM(harness, isolation string) string {
	how := map[string]string{"none": "with no isolation", "devcontainer": "in a dev container", "gvisor": "in a gVisor sandbox"}[m.isolation(isolation)]
	if how == "" || slices.Contains(m.get().Runs[m.harness(harness)], m.isolation(isolation)) {
		return ""
	}
	return m.harnessName(harness, m.harness(harness)) + " runs only in a microVM so far: " + how + " it won't start."
}

var isolationIcons = map[string]*ui.SVG{"vm": icon.MicroVM, "gvisor": icon.GVisor, "devcontainer": icon.DevContainer, "none": icon.Unisolated}

func isolationIcon(id string) *ui.SVG {
	if ic := isolationIcons[id]; ic != nil {
		return ic
	}
	return icon.Isolation
}

// ---- what's typed, checked as agentyard will

func hostProblem(h string) string {
	if strings.Contains(h, "/") {
		return h + ": a host name only, such as github.com (no scheme or path)."
	}
	return ""
}

var portForm = regexp.MustCompile(`^\d{1,5}(:\d{1,5})?$`)

func portProblem(p string) string {
	if portForm.MatchString(p) {
		return ""
	}
	return p + ": a port such as 8080, or host:guest such as 5433:5432."
}

var durationForm = regexp.MustCompile(`^(\d+(\.\d+)?(ms|s|m|h))+$`)

func durationProblem(d string) string {
	if d == "" || durationForm.MatchString(d) {
		return ""
	}
	return "A duration such as 45m or 2h."
}

var number = regexp.MustCompile(`^\d*$`)

func numberProblem(n, say string) string {
	if number.MatchString(n) {
		return ""
	}
	return say
}

func modelProblem(m string) string {
	if strings.ContainsAny(strings.TrimSpace(m), " \t") {
		return "A model ID has no spaces."
	}
	return ""
}

var (
	keyItself = regexp.MustCompile(`(?i)^sk-`)
	keyRef    = regexp.MustCompile(`^(keychain|env|file):.+`)
)

// keyRefProblem says why an API key reference won't do.
func keyRefProblem(ref string) string {
	switch v := strings.TrimSpace(ref); {
	case v == "":
		return "Say where the key is kept, such as keychain:anthropic-key."
	case keyItself.MatchString(v), !strings.Contains(v, ":") && len(v) > 30:
		return "That looks like the key itself: write where it's kept instead, such as keychain:anthropic-key."
	case !keyRef.MatchString(v):
		return "Write keychain:<service>, env:<VAR> or file:<path>."
	}
	return ""
}

// slice is a signal of a list, which tells of every change.
func slice[T any](v []T) *ui.Signal[[]T] { return ui.NewSignalFunc(slices.Clone(v), nil) }

// changed runs fn as get's value changes, and not at first as ui.Watch does.
func changed[T comparable](get func() T, fn func(now T)) {
	first := true
	ui.Watch(get, func(now, _ T) {
		if first {
			first = false
			return
		}
		fn(now)
	})
}

// follow is a control's signal: it shows get, and set hears the user.
func follow[T comparable](get func() T, set func(T)) *ui.Signal[T] {
	v := ui.NewSignal(ui.Untrack(get))
	ui.Watch(get, func(now, _ T) { v.Set(now) })
	ui.Watch(v.Get, func(now, _ T) {
		if now != ui.Untrack(get) {
			set(now)
		}
	})
	return v
}

// ---- which agent it is

// harnessSelect chooses the coding agent: the machine's, those it can't run
// disabled with why.
func harnessSelect(m *setup, v *ui.Signal[string]) ui.Element {
	return kit.Select(v, "Agent", func() []kit.Option {
		out := []kit.Option{{Label: "Default", Detail: "the project's or mesh's choice, else " + m.harnessName("", "agentyard's own"), Icon: icon.Sparkles}}
		for _, h := range m.get().Harnesses {
			o := kit.Option{Value: h.ID, Label: h.Label, Detail: h.Detail, Icon: icon.Harness}
			if !h.Available && h.ID != v.Get() {
				if o.Disabled = h.Why; o.Disabled == "" {
					o.Disabled = "not on " + m.here()
				}
			}
			out = append(out, o)
		}
		return out
	})
}

// modelPicker chooses the model: the harness's own default, or another. It
// asks the harness on the agent's machine which ones it can use only when
// told to, as that takes a moment and its login there; any other ID can be
// typed.
func modelPicker(m *setup, harness, v *ui.Signal[string]) {
	type answer struct {
		harness string
		models  []core.Choice
	}
	asked, call := ui.NewSignalFunc(answer{}, nil), m.a.NewCall()
	askedOf := ui.NewSignal("") // the harness the last question was for
	models := func() []core.Choice {
		if r := asked.Get(); r.harness == m.harness(harness.Get()) {
			return r.models
		}
		return nil
	}
	name := func() string { return m.harnessName(harness.Get(), "the agent") }
	kit.Combo(v, "Model", "Its own default", func() []kit.Option {
		out := []kit.Option{{Label: "Default", Detail: name() + "'s own default"}}
		for _, c := range models() {
			out = append(out, kit.Option{Value: c.ID, Label: c.Label, Detail: c.Detail})
		}
		return out
	})
	ask := func() {
		h := ui.Untrack(func() string { return m.harness(harness.Get()) })
		askedOf.Set(h)
		var got []core.Choice
		call.Run(func() (err error) {
			got, err = m.a.Core.Models(m.host, h)
			return err
		}, func() { asked.Set(answer{h, got}) })
	}
	where := "on this machine"
	if m.host != "" {
		where = "on " + m.host
	}
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.DynamicOn(func() string {
			switch {
			case call.Busy.Get():
				return "Asking " + name() + "…"
			case models() != nil:
				return "Ask " + name() + " again"
			}
			return "Choose another model…"
		}, func(label string) {
			ic := icon.ListPlus
			if ui.Untrack(models) != nil {
				ic = icon.RotateCw
			}
			kit.BusyButton(kit.Ghost, kit.XS, ic, label, call.Busy, ask)
		})
		ui.Text(func() string {
			if ms := models(); ms != nil {
				return kit.Plural(len(ms), "model") + " listed by " + name() + " " + where + ", with its login there"
			}
			return "lists the models " + name() + " " + where + " can use with its login"
		}).Style(kit.Small, kit.Grow)
	})
	kit.ErrorBox(func() string {
		if askedOf.Get() != m.harness(harness.Get()) {
			return ""
		}
		return call.Err.Get()
	})
}
