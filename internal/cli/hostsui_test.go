package cli

import (
	"context"
	"fmt"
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
	if !strings.HasPrefix(hs[0].Space, "~/.agentyard-") || m.Space != hs[0].Space {
		t.Errorf("its folder there: %q, and %q", hs[0].Space, m.Space)
	}
	refs, err := b.RemoveHost(context.Background(), "devbox", true, nil)
	if err != nil || strings.Join(refs, ",") != "projects.trainer,peers.a" {
		t.Fatalf("remove: %q %v", refs, err)
	}
	if hs, _ := b.Hosts(); len(hs) != 0 {
		t.Errorf("still there: %+v", hs)
	}
}

func TestSSHNames(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".ssh")
	put := func(p, text string) {
		p = filepath.Join(home, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(".ssh/config", "\ufeff# mine\r\nInclude conf.d/* ~/elsewhere/ssh \"with space\" missing\r\n"+`Host orb wtt orb # the lab
  HostName = 10.0.0.2
  User me
  Include in-orb
Host *
  User nobody
  Include for-all
HOST=civo
  Hostname civo.example.com
  IdentityFile ~/.ssh/secret
Match host foo
  User x
  Include in-match
Host github.com gist.github.com
  User git
Host gl
  HostName gitlab.com
Host "quoted" -oProxyCommand=x
Host
`)
	put(".ssh/conf.d/work", "Host build !bad box? *.corp\n  User ci\nInclude conf.d/*\nInclude config\n")
	put(".ssh/with space", "Host spaced")
	put("elsewhere/ssh", "Host away\n")
	put(".ssh/for-all", "Host all\n")
	put(".ssh/in-orb", "Host never\n") // ssh reads it for orb alone
	put(".ssh/in-match", "Host nor-this\n")
	if got, want := strings.Join(sshNames(dir), " "), "build away spaced orb wtt all civo quoted"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// None, a folder in its place, one far too large: nothing to offer.
	os.MkdirAll(filepath.Join(home, "b", "config"), 0o700)
	put("c/config", "Host big\n"+strings.Repeat("#", sshConfigMax))
	for _, d := range []string{"a", "b", "c"} {
		if got := sshNames(filepath.Join(home, d)); len(got) != 0 {
			t.Errorf("%s: %q", d, got)
		}
	}

	// The ones already added say so, and nothing but names comes out.
	yard := t.TempDir()
	if err := os.WriteFile(config.MeshFile(yard), []byte("hosts:\n  lab: {url: \"ssh://me@orb\"}\n  civo: {url: \"ssh://civo\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := newUIBackend(Env{Getenv: func(k string) string { return map[string]string{"AGENTYARD_HOME": yard}[k] }, UserHome: home, Stdout: io.Discard, Stderr: io.Discard})
	got := b.SSHTargets()
	for _, x := range got {
		if want := map[string]string{"orb": "lab", "civo": "civo"}[x.Alias]; x.Host != want {
			t.Errorf("%+v, want added as %q", x, want)
		}
	}
	if s := fmt.Sprintf("%+v", got); len(got) != 8 || strings.Contains(s, "secret") || strings.Contains(s, "10.0.0.2") || strings.Contains(s, "example.com") {
		t.Error(s)
	}
}
