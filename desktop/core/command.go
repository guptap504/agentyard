package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/guest"
)

// The agentyard command in the user's terminals. On Windows the setup puts it
// on the PATH at a first install, and AddCommand does where an older one
// didn't. On macOS and Linux it's a link to the app's own in
// ~/.local/bin, so it's always the app's version. Each start of an installed
// app sees to the link; the shell's own files change only when the user asks
// (AddCommand), as ~/.local/bin isn't on every PATH.

// command is where that link goes, and what for.
type command struct {
	exe  string // the app's agentyard
	home string // the user's
	os   string
}

func (c *Core) command() (command, error) {
	home, err := os.UserHomeDir()
	return command{c.opts.CLIPath, home, runtime.GOOS}, err
}

func (m command) dir() string { return filepath.Join(m.home, ".local", "bin") }

// installed reports whether the app is where it stays: not a build in a
// repo, nor an app run from its disk image or from Downloads (which macOS
// runs from a copy that goes away).
func (m command) installed() bool {
	switch m.os {
	case "darwin":
		return strings.HasPrefix(m.exe, "/Applications/") || strings.HasPrefix(m.exe, filepath.Join(m.home, "Applications")+"/")
	case "linux": // where its AppImage installs it (runInstalled)
		return strings.HasSuffix(m.exe, "/agentyard/app/agentyard")
	}
	return false
}

// link makes the link unless there's an agentyard already. One whose app is
// gone is replaced.
func (m command) link() error {
	at := filepath.Join(m.dir(), "agentyard")
	if _, err := os.Stat(at); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if to, err := os.Readlink(at); err == nil {
		if filepath.Base(to) != "agentyard" {
			return fmt.Errorf("%s is a link to %s, which isn't there", at, to)
		}
		if err := os.Remove(at); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(m.dir(), 0o755); err != nil {
		return err
	}
	if err := os.Symlink(m.exe, at); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// linkCommand is what a start does. A test's agentyard, or one with a home
// of its own, leaves the user's terminals alone.
func (c *Core) linkCommand() {
	if m, err := c.command(); err == nil && m.installed() && os.Getenv("AGENTYARD_HOME") == "" {
		_ = m.link() // AddCommand says what's wrong
	}
}

// AddCommand has agentyard work in the user's terminals. file is the shell
// file it added a line to, "" if it needed none.
func (c *Core) AddCommand() (file string, err error) {
	if runtime.GOOS == "windows" {
		return "", addUserPath(c.opts.CLIPath)
	}
	m, err := c.command()
	if err != nil {
		return "", err
	}
	if !m.installed() {
		return "", errors.New("this app isn't installed: move it to Applications first")
	}
	if err := m.link(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(c.ctx, 2*guest.LoginEnvTimeout)
	defer cancel()
	// As a new terminal has it, and not as whatever started the app does.
	base := append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }), "PATH=/usr/bin:/bin:/usr/sbin:/sbin")
	le, err := guest.ReadLoginEnv(ctx, guest.LoginShell(), m.home, m.exe, base, guest.LoginEnvTimeout)
	if err != nil {
		return "", fmt.Errorf("agentyard is in %s; add that folder to your PATH yourself, as your shell's setup couldn't be read: %w", m.dir(), err)
	}
	return m.addPath(le.Shell, le.Env)
}

// addPath adds the link's folder to the PATH in the file that shell reads,
// if env, what the shell ends up with, hasn't an agentyard on it.
func (m command) addPath(shell string, env map[string]string) (file string, err error) {
	for _, d := range filepath.SplitList(env["PATH"]) {
		if fi, err := os.Stat(filepath.Join(d, "agentyard")); err == nil && fi.Mode().IsRegular() {
			return "", nil
		}
	}
	in := func(dir, or string) string {
		if d := env[dir]; filepath.IsAbs(d) {
			return d
		}
		return or
	}
	line := `export PATH="$HOME/.local/bin:$PATH"`
	switch shell {
	case "fish":
		file, line = filepath.Join(in("XDG_CONFIG_HOME", filepath.Join(m.home, ".config")), "fish", "conf.d", "agentyard.fish"), "fish_add_path -g ~/.local/bin"
	case "zsh":
		file = filepath.Join(in("ZDOTDIR", m.home), ".zshrc")
	case "bash":
		file = filepath.Join(m.home, ".bashrc")
		if m.os == "darwin" { // its terminals are login shells, which read the first of these
			file = filepath.Join(m.home, ".bash_profile")
			for _, f := range []string{".bash_profile", ".bash_login", ".profile"} {
				if _, err := os.Stat(filepath.Join(m.home, f)); err == nil {
					file = filepath.Join(m.home, f)
					break
				}
			}
		}
	default:
		file = filepath.Join(m.home, ".profile")
	}
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if strings.Contains(string(old), line) {
		return "", fmt.Errorf("%s adds %s to your PATH, but something after it takes it off again", file, m.dir())
	}
	add := "# The agentyard command\n" + line + "\n"
	if len(old) > 0 {
		add = "\n" + add
		if old[len(old)-1] != '\n' {
			add = "\n" + add
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(add)
	return file, errors.Join(err, f.Close())
}
