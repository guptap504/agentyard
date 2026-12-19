package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/ui"
)

// The app's Machines: adding one reports each step and keeps forwarding
// on an update, the list shows the agents there, and removing takes them
// out of mesh.yaml.
func TestMachinesFromTheApp(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "agentyard")
	if err := os.WriteFile(exe, []byte("the cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "linux" {
		dir := filepath.Join(filepath.Dir(exe), "linux-"+runtime.GOARCH)
		os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(filepath.Join(dir, "agentyard"), []byte("linux build"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeRemote{man: setup.Manifest{Sandbox: setup.SandboxNone, SandboxWhy: "no /dev/kvm"}}
	old := sshRun
	sshRun = f.run
	t.Cleanup(func() { sshRun = old })
	home := t.TempDir()
	env := Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Exe: exe, Stdout: io.Discard, Stderr: io.Discard}
	b := newUIBackend(env)

	var steps []string
	m, err := b.AddHost(context.Background(), ui.HostRequest{Name: "devbox", Target: " me@devbox "}, func(e progress.Event) { steps = append(steps, e.Step+" "+string(e.Status)) })
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) < 4 || steps[0] != "ssh start" || steps[len(steps)-1] != "mesh ok" {
		t.Errorf("steps %q", steps)
	}
	if m.Host != "devbox" || m.Default != config.IsolationNone || !strings.HasPrefix(m.Platform, "Linux") || len(m.Logins) != 1 || m.Logins[0].Here || !m.Logins[0].CanForward {
		t.Errorf("machine %+v", m)
	}
	if runtime.GOOS == "linux" && string(f.bin) != "the cli" {
		t.Errorf("copied %q, not the CLI", f.bin)
	}

	// Forwarding on, then an update: it stays on.
	if err := b.ForwardLogin("devbox", true); err != nil {
		t.Fatal(err)
	}
	if m, err = b.AddHost(context.Background(), ui.HostRequest{Name: "devbox", Target: "me@devbox"}, nil); err != nil || !m.Logins[0].Forwarding {
		t.Fatalf("update: %+v %v", m.Logins, err)
	}

	// An agent there, peered with one here.
	mesh := config.MeshFile(home)
	data, _ := os.ReadFile(mesh)
	data = append(data, []byte("projects:\n  a: { path: ~/a }\n  trainer: { host: devbox }\npeers:\n  a: [trainer@devbox]\n")...)
	if err := os.WriteFile(mesh, data, 0o644); err != nil {
		t.Fatal(err)
	}
	hs, err := b.Hosts()
	if err != nil || len(hs) != 1 || hs[0].Target != "me@devbox" || !hs[0].ForwardLogin || strings.Join(hs[0].Agents, ",") != "trainer@devbox" {
		t.Fatalf("hosts %+v %v", hs, err)
	}
	refs, err := b.RemoveHost("devbox")
	if err != nil || strings.Join(refs, ",") != "projects.trainer,peers.a" {
		t.Fatalf("remove: %q %v", refs, err)
	}
	if hs, _ := b.Hosts(); len(hs) != 0 {
		t.Errorf("still there: %+v", hs)
	}
}

func TestSSHTargets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".ssh")
	os.MkdirAll(filepath.Join(dir, "conf.d"), 0o700)
	os.WriteFile(filepath.Join(dir, "config"), []byte(`# mine
Include conf.d/*
Host orb wtt
  HostName = 10.0.0.2
  User me
Host *
  User nobody
Host civo
  Hostname civo.example.com
  Port 2222
Match host foo
  User x
Host github.com gist.github.com
  User git
Host gl
  HostName gitlab.com
`), 0o600)
	os.WriteFile(filepath.Join(dir, "conf.d", "work"), []byte("Host build !bad box?\n  User ci\n"), 0o600)
	got := sshTargets(dir)
	want := []ui.SSHTarget{{Alias: "build", User: "ci"}, {Alias: "orb", HostName: "10.0.0.2", User: "me"}, {Alias: "wtt", HostName: "10.0.0.2", User: "me"}, {Alias: "civo", HostName: "civo.example.com", Port: "2222"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := sshTargets(filepath.Join(t.TempDir(), "none")); got == nil || len(got) != 0 {
		t.Errorf("no config: %+v", got)
	}
}
