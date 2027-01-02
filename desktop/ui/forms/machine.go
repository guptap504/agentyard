// Package forms has the parts of the forms that set agents up: the add
// dialogs' (package add), an agent's settings' (package agent) and the
// machines' (package machines). What a machine and its harnesses offer comes
// from core.Machine; no harness is named here.
//
//	f := forms.New(a)              // anywhere: a handler, or as a dialog opens
//	f.Open("devbox", settings)     // an agent there; "" and core.Settings{} for a new one here
//	f.Tabs(forms.Options{…})       // in a view: every setting, by tab
//	f.Blocked()                    // in a binding: why it can't be saved yet
//	f.Ready()                      // in a handler: false goes to the tab that needs an answer
//	f.Settings()                   // in a handler: what to save
package forms

import (
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/signin"
)

// Here is this computer in a sentence, as a sign-in's card names it too.
func Here() string { return signin.Computer(runtime.GOOS) }

// Where is a machine in a sentence: its name, or this computer.
func Where(host string) string {
	if host == "" {
		return Here()
	}
	return host
}

// Machine is what a machine offers agents, read each time a form opens (a
// login's state changes while the app runs). It counts only for the machine
// it came from: after At another machine nothing is offered until that one
// answers.
type Machine struct {
	a    *app.App
	host *ui.Signal[string]
	load *app.Load[core.Machine]
	// boxed: it's asked for an agent that always has a sandbox, which a
	// default of none isn't for.
	boxed bool
}

// NewMachine reads nothing until At.
func NewMachine(a *app.App) *Machine {
	return &Machine{a, ui.NewSignal(""), app.NewLoad(a, func() (core.Machine, error) { return a.Core.Machine("") }), false}
}

// At reads what the machine host ("" this one) offers.
func (m *Machine) At(host string) {
	m.host.Set(host)
	m.load.Fetch(func() (core.Machine, error) { return m.a.Core.Machine(host) })
}

// Reload reads it again and keeps what's shown till then.
func (m *Machine) Reload() { m.load.Reload() }

// Set changes what's shown, as with what a machine answered elsewhere.
func (m *Machine) Set(v core.Machine) {
	m.host.Set(v.Host)
	m.load.Set(v)
}

// Host is the machine, "" this one; it's followed, as are the rest.
func (m *Machine) Host() string { return m.host.Get() }

// Get is what it offers; until it answers, every harness and no more.
func (m *Machine) Get() core.Machine {
	if !m.load.Ready.Get() {
		v := m.a.Core.Fallback()
		v.Host = m.host.Get()
		return v
	}
	v := m.load.Value.Get()
	v.Host = m.host.Get()
	if m.boxed && v.Chose == "none" {
		v.Chose, v.Default = "", v.Best
	}
	return v
}

// Loaded says whether it answered, and Err why it didn't.
func (m *Machine) Loaded() bool { return m.load.Ready.Get() }
func (m *Machine) Err() string  { return m.load.Err.Get() }

// Stale says why it couldn't be read again, over what shows since before. Call
// it in a view.
func (m *Machine) Stale() {
	kit.ErrorBox(func() string {
		if !m.Loaded() || m.Err() == "" {
			return ""
		}
		return "What " + Where(m.Host()) + " offers couldn't be read again, so this is how it was: " + m.Err()
	})
}

// Ready is Loaded in a handler.
func (m *Machine) Ready() bool { return m.load.Ready.Peek() }

// Follow reads it again after this computer was set up again, and when the
// link to the machine comes up: a form can open before a new machine's link
// is up. Call it in a view.
func (m *Machine) Follow() {
	times := m.a.SetUp.Peek().Times
	ui.Watch(m.a.SetUp.Get, func(now, _ app.SetUp) {
		if now.Times != times && m.host.Peek() == "" {
			m.Reload()
		}
	})
	ui.Watch(m.up, func(now, _ string) {
		if now != "" {
			m.Reload()
		}
	})
}

// up is the machine's name while its link is up, else "".
func (m *Machine) up() string {
	for _, l := range m.a.Snap.Get().Links {
		if l.Host == m.host.Get() && l.Up {
			return l.Host
		}
	}
	return ""
}

// ---- what a machine's answer means for an agent

// HarnessOf is the harness an agent gets: its own, else agentyard's default.
func HarnessOf(m core.Machine, harness string) string {
	if harness == "" {
		return m.DefaultHarness
	}
	return harness
}

// HarnessName is its name for people.
func HarnessName(m core.Machine, harness string) string {
	h := HarnessOf(m, harness)
	for _, c := range m.Harnesses {
		if c.ID == h {
			return c.Label
		}
	}
	return app.HarnessName(h)
}

// noDefault says that agentyard's default can't be had on the machine: it
// isn't there, and this computer doesn't have it to bring along.
func noDefault(m core.Machine) bool {
	return !hasDefault(m) && (m.Host == "" || !slices.ContainsFunc(core.HarnessChoices(), func(c core.Choice) bool { return c.ID == m.DefaultHarness }))
}

// hasDefault says that agentyard's default is on the machine.
func hasDefault(m core.Machine) bool {
	return slices.ContainsFunc(m.Harnesses, func(c core.Choice) bool { return c.ID == m.DefaultHarness })
}

// LoginOf is a harness's login on the machine, nil when agentyard doesn't
// check it.
func LoginOf(m core.Machine, harness string) *core.Login {
	h := HarnessOf(m, harness)
	for i := range m.Logins {
		if m.Logins[i].Harness == h {
			return &m.Logins[i]
		}
	}
	return nil
}

// IsolationOf is the isolation an agent gets: its own, else the machine's
// default.
func IsolationOf(m core.Machine, isolation string) string {
	if isolation == "" {
		return m.Default
	}
	return isolation
}

// IsolationName is an isolation level's name for people.
func IsolationName(m core.Machine, id string) string {
	for _, b := range m.Sandboxes {
		if b.ID == id {
			return b.Label
		}
	}
	return id
}

// NeedsLogin says that another machine has no login to reuse, this computer
// has one it doesn't lend, and none was chosen, so the form asks rather than
// guesses. (A model that may need none asks at the start if it does.) With no
// login on either there's nothing to choose: the start asks, see SignsIn.
func NeedsLogin(m core.Machine, harness, model, auth string, loaded bool) bool {
	l := LoginOf(m, harness)
	return loaded && m.Host != "" && auth == "" && !mayNeedNone(l, model) && l != nil && l.Known && !l.Here && !l.Forwarding && l.CanForward
}

// SignsIn says that the agent reuses a login and there's none yet, on its
// machine or here: its start asks for the harness's own sign-in, and goes on
// after it.
func SignsIn(m core.Machine, harness, model, auth string) bool {
	l := LoginOf(m, harness)
	return (auth == "" || auth == "reuse" && m.Space == "") && !mayNeedNone(l, model) && l != nil && l.Known && !l.Here && !l.CanForward
}

// FreeModel says that the agent has a login, and with no model chosen its
// harness may take a free one of its own that doesn't use it.
func FreeModel(m core.Machine, harness, model, auth string) bool {
	l := LoginOf(m, harness)
	return strings.TrimSpace(model) == "" && auth != "api_key" && l != nil && len(l.Optional) > 0 && (l.Here || l.Forwarding || auth == "login" || auth == "reuse" && l.Theirs)
}

func mayNeedNone(l *core.Login, model string) bool {
	return l != nil && harness.OptionalFor(l.Optional, strings.TrimSpace(model))
}

// Upgrades are the sandboxes that a step of an administrator's would make
// available, the strongest first. defaults leaves out those that Automatic
// never picks.
func Upgrades(m core.Machine, defaults bool) []core.Sandbox {
	return slices.DeleteFunc(slices.Clone(m.Sandboxes), func(b core.Sandbox) bool {
		return b.Available || b.Upgrade == nil || defaults && b.ID == "devcontainer"
	})
}

// AsksOf is how a harness asks before it uses a tool with no sandbox.
func AsksOf(m core.Machine, harness string) string { return m.Asks[HarnessOf(m, harness)] }

// CantRun says that the harness doesn't run in the isolation chosen, or "".
func CantRun(m core.Machine, harness, isolation string) string {
	iso := IsolationOf(m, isolation)
	if iso == "" || iso == "vm" || slices.Contains(m.Runs[HarnessOf(m, harness)], iso) {
		return ""
	}
	how := map[string]string{"none": "with no isolation", "gvisor": "in a gVisor sandbox", "devcontainer": "in a dev container"}[iso]
	if how == "" {
		how = "in " + iso
	}
	return HarnessName(m, harness) + " runs only in a microVM so far: " + how + " it won't start."
}

// LoginSource says in a few words where an agent's login comes from.
func LoginSource(m core.Machine, harness, model, auth string) string {
	l, on := LoginOf(m, harness), "this computer"
	if m.Host != "" {
		on = m.Host
	}
	switch auth {
	case "", "reuse":
		if l != nil && l.Forwarding && (m.Space == "" || auth == "") {
			return l.ForwardFrom + "'s login"
		}
		if l != nil && l.Known && !l.Here && mayNeedNone(l, model) {
			return "none, for the models that need none"
		}
		if SignsIn(m, harness, model, auth) {
			return "none yet, you sign in to " + HarnessName(m, harness) + " as it starts"
		}
		if m.Space != "" && auth == "" {
			return cmpOr(m.ForwardFrom, "this computer") + "'s login"
		}
		if m.Space != "" {
			return "the login of " + on + "'s owner"
		}
		return "the login already on " + on
	case "forward":
		if l != nil && l.ForwardFrom != "" {
			return l.ForwardFrom + "'s login"
		}
		return "the login of the machine you work on"
	case "login":
		return "its own login, made once in its window"
	case "api_key":
		return "an API key, read from where you keep it"
	}
	return auth
}

// ---- keys

var (
	keyPrefix = regexp.MustCompile(`(?i)(^|[^a-z0-9])(sk-[a-z0-9_-]{16}|sk_live_|ghp_|gho_|ghu_|ghs_|ghr_|github_pat_|glpat-|xox[abeprs]-|AKIA[0-9A-Z]{12}|AIza[0-9A-Za-z_-]{20}|hf_[a-z0-9]{16}|npm_[a-z0-9]{16}|eyJ[a-z0-9_-]{16})`)
	keyName   = regexp.MustCompile(`(?i)(^|_)(api_?key|key|token|secret|password|passwd|pat|credentials?)$`)
	// keyInText is a key given in a command or a URL: "Bearer x", "--api-key
	// x", "TOKEN=x", "?token=x". One that starts with $ is a variable's name.
	keyInText = regexp.MustCompile(`(?i)(\bbearer\s+|(^|\s)--?[\w-]*(key|token|secret|password)[=\s]+|(^|[\s?&"'])\w*(key|token|secret|password)=)["']?[^\s$"'{<-][^\s"']{5,}`)
	reference = regexp.MustCompile(`^(keychain|env|file):.+`)
)

// RawKey says that a text typed where a key is kept is the key itself.
func RawKey(text string) bool {
	v := strings.TrimSpace(text)
	return !reference.MatchString(v) && (strings.HasPrefix(v, "sk-") || keyPrefix.MatchString(v) || !strings.Contains(v, ":") && len(v) > 30)
}

// KeyProblem says why a reference to an API key won't do, or "".
func KeyProblem(ref string) string {
	v := strings.TrimSpace(ref)
	switch {
	case v == "":
		return "Say where the key is kept, such as keychain:my-api-key."
	case RawKey(v):
		return "That looks like the key itself: write where it's kept instead, such as keychain:my-api-key."
	case !reference.MatchString(v):
		return "Write keychain:<service>, env:<VAR> or file:<path>."
	}
	return ""
}

// secretVar says that an environment variable holds a key as it is.
func secretVar(name, value string) bool {
	v := strings.TrimSpace(value)
	if v == "" || strings.HasPrefix(v, "$") || reference.MatchString(v) {
		return false
	}
	return keyPrefix.MatchString(v) || keyName.MatchString(strings.TrimSpace(name))
}

// secretText says that a command or a URL has a key in it.
func secretText(text string) bool {
	if keyPrefix.MatchString(text) || keyInText.MatchString(text) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(text))
	if err != nil || u.Host == "" {
		return false
	}
	_, pass := u.User.Password()
	return pass
}

// Unread says why a part of a machine's page, what, couldn't be read, and what
// to do about it. It's read again once the machine is linked anew, as after an
// update.
func Unread(a *app.App, host, what, err string, again func()) {
	if host != "" && strings.Contains(err, "is older than this one") {
		kit.Note(kit.Warn, icon.TriangleAlert, "agentyard on "+host+" is older than on this computer", "Update it, and its "+what+" show here by themselves. Its agents keep running.", func() {
			kit.Button(kit.Outline, kit.SM, icon.Update, "Update "+host, func() { a.AddMachine.Set(&app.AddMachine{Name: host, Update: true}) }).Style(s.AlignSelf(s.Start))
		})
		return
	}
	kit.ErrorBox(func() string { return "The " + what + " on " + Where(host) + " couldn't be read: " + err })
	kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Try again", again).Style(s.AlignSelf(s.Start))
}
