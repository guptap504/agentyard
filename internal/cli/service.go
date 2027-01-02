package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/sys"
)

// `agentyard service install|uninstall|status`: run the daemon at login, so
// another host's links (and A2A clients) find it without anyone running a
// command here first. A user service only: a launchd agent in
// ~/Library/LaunchAgents on macOS, a systemd --user unit on Linux.

// The seams the tests replace: the OS, the commands run (systemctl,
// launchctl, loginctl) and this executable's path.
var (
	serviceOS  = runtime.GOOS
	serviceRun = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return sys.CommandContext(ctx, name, args...).CombinedOutput()
	}
	serviceExe = func() (string, error) {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(exe)
	}
	serviceUID = os.Getuid
)

const (
	launchdLabel = "dev.agentyard.daemon"
	systemdUnit  = "agentyard.service"
)

// label and unit name the service: a space's (config.Space) has its id, as
// the account's own agentyard may have one too.
func (s serviceSpec) label() string {
	if id := config.SpaceID(s.Dir); id != "" {
		return launchdLabel + "." + id
	}
	return launchdLabel
}

func (s serviceSpec) unitName() string {
	if id := config.SpaceID(s.Dir); id != "" {
		return "agentyard-" + id + ".service"
	}
	return systemdUnit
}

// serviceSpec is what the unit runs.
type serviceSpec struct {
	Exe     string
	Dir     string // the agentyard home
	LogFile string
	Env     [][2]string // name, value
	Path    string      // the unit file
}

func runService(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 {
		return usagef("usage: agentyard service install [--print] | uninstall | status")
	}
	sub, rest := args[0], args[1:]
	fs := newFlagSet("service "+sub, "service install [--print] | uninstall | status", env)
	print := fs.Bool("print", false, "print the unit and what install would run; change nothing")
	pos, err := parseFlags(fs, rest)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("usage: agentyard service install [--print] | uninstall | status")
	}
	s, err := newServiceSpec(env)
	if err != nil {
		return err
	}
	switch sub {
	case "install":
		return serviceInstall(ctx, env, s, *print)
	case "uninstall":
		return serviceUninstall(ctx, env, s)
	case "status":
		return serviceStatus(ctx, env, s)
	}
	return usagef("unknown service command %q: install, uninstall or status", sub)
}

func newServiceSpec(env Env) (serviceSpec, error) {
	exe, err := serviceExe()
	if err != nil {
		return serviceSpec{}, fmt.Errorf("finding this executable: %w", err)
	}
	dir := env.dir()
	s := serviceSpec{Exe: exe, Dir: dir, LogFile: daemon.LogFile(dir)}
	s.Env = append(s.Env, [2]string{"PATH", servicePath(env.Getenv("PATH"), exe)}, [2]string{"AGENTYARD_HOME", dir})
	for _, k := range []string{daemon.EnvRexServer, daemon.EnvLogLevel, "AGENTYARD_PLUGINS", "AGENTYARD_HARNESSES"} {
		if v := env.Getenv(k); v != "" {
			s.Env = append(s.Env, [2]string{k, v})
		}
	}
	switch serviceOS {
	case "darwin":
		s.Path = filepath.Join(env.UserHome, "Library", "LaunchAgents", s.label()+".plist")
	case "linux":
		cfg := env.Getenv("XDG_CONFIG_HOME")
		if cfg == "" {
			cfg = filepath.Join(env.UserHome, ".config")
		}
		s.Path = filepath.Join(cfg, "systemd", "user", s.unitName())
	default:
		return s, fmt.Errorf("agentyard service supports macOS (launchd) and Linux (systemd --user), not %s", serviceOS)
	}
	return s, nil
}

func slicesContains(xs []string, x string) bool {
	return slices.Contains(xs, x)
}

// unit is the service file's contents.
func (s serviceSpec) unit() string {
	if serviceOS == "darwin" {
		return s.plist()
	}
	return s.systemd()
}

func (s serviceSpec) systemd() string {
	var b strings.Builder
	b.WriteString("# Written by agentyard service install; agentyard service uninstall removes it.\n")
	b.WriteString("[Unit]\nDescription=agentyard daemon (agents, links to other hosts)\n")
	b.WriteString("After=network-online.target\nWants=network-online.target\n\n")
	b.WriteString("[Service]\nType=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s daemon\n", systemdQuote(s.Exe))
	for _, kv := range s.Env {
		fmt.Fprintf(&b, "Environment=%s\n", systemdQuote(kv[0]+"="+kv[1]))
	}
	// Another daemon holding the home's lock makes this one exit 1: it's
	// tried again until that one is gone.
	b.WriteString("Restart=on-failure\nRestartSec=10\n")
	// Stopping the service stops the daemon, never the agents (their VMs
	// and Rex sessions are adopted by the next daemon).
	b.WriteString("KillMode=process\n")
	fmt.Fprintf(&b, "StandardOutput=append:%s\nStandardError=append:%s\n\n", s.LogFile, s.LogFile)
	b.WriteString("[Install]\nWantedBy=default.target\n")
	return b.String()
}

// systemdQuote quotes a word for an ExecStart= or Environment= line.
func systemdQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\$%") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}

func (s serviceSpec) plist() string {
	esc := func(v string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(v))
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by agentyard service install; agentyard service uninstall removes it. -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + s.label() + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc(s.Exe) + `</string>
		<string>daemon</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
`)
	for _, kv := range s.Env {
		fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", esc(kv[0]), esc(kv[1]))
	}
	b.WriteString(`	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>` + esc(s.LogFile) + `</string>
	<key>StandardErrorPath</key>
	<string>` + esc(s.LogFile) + `</string>
</dict>
</plist>
`)
	return b.String()
}

// commands are what install runs after writing the unit.
func (s serviceSpec) installCmds() [][]string {
	if serviceOS == "darwin" {
		dom := "gui/" + strconv.Itoa(serviceUID())
		return [][]string{
			{"launchctl", "bootout", dom + "/" + s.label()}, // an older one: errors when none (ignored)
			{"launchctl", "bootstrap", dom, s.Path},
		}
	}
	return [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", "--now", s.unitName()},
	}
}

func (s serviceSpec) uninstallCmds() [][]string {
	if serviceOS == "darwin" {
		return [][]string{{"launchctl", "bootout", "gui/" + strconv.Itoa(serviceUID()) + "/" + s.label()}}
	}
	return [][]string{{"systemctl", "--user", "disable", "--now", s.unitName()}}
}

func serviceInstall(ctx context.Context, env Env, s serviceSpec, dry bool) error {
	unit := s.unit()
	cmds := s.installCmds()
	if dry {
		fmt.Fprintf(env.Stdout, "# %s\n%s\n", s.Path, unit)
		for _, c := range cmds {
			fmt.Fprintf(env.Stdout, "# then: %s\n", strings.Join(c, " "))
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(s.Path, []byte(unit), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "wrote %s\n", s.Path)
	for i, c := range cmds {
		out, err := serviceRun(ctx, c[0], c[1:]...)
		if err != nil && !(serviceOS == "darwin" && i == 0) { // bootout of nothing fails
			return fmt.Errorf("%s: %v: %s", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
		}
	}
	fmt.Fprintf(env.Stdout, "agentyard daemon: installed as a user service; it starts at login and restarts if it fails (log: %s)\n", s.LogFile)
	if serviceOS == "linux" {
		user := env.Getenv("USER")
		out, _ := serviceRun(ctx, "loginctl", "show-user", or(user, strconv.Itoa(serviceUID())), "--property=Linger")
		if !strings.Contains(string(out), "Linger=yes") {
			fmt.Fprintf(env.Stdout, "To keep it running while you're logged out (other hosts' links need it), run: loginctl enable-linger %s\n", or(user, "$USER"))
		}
	}
	return nil
}

func serviceUninstall(ctx context.Context, env Env, s serviceSpec) error {
	if _, err := os.Stat(s.Path); err != nil {
		fmt.Fprintf(env.Stdout, "no agentyard service installed (%s)\n", s.Path)
		return nil
	}
	for _, c := range s.uninstallCmds() {
		_, _ = serviceRun(ctx, c[0], c[1:]...) // not loaded: fine
	}
	if err := os.Remove(s.Path); err != nil {
		return err
	}
	if serviceOS == "linux" {
		_, _ = serviceRun(ctx, "systemctl", "--user", "daemon-reload")
	}
	fmt.Fprintf(env.Stdout, "removed %s; the daemon stopped (agents keep running, the next daemon adopts them)\n", s.Path)
	return nil
}

func serviceStatus(ctx context.Context, env Env, s serviceSpec) error {
	if _, err := os.Stat(s.Path); err != nil {
		fmt.Fprintf(env.Stdout, "service: not installed (agentyard service install writes %s)\n", s.Path)
		return nil
	}
	var state string
	if serviceOS == "darwin" {
		out, err := serviceRun(ctx, "launchctl", "print", "gui/"+strconv.Itoa(serviceUID())+"/"+s.label())
		state = "not loaded"
		if err == nil {
			state = "loaded"
			for line := range strings.SplitSeq(string(out), "\n") {
				if k, v, ok := strings.Cut(strings.TrimSpace(line), " = "); ok && (k == "state" || k == "pid") {
					state += ", " + k + " " + v
				}
			}
		}
	} else {
		out, _ := serviceRun(ctx, "systemctl", "--user", "is-active", s.unitName())
		en, _ := serviceRun(ctx, "systemctl", "--user", "is-enabled", s.unitName())
		state = strings.TrimSpace(string(out)) + ", " + strings.TrimSpace(string(en))
	}
	fmt.Fprintf(env.Stdout, "service: installed (%s)\nstate:   %s\nlog:     %s\n", s.Path, state, s.LogFile)
	return nil
}

// serviceTools are what the daemon runs.
var serviceTools = []string{"smolvm", "rex", "ssh", "git"}

// servicePath is the daemon's PATH at login: this executable's folder,
// the folders serviceTools are in on the PATH now, then the system ones.
// Not the whole PATH: a shell's PATH carries folders that only exist in
// that session.
func servicePath(path, exe string) string {
	var dirs []string
	add := func(d string) {
		if d != "" && !slicesContains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	add(filepath.Dir(exe))
	for _, tool := range serviceTools {
		for _, d := range filepath.SplitList(path) {
			if fi, err := os.Stat(filepath.Join(d, tool)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
				add(d)
				break
			}
		}
	}
	for _, d := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		add(d)
	}
	return strings.Join(dirs, string(filepath.ListSeparator))
}
