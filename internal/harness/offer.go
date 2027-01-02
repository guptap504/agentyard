package harness

import "cmp"

// Offer is a coding agent that a machine has, as the forms show it. Another
// computer, whose forms they are, may not have its script.
type Offer struct {
	Name       string   `json:"name"`
	Label      string   `json:"label"`
	Detail     string   `json:"detail,omitempty"`
	Isolations []string `json:"isolations,omitempty"`
	// Sandboxed is UI.Sandboxed, and SandboxLogin UI.SandboxLogin.
	Sandboxed    string `json:"sandboxed,omitempty"`
	SandboxLogin bool   `json:"sandbox_login,omitempty"`
	// Asks is when it asks the user, with no sandbox. SharedLogin is why a
	// login made in an agent's window isn't that agent's alone there, and
	// Apart the same for an agent of a computer's own folder on a machine
	// (nil: no different).
	Asks        string  `json:"asks,omitempty"`
	SharedLogin string  `json:"shared_login,omitempty"`
	Apart       *string `json:"apart,omitempty"`
}

// Offers are All, for a machine of goos.
func Offers(goos string) []Offer {
	out := []Offer{}
	for _, a := range All() {
		in, ui := a.Info(), a.UI()
		o := Offer{Name: in.Name, Label: in.Label, Detail: in.Detail, Isolations: in.Isolations, Sandboxed: ui.Sandboxed, SandboxLogin: ui.SandboxLogin}
		h := a.Auth().Host
		if Runs(a, IsolationNone) {
			o.Asks = a.Status().Text.Asks
			if h != nil && h.InAgent != nil {
				o.SharedLogin = h.InAgent(IsolationNone, goos).Why
			}
		}
		if h != nil && h.InApart != nil {
			o.Apart = new(h.InApart(goos).Why)
		}
		out = append(out, o)
	}
	return out
}

// Title is its name for people.
func (o Offer) Title() string { return cmp.Or(o.Label, o.Name) }
