package setup

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// engines fakes a Linux machine's container engines: name → "rootless",
// "root" or "down"; pm is its package manager.
func engines(t *testing.T, pm string, es map[string]string) Options {
	return Options{
		Home: t.TempDir(), User: t.TempDir(), GOOS: "linux", GOARCH: "amd64", Username: "civo",
		AgentUID: func() (int, error) { return 100999, nil },
		LookPath: func(name string) (string, error) {
			if _, ok := es[name]; ok || name == pm {
				return "/opt/fake/" + name, nil
			}
			return "", errors.New("not found")
		},
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			e := strings.TrimPrefix(name, "/opt/fake/")
			state, ok := es[e]
			if !ok || state == "down" {
				return nil, errors.New("Cannot connect to the daemon")
			}
			switch {
			case args[0] == "version":
				return []byte("29.0\n"), nil
			case e == "podman":
				return []byte(map[bool]string{true: "true", false: "false"}[state == "rootless"]), nil
			default:
				return []byte(map[bool]string{true: `["name=seccomp","name=rootless"]`, false: `["name=seccomp"]`}[state == "rootless"]), nil
			}
		},
	}
}

func TestContainerAdminSteps(t *testing.T) {
	defer func(c func(string) []string) { candidates = c }(candidates)
	candidates = func(string) []string { return nil }
	cases := []struct {
		name    string
		pm      string
		es      map[string]string
		kind    string // the engine chosen
		command string // the admin step offered ("" none)
		relogin bool
	}{
		{"no engine", "apt-get", map[string]string{}, "", "sudo apt-get install -y podman", false},
		{"no engine, dnf", "dnf", map[string]string{}, "", "sudo dnf install -y podman", false},
		{"docker down", "apt-get", map[string]string{"docker": "down"}, "", "sudo usermod -aG docker civo", true},
		{"rootless docker", "apt-get", map[string]string{"docker": "rootless"}, "docker", "", false},
		{"rootless docker and podman", "apt-get", map[string]string{"docker": "rootless", "podman": "rootless"}, "podman", "", false},
		{"rootful docker", "apt-get", map[string]string{"docker": "root"}, "docker", "", false},
	}
	for _, c := range cases {
		got := DetectContainer(context.Background(), engines(t, c.pm, c.es))
		if c.kind != "" && got.Kind != c.kind {
			t.Errorf("%s: engine %q, want %q", c.name, got.Kind, c.kind)
		}
		cmd, relogin := "", false
		if got.Upgrade != nil {
			cmd, relogin = got.Upgrade.Command, got.Upgrade.Relogin
		}
		if cmd != c.command || relogin != c.relogin {
			t.Errorf("%s: admin step %q (relogin %v), want %q (%v)", c.name, cmd, relogin, c.command, c.relogin)
		}
		if c.name == "rootless docker" && got.AgentUID != 100999 {
			t.Errorf("rootless docker: agent uid %d", got.AgentUID)
		}
		if strings.Contains(got.Fix, "sudo") {
			t.Errorf("%s: a command is buried in the fix: %q", c.name, got.Fix)
		}
	}
}
