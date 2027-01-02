package matrix

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// cell is one configuration of an agent, made by clicks.
type cell struct {
	Name   string
	Folder string // the project folder's name; "" for the agent's
	// Harness, Isolation and Login are what's chosen in the form, by ID.
	Harness, Isolation, Login string
	// NoLogin: the computer has no login of the harness when it's added.
	NoLogin bool
	Model   string
	Runs    string // the entry of the form's list: "Always on"; "" for the default
	Peers   []string
	Memory  string // of its VM, in MiB
	Host    string // the machine it's on, "" for this one
}

func (c cell) addr() string {
	if c.Host != "" {
		return c.Name + "@" + c.Host
	}
	return c.Name
}

var isolations = map[string]string{"": "Automatic", "vm": "MicroVM", "gvisor": "gVisor sandbox", "devcontainer": "Dev container", "none": "No isolation"}

func (c cell) loginCard() string {
	switch c.Login {
	case "forward":
		return "Use …" // this computer's, which the form has chosen by itself
	case "login":
		return "Log in once in its window"
	case "api_key":
		return "API key"
	}
	if c.Host != "" {
		return "Use the login that's on " + c.Host // its owner's
	}
	return "Reuse this machine's login"
}

// project makes the cell's folder: a git repository with a few files. It
// returns what's in it, to compare later.
func (w *world) project(c cell) (dir string, had map[string]string, err error) {
	name := c.Folder
	if name == "" {
		name = c.Name
	}
	if c.Host != "" && !w.far.win {
		dir = w.far.in("w", name)
		if err := w.far.project(dir, name); err != nil {
			return "", nil, err
		}
		return w.far.typed(dir), w.far.contents(dir), nil
	}
	dir = w.in("w", name)
	if c.Host != "" {
		dir = filepath.Join(w.far.set.Dir, "w", name)
	}
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		return "", nil, err
	}
	for f, text := range map[string]string{"README.md": "# " + name + "\n", "src/main.txt": "one\ntwo\n", ".gitignore": "ignored\n", "ignored": "kept\n"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644); err != nil {
			return "", nil, err
		}
	}
	for _, a := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-q", "-m", "first"}} {
		g := exec.Command("git", a...)
		g.Dir, g.Env = dir, w.env()
		if out, err := g.CombinedOutput(); err != nil {
			return "", nil, fmt.Errorf("git %v: %w: %s", a, err, out)
		}
	}
	return dir, w.contents(dir), nil
}

func (w *world) contentsOf(c cell, dir string) map[string]string {
	if c.Host != "" {
		return w.far.contents(dir)
	}
	return w.contents(dir)
}

// contents is every file of a project with its text, git's own but for the
// commit it's at and what it says has changed.
func (w *world) contents(dir string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		b, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(b)
		return nil
	})
	for _, a := range [][]string{{"status", "--porcelain"}, {"rev-parse", "HEAD"}, {"config", "--local", "--list"}} {
		g := exec.Command("git", a...)
		g.Dir, g.Env = dir, w.env()
		b, _ := g.CombinedOutput()
		out["git "+a[0]] = string(b)
	}
	return out
}

func differ(was, now map[string]string) string {
	var out []string
	for k, v := range was {
		if x, ok := now[k]; !ok {
			out = append(out, k+" is gone")
		} else if x != v {
			out = append(out, fmt.Sprintf("%s was %q, is %q", k, v, x))
		}
	}
	for k := range now {
		if _, ok := was[k]; !ok {
			out = append(out, k+" is new")
		}
	}
	return strings.Join(out, "; ")
}

const dialog = "Add an agent"

// usual is the harness of an agent when any will do: one that asks nothing
// before it takes work, as Claude Code does in a folder it has not seen.
const usual = "opencode"

// askForm opens the form for the cell's machine: another one's from its page,
// as its menu in the sidebar is the system's, which no test can reach.
func (w *world) askForm(c cell) error {
	if c.Host == "" {
		return w.click(want{Role: "button", Label: "Add an agent…"})
	}
	return errors.Join(w.sheet(c.Host), w.click(want{Role: "button", Label: "Add an agent here"}))
}

// form fills "Add a project" in for a cell, up to the button that checks it.
func (w *world) form(c cell, dir string) error {
	if err := w.askForm(c); err != nil {
		return err
	}
	in := func(role, label string) want { return want{Role: role, Label: label, In: dialog} }
	if err := w.fill(in("textField", "Folder"), dir); err != nil {
		return err
	}
	if err := w.fill(in("textField", "Name"), c.Name); err != nil {
		return err
	}
	if len(c.Peers) > 0 || c.Model != "" || c.Runs != "" {
		if err := w.click(in("button", "More options")); err != nil {
			return err
		}
	}
	for _, p := range c.Peers {
		if err := w.click(want{Role: "button", Label: p, In: "Peers"}); err != nil {
			return err
		}
	}
	if c.Harness != "" {
		if err := w.choose(in("popUpButton", "Agent"), harnessLabel(c.Harness)); err != nil {
			return err
		}
	}
	if c.Model != "" {
		if err := w.fill(in("comboBox", "Model"), c.Model); err != nil {
			return err
		}
	}
	if c.Runs != "" {
		if err := w.choose(in("popUpButton", "Runs"), c.Runs); err != nil {
			return err
		}
	}
	if err := w.isolationAndLogin(c, dialog); err != nil || c.Memory == "" {
		return err
	}
	if err := w.click(in("tab", "Advanced")); err != nil {
		return err
	}
	return w.fill(in("comboBox", "Memory"), c.Memory)
}

// isolationAndLogin does the tab of that name, in the add form or an
// agent's settings.
func (w *world) isolationAndLogin(c cell, dialog string) error {
	if err := w.click(want{Role: "tab", Label: "Isolation & login", In: dialog}); err != nil {
		return err
	}
	if err := w.click(want{Role: "radio", Label: isolations[c.Isolation], In: "Isolation"}); err != nil {
		return err
	}
	if c.Login == "" {
		return nil
	}
	if err := w.click(want{Role: "radio", Label: c.loginCard(), In: "Login"}); err != nil {
		return err
	}
	if c.Login == "api_key" {
		return w.fill(want{Role: "textField", Label: "Where the API key is kept", In: dialog}, "file:"+w.keyFile(c))
	}
	return nil
}

// keyFile is on this computer for an agent on another machine too: the form
// offers to keep its key here first.
func (w *world) keyFile(c cell) string { return w.in("p", "key."+c.Harness) }

// add checks the form and presses Add.
func (w *world) add(c cell) error {
	if err := w.click(want{Role: "button", Label: "Add and start", In: dialog}); err != nil {
		return errors.Join(err, errors.New(w.said()))
	}
	return nil
}
