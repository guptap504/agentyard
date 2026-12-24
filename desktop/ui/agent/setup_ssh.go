package agent

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/sshagent"
)

var sshHosts = []string{"github.com", "gitlab.com", "bitbucket.org"}

// addKey is how to put a key into the SSH agent there.
func addKey(os string) string {
	switch os {
	case "darwin":
		return "ssh-add --apple-use-keychain ~/.ssh/id_ed25519"
	case "windows":
		return `ssh-add $env:USERPROFILE\.ssh\id_ed25519`
	}
	return "ssh-add ~/.ssh/id_ed25519"
}

func keyType(t string) string {
	t = strings.TrimPrefix(t, "ssh-")
	if r, ok := strings.CutPrefix(t, "ecdsa-sha2-nistp"); ok {
		t = "ecdsa " + r
	}
	if r, ok := strings.CutPrefix(t, "sk-"); ok {
		t = "security key " + r
	}
	return t
}

// sshAccess is an agent's use of the user's SSH keys: which keys from the SSH
// agent on its machine it may use, and for which servers. The keys never
// enter its sandbox: agentyard signs logins for it.
func sshAccess(m *setup, keys, hosts *ui.Signal[[]string]) {
	where := m.host
	if where == "" {
		where = "this computer"
	}
	on := ui.NewSignal(len(keys.Peek()) > 0)
	read := app.NewLoad(m.a, func() (core.SSHStatus, error) { return core.SSHStatus{}, nil })
	look := func() {
		of := slices.Clone(hosts.Peek())
		read.Fetch(func() (core.SSHStatus, error) {
			st, err := m.a.Core.SSHStatus(m.host, of)
			if err != nil || st == nil {
				return core.SSHStatus{}, err
			}
			return *st, nil
		})
	}
	if on.Peek() {
		m.a.Post(look) // a view's body writes no signal
	}
	changed(on.Get, func(now bool) {
		switch {
		case !now:
			keys.Set(nil)
			return
		case len(hosts.Peek()) == 0:
			hosts.Set([]string{"github.com"})
		}
		look()
	})
	changed(func() string { return strings.Join(hosts.Get(), ",") }, func(string) {
		if on.Peek() {
			look()
		}
	})
	warn := func(title, body string, more ...func()) {
		kit.Note(kit.Warn, icon.TriangleAlert, title, body, more...)
	}
	kit.Switch(on, "Use my SSH keys, for git over SSH", "")
	ui.Show(on, func() {
		kit.Note(kit.Info, icon.ShieldCheck, "", "Your private keys stay on "+where+". agentyard signs the logins it makes, with the keys you pick and only to the servers below, while it runs. Each use shows in Activity.")
		ui.Dynamic(func() {
			os := m.get().OS
			if e := read.Err.Get(); e != "" {
				warn("Couldn't ask about SSH", e)
			}
			if !read.Ready.Get() {
				if read.Busy.Get() {
					kit.Spinner(14)
				}
				return
			}
			st := read.Value.Get()
			switch {
			case st.Agent == "" && os == "windows":
				warn("No SSH agent on "+where, "Windows' OpenSSH agent isn't running. Starting it is an admin step: in an admin PowerShell run", func() {
					kit.CodeBox("Get-Service ssh-agent | Set-Service -StartupType Automatic -PassThru | Start-Service")
					ui.Text("then add your key:")
					kit.CodeBox(addKey(os))
				})
			case st.Agent == "":
				warn("No SSH agent on "+where, "Your account has no SSH agent running. Start one, add your key, then check again.")
			case st.Error != "":
				warn("The SSH agent didn't answer", st.Error)
			case len(st.Keys) == 0:
				kit.Note(kit.Warn, icon.KeyRound, "Your SSH agent has no keys", "Add the key you use for git, then check again:", func() { kit.CodeBox(addKey(os)) })
			}
			if len(st.Keys) > 0 {
				ui.Column().Role(ui.RoleGroup).Label("Keys it may use").Style(kit.Wide, s.Gap(8), s.Padding(10), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
					for _, k := range st.Keys {
						may := follow(func() bool { return slices.Contains(keys.Get(), k.Fingerprint) }, func(yes bool) {
							left := without(keys.Peek(), k.Fingerprint)
							if yes {
								left = append(left, k.Fingerprint)
							}
							keys.Set(left)
						})
						name := k.Comment
						if name == "" {
							name = "(no comment)"
						}
						kit.Checkbox(may, name, keyType(k.Type)+" · "+k.Fingerprint).Style(kit.Wide)
					}
				})
			}
		})
		// Keys it may use that the SSH agent doesn't have now.
		ui.DynamicOn(func() string {
			if !read.Ready.Get() {
				return ""
			}
			st := read.Value.Get()
			var gone []string
			for _, fp := range keys.Get() {
				if !slices.ContainsFunc(st.Keys, func(k sshagent.Key) bool { return k.Fingerprint == fp }) {
					gone = append(gone, fp)
				}
			}
			return strings.Join(gone, ", ")
		}, func(which string) {
			if which == "" {
				return
			}
			gone := strings.Split(which, ", ")
			title, it, until := "A key it may use isn't", "it", "it's"
			if len(gone) > 1 {
				title, it, until = "Keys it may use aren't", "them", "they're"
			}
			warn(title+" in your SSH agent now", fmt.Sprintf("%s. It can't use %s until %s added again.", which, it, until), func() {
				kit.Button(kit.Outline, kit.XS, nil, "Forget "+it, func() {
					keys.Set(slices.DeleteFunc(slices.Clone(keys.Peek()), func(k string) bool { return slices.Contains(gone, k) }))
				})
			})
		})
		ui.Text("Servers it may log in to").Style(kit.Small)
		kit.Chips{Values: hosts, Label: "SSH servers", Placeholder: "a server, such as github.com", Suggestions: func() []string { return sshHosts }, Check: hostProblem}.Show()
		ui.DynamicOn(func() [2]string {
			if !read.Ready.Get() {
				return [2]string{}
			}
			var unknown []string
			for _, h := range hosts.Get() {
				if known, asked := read.Value.Get().Known[h]; asked && !known {
					unknown = append(unknown, h)
				}
			}
			return [2]string{strings.Join(unknown, ", "), strings.Join(hosts.Get(), ", ")}
		}, func(h [2]string) {
			switch {
			case h[0] != "":
				first, _, _ := strings.Cut(h[0], ", ")
				warn("agentyard doesn't know "+h[0]+"'s host key", "So it can't check it's talking to the real server. Connect once from "+where+", and accept the key if it's right:", func() {
					kit.CodeBox("ssh -T git@" + first)
				})
			case h[1] != "":
				ui.Row().Style(kit.Row, s.Gap(4), kit.Small).Children(func() {
					ui.Icon(icon.Check).Style(kit.I14)
					ui.Text("host keys known for " + h[1])
				})
			}
		})
		kit.BusyButton(kit.Ghost, kit.SM, icon.RefreshCw, "Check again", read.Busy, look).Style(s.AlignSelf(s.Start))
	})
}
