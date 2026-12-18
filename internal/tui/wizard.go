package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// planMsg is PlanAdd's answer.
type planMsg struct {
	plan AddPlan
	err  error
}

// addedMsg is Add's answer, with what the user asked to do next.
type addedMsg struct {
	name        string
	start, edit bool
	err         error
}

// addWizard adds a project: a form, then a review of what detection found
// and the mesh.yaml entry it will write.
type addWizard struct {
	form     *form
	plan     *AddPlan
	checking bool
	adding   bool
	err      string
}

var harnessChoices = []string{"", "claude", "agy"}

func newAddWizard(m *Model) (modal, tea.Cmd) {
	var others []string
	for _, n := range peerNames(m.snap) {
		others = append(others, n)
	}
	f := &form{
		title:  "Add a project",
		intro:  "Register a folder as a project: its agent runs in its own VM. Nothing in the folder changes; the entry goes in " + m.snap.MeshFile + ".",
		submit: "check",
		fields: []*field{
			textField("path", "Folder", "", "~/code/myproject", "the project's folder (a git repo is best: smolmesh checkpoints it)"),
			textField("name", "Name", "", "the folder's name", "how other agents and the CLI address it"),
			choiceField("harness", "Agent", harnessChoices, "", "the coding agent in its VM (default: the mesh default, claude); your host login is reused"),
			textField("model", "Model", "", "the agent's default", "e.g. sonnet, opus, haiku (claude) or gemini-3.6-flash-low (agy)"),
			multiField("peers", "Peers", others, nil, "agents it and these may message each other (both ways); change later in Peers"),
			choiceField("detect", "Toolchain", []string{"detect", "skip"}, "detect", "look at the folder (go.mod, package.json, Cargo.toml…) and install what it needs in the template"),
		},
	}
	w := &addWizard{form: f}
	return w, f.focusField(0)
}

func (w *addWizard) request() AddRequest {
	f := w.form
	return AddRequest{
		Path:    f.get("path").value(),
		Name:    f.get("name").value(),
		Harness: f.get("harness").value(),
		Model:   f.get("model").value(),
		Peers:   f.get("peers").list(),
		Detect:  f.get("detect").value() == "detect",
	}
}

func (w *addWizard) update(m *Model, msg tea.Msg) (modal, tea.Cmd) {
	switch msg := msg.(type) {
	case planMsg:
		w.checking = false
		if msg.err != nil {
			w.form.err = msg.err.Error()
			return w, nil
		}
		if msg.plan.Already != "" {
			w.form.err = fmt.Sprintf("that folder is already in the mesh as %s", msg.plan.Already)
			return w, nil
		}
		w.plan = &msg.plan
		w.err = ""
		return w, nil
	case addedMsg:
		w.adding = false
		if msg.err != nil {
			w.err = msg.err.Error()
			return w, nil
		}
		m.say(msg.name+" added to the mesh", false)
		var cmds []tea.Cmd
		cmds = append(cmds, m.snapshot())
		if msg.start {
			name := msg.name
			cmds = append(cmds, m.run(name, "starting", func() (string, error) {
				res, err := m.b.Start(m.ctx, []string{name})
				return summarize(res), err
			}))
		}
		if msg.edit {
			ed, err := newEditForm(m, msg.name)
			if err != nil {
				m.say(err.Error(), true)
				return nil, tea.Batch(cmds...)
			}
			cmds = append(cmds, ed.form.focusField(0))
			return ed, tea.Batch(cmds...)
		}
		return nil, tea.Batch(cmds...)
	}
	k, isKey := msg.(tea.KeyPressMsg)
	if w.plan != nil { // the review step
		if !isKey || w.adding {
			return w, nil
		}
		switch k.String() {
		case "esc":
			w.plan = nil
			return w, nil
		case "enter", "y", "s", "e":
			plan := *w.plan
			start, edit := k.String() == "s", k.String() == "e"
			w.adding = true
			return w, func() tea.Msg {
				err := m.b.Add(m.ctx, plan)
				return addedMsg{name: plan.Name, start: start, edit: edit, err: err}
			}
		}
		return w, nil
	}
	if w.checking {
		return w, nil
	}
	cmd, submit, cancel := w.form.update(msg)
	switch {
	case cancel:
		return nil, nil
	case submit:
		req := w.request()
		if req.Path == "" {
			w.form.err = "which folder? type its path"
			w.form.focusField(0)
			return w, nil
		}
		w.form.err = ""
		w.checking = true
		return w, func() tea.Msg {
			p, err := m.b.PlanAdd(m.ctx, req)
			return planMsg{p, err}
		}
	}
	return w, cmd
}

func (w *addWizard) view(m *Model, width int) string {
	if w.plan == nil {
		s := w.form.view(width - 6)
		if w.checking {
			s += "\n\n" + sAccent.Render("◌ looking at the folder…")
		}
		return sModal.Width(width).Render(s)
	}
	p := w.plan
	inner := width - 6
	var b strings.Builder
	b.WriteString(sTitle.Render("Add "+p.Name+"?") + "\n" + sFaint.Render(p.Dir) + "\n\n")
	switch {
	case p.Skipped != "":
		b.WriteString(sLabel.Render("toolchain") + "  " + sFaint.Render(p.Skipped) + "\n")
	case len(p.Found) > 0:
		b.WriteString(sLabel.Render("toolchain") + "  " + strings.Join(p.Found, ", ") + "\n")
	default:
		b.WriteString(sLabel.Render("toolchain") + "  " + sFaint.Render("nothing detected: the default image is used") + "\n")
	}
	if len(p.Init) > 0 {
		b.WriteString(sLabel.Render("installs") + "   " + truncate(strings.Join(p.Init, " && "), inner-12) + "\n")
	}
	if len(p.Egress) > 0 {
		b.WriteString(sLabel.Render("network") + "    " + strings.Join(p.Egress, ", ") + "\n")
	}
	if len(p.Request.Peers) > 0 {
		b.WriteString(sLabel.Render("peers") + "      " + strings.Join(p.Request.Peers, ", ") + " (both ways)\n")
	}
	if p.Note != "" {
		b.WriteString("\n" + sFaint.Render(wrap(p.Note, inner)) + "\n")
	}
	b.WriteString("\n" + sLabel.Render("mesh.yaml gets") + "\n")
	for _, l := range strings.Split(strings.TrimRight(p.YAML, "\n"), "\n") {
		b.WriteString(sAccent.Render("  "+truncate(l, inner-2)) + "\n")
	}
	if w.err != "" {
		b.WriteString("\n" + sErr.Render(wrap(w.err, inner)) + "\n")
	}
	if w.adding {
		b.WriteString("\n" + sAccent.Render("◌ adding…"))
	} else {
		b.WriteString("\n" + sKey.Render("enter") + " add   " + sKey.Render("s") + " add and start   " + sKey.Render("e") + " add, then more settings   " + sKey.Render("esc") + " back")
	}
	return sModal.Width(width).Render(b.String())
}

// editForm changes a project's own settings in mesh.yaml.
type editForm struct {
	agent  string
	form   *form
	saving bool
	loaded Settings
}

var (
	harnessSetting   = []string{"", "claude", "agy", "codex"}
	lifecycleSetting = []string{"", "resident", "on-demand", "ephemeral"}
	inboundSetting   = []string{"", "auto", "ask", "queue"}
	approvalSetting  = []string{"", "true", "false"}
)

func newEditForm(m *Model, agent string) (*editForm, error) {
	s, err := m.b.Settings(agent)
	if err != nil {
		return nil, err
	}
	if s.Remote {
		return nil, fmt.Errorf("%s runs on another host: edit it there (its mesh.yaml configures it)", agent)
	}
	f := &form{
		title: "Settings: " + agent,
		intro: "Its own keys in " + m.snap.MeshFile + ". (default) leaves a key unset: the project's .smolmesh.yaml, if any, or your mesh defaults apply. Most changes need a restart (r).",
		fields: []*field{
			choiceField("harness", "Agent", harnessSetting, s.Harness, "the coding agent: claude, agy (Antigravity) or codex"),
			textField("model", "Model", s.Model, "the agent's default", "sonnet, opus, haiku… or the harness's own model id"),
			textField("description", "Description", s.Description, "what this project is", "shown to other agents in their peer list, so they know what to ask it"),
			choiceField("lifecycle", "Lifecycle", lifecycleSetting, s.Lifecycle, "resident: starts with up · on-demand: starts when a task arrives · ephemeral: a fresh VM per task"),
			choiceField("inbound", "Inbound", inboundSetting, s.Inbound, "auto: tasks are typed in unless you're at the pane · ask: wait for you · queue: only when idle"),
			textField("idle_timeout", "Idle timeout", s.IdleTimeout, "off", "stop the agent after this long idle, e.g. 30m (on-demand agents)"),
			choiceField("approval", "Approve tasks", approvalSetting, s.Approval, "true: every task sent to it waits for you (Messages tab, y)"),
			textField("cpus", "CPUs", s.CPUs, "default", "VM CPUs"),
			textField("memory", "Memory", s.Memory, "default", "VM memory in MiB, e.g. 8192"),
			textField("egress", "Network", strings.Join(s.Egress, ", "), "none beyond the agent's API", "extra hosts the VM may reach, comma-separated (e.g. proxy.golang.org, registry.npmjs.org)"),
			areaField("init", "Setup", s.Init, "commands run once when the template is built", "one shell command per line, run as root in the template (debian:trixie)"),
		},
	}
	return &editForm{agent: agent, form: f, loaded: s}, nil
}

// settings is what was loaded with the form's fields over it: the keys the
// form doesn't show (reads, mcp, permissions…) stay as they were.
func (e *editForm) settings() Settings {
	f := e.form
	s := e.loaded
	s.Harness, s.Model, s.Description = f.get("harness").value(), f.get("model").value(), f.get("description").value()
	s.Lifecycle, s.Inbound, s.IdleTimeout = f.get("lifecycle").value(), f.get("inbound").value(), f.get("idle_timeout").value()
	s.Approval, s.CPUs, s.Memory = f.get("approval").value(), f.get("cpus").value(), f.get("memory").value()
	s.Egress, s.Init = f.get("egress").list(), f.get("init").list()
	return s
}

// savedMsg is SaveSettings' answer.
type savedMsg struct{ err error }

func (e *editForm) update(m *Model, msg tea.Msg) (modal, tea.Cmd) {
	if s, ok := msg.(savedMsg); ok {
		e.saving = false
		if s.err != nil {
			e.form.err = s.err.Error()
			return e, nil
		}
		note := "settings saved"
		for _, c := range m.snap.Cards {
			if c.Address == e.agent && running(c) {
				note += ": restart " + e.agent + " (r) to apply them"
			}
		}
		m.say(note, false)
		return nil, m.snapshot()
	}
	if e.saving {
		return e, nil
	}
	cmd, submit, cancel := e.form.update(msg)
	switch {
	case cancel:
		return nil, nil
	case submit:
		s := e.settings()
		e.saving = true
		e.form.err = ""
		return e, func() tea.Msg { return savedMsg{m.b.SaveSettings(e.agent, s)} }
	}
	return e, cmd
}

func (e *editForm) view(m *Model, width int) string {
	s := e.form.view(width - 6)
	if e.saving {
		s += "\n\n" + sAccent.Render("◌ saving…")
	}
	return sModal.Width(width).Render(s)
}
