package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
)

// serviceEnv runs agentyard service against a temp HOME, with launchctl,
// systemctl and loginctl recorded, never run.
func serviceEnv(t *testing.T, goos string) (Env, *[]string, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	var ran []string
	oldOS, oldRun, oldExe, oldUID := serviceOS, serviceRun, serviceExe, serviceUID
	t.Cleanup(func() { serviceOS, serviceRun, serviceExe, serviceUID = oldOS, oldRun, oldExe, oldUID })
	serviceOS = goos
	serviceRun = func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if name == "loginctl" {
			return []byte("Linger=no\n"), nil
		}
		return nil, nil
	}
	serviceExe = func() (string, error) { return "/opt/smol mesh/bin/agentyard", nil }
	serviceUID = func() int { return 501 }
	vars := map[string]string{"PATH": "/usr/bin:/bin", "USER": "me", "AGENTYARD_REX_SERVER": "unix:///tmp/r.sock"}
	var out bytes.Buffer
	env := Env{Stdout: &out, Stderr: &out, UserHome: home, Getenv: func(k string) string { return vars[k] }}
	return env, &ran, &out
}

func TestServiceLaunchd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agentyard service runs the daemon under launchd or systemd, macOS and Linux only")
	}
	env, ran, out := serviceEnv(t, "darwin")
	ctx := context.Background()
	if code := Run(ctx, []string{"service", "status"}, env); code != 0 || !strings.Contains(out.String(), "not installed") {
		t.Fatalf("status before: %d %s", code, out)
	}
	if code := Run(ctx, []string{"service", "install"}, env); code != 0 {
		t.Fatalf("install: %d %s", code, out)
	}
	plist := filepath.Join(env.UserHome, "Library", "LaunchAgents", "dev.agentyard.daemon.plist")
	raw, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(raw, new(any)); err != nil {
		t.Errorf("not XML: %v", err)
	}
	for _, want := range []string{
		"<string>dev.agentyard.daemon</string>",
		"<string>/opt/smol mesh/bin/agentyard</string>\n\t\t<string>daemon</string>",
		"<key>PATH</key>\n\t\t<string>/opt/smol mesh/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>",
		"<key>AGENTYARD_HOME</key>\n\t\t<string>" + filepath.Join(env.UserHome, ".agentyard") + "</string>",
		"<key>AGENTYARD_REX_SERVER</key>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>SuccessfulExit</key>\n\t\t<false/>",
		"agentyardd.log</string>",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("plist lacks %q:\n%s", want, raw)
		}
	}
	if got := strings.Join(*ran, "\n"); got != "launchctl bootout gui/501/dev.agentyard.daemon\nlaunchctl bootstrap gui/501 "+plist {
		t.Errorf("ran:\n%s", got)
	}
	out.Reset()
	if code := Run(ctx, []string{"service", "status"}, env); code != 0 || !strings.Contains(out.String(), "service: installed") {
		t.Errorf("status: %d %s", code, out)
	}
	*ran = nil
	if code := Run(ctx, []string{"service", "uninstall"}, env); code != 0 {
		t.Fatalf("uninstall: %d %s", code, out)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Error("the plist is still there")
	}
	if got := strings.Join(*ran, "\n"); got != "launchctl bootout gui/501/dev.agentyard.daemon" {
		t.Errorf("uninstall ran:\n%s", got)
	}
}

func TestServiceSystemd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agentyard service runs the daemon under launchd or systemd, macOS and Linux only")
	}
	env, ran, out := serviceEnv(t, "linux")
	ctx := context.Background()
	if code := Run(ctx, []string{"service", "install", "--print"}, env); code != 0 || !strings.Contains(out.String(), "# then: systemctl --user enable --now agentyard.service") || len(*ran) != 0 {
		t.Fatalf("--print: %d %s %v", code, out, *ran)
	}
	out.Reset()
	if code := Run(ctx, []string{"service", "install"}, env); code != 0 {
		t.Fatalf("install: %d %s", code, out)
	}
	unit := filepath.Join(env.UserHome, ".config", "systemd", "user", "agentyard.service")
	raw, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ExecStart="/opt/smol mesh/bin/agentyard" daemon`,
		`Environment="PATH=/opt/smol mesh/bin:/usr/bin:/bin:/usr/sbin:/sbin"`,
		"Environment=AGENTYARD_HOME=" + filepath.Join(env.UserHome, ".agentyard"),
		"Restart=on-failure", "KillMode=process", "WantedBy=default.target",
		"StandardError=append:" + filepath.Join(env.UserHome, ".agentyard", "agentyardd.log"),
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("unit lacks %q:\n%s", want, raw)
		}
	}
	if got := strings.Join(*ran, "\n"); got != "systemctl --user daemon-reload\nsystemctl --user enable --now agentyard.service\nloginctl show-user me --property=Linger" {
		t.Errorf("ran:\n%s", got)
	}
	if !strings.Contains(out.String(), "loginctl enable-linger me") {
		t.Errorf("no linger hint:\n%s", out)
	}
	*ran = nil
	if code := Run(ctx, []string{"service", "uninstall"}, env); code != 0 {
		t.Fatal(out)
	}
	if got := strings.Join(*ran, "\n"); got != "systemctl --user disable --now agentyard.service\nsystemctl --user daemon-reload" {
		t.Errorf("uninstall ran:\n%s", got)
	}
	if code := Run(ctx, []string{"service", "frob"}, env); code != 2 {
		t.Errorf("unknown subcommand: %d", code)
	}
}

// The unit's PATH is the tools' folders, not the installing shell's PATH.
func TestServicePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agentyard service runs the daemon under launchd or systemd, macOS and Linux only")
	}
	tmp := t.TempDir()
	tools, session := filepath.Join(tmp, "tools"), filepath.Join(tmp, "session-only")
	os.MkdirAll(tools, 0o755)
	os.MkdirAll(session, 0o755)
	for _, f := range []string{"smolvm", "rex"} {
		os.WriteFile(filepath.Join(tools, f), []byte("#!/bin/sh\n"), 0o755)
	}
	os.WriteFile(filepath.Join(session, "rm"), []byte("#!/bin/sh\n"), 0o755)
	got := servicePath(session+":"+tools+":/usr/bin", "/opt/sm/bin/agentyard")
	if want := "/opt/sm/bin:" + tools + ":/usr/bin:/bin:/usr/sbin:/sbin"; got != want {
		t.Errorf("servicePath = %q, want %q", got, want)
	}
}

// The service of a space (config.Space) is beside the account's own: another
// name, another file, and removing it leaves the other.
func TestServiceOfASpace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agentyard service runs the daemon under launchd or systemd, macOS and Linux only")
	}
	for goos, x := range map[string]struct{ dir, own, space string }{
		"darwin": {"Library/LaunchAgents", "dev.agentyard.daemon.plist", "dev.agentyard.daemon.abc123.plist"},
		"linux":  {".config/systemd/user", "agentyard.service", "agentyard-abc123.service"},
	} {
		t.Run(goos, func(t *testing.T) {
			env, ran, out := serviceEnv(t, goos)
			own := env.Getenv
			space := env
			dir := filepath.Join(env.UserHome, config.SpaceName("abc123"))
			if _, err := config.JoinSpace(dir, "me0001", "mine", time.Now()); err != nil {
				t.Fatal(err)
			}
			space.Getenv = func(k string) string {
				if k == "AGENTYARD_HOME" {
					return dir
				}
				return own(k)
			}
			do := func(e Env, what string) {
				t.Helper()
				if code := Run(context.Background(), []string{"service", what}, e); code != 0 {
					t.Fatalf("%s: %d %s", what, code, out)
				}
			}
			at := func(name string) string { return filepath.Join(env.UserHome, filepath.FromSlash(x.dir), name) }
			do(env, "install")
			before, err := os.ReadFile(at(x.own))
			if err != nil {
				t.Fatal(err)
			}
			do(space, "install")
			b, err := os.ReadFile(at(x.space))
			if err != nil || !strings.Contains(string(b), dir) {
				t.Fatalf("%v:\n%s", err, b)
			}
			*ran = nil
			do(space, "uninstall")
			for _, l := range *ran {
				if !strings.Contains(l, "abc123") && !strings.HasSuffix(l, "daemon-reload") {
					t.Errorf("it ran %s", l)
				}
			}
			if _, err := os.Stat(at(x.space)); !os.IsNotExist(err) {
				t.Errorf("still there: %v", err)
			}
			if after, err := os.ReadFile(at(x.own)); err != nil || !bytes.Equal(before, after) {
				t.Errorf("the owner's changed: %v", err)
			}
		})
	}
}
