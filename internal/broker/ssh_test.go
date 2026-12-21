package broker

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	sshag "golang.org/x/crypto/ssh/agent"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// An agent with ssh: keys gets its own SSH socket, which lists only its
// keys from the user's agent, refuses an unbound signature (in
// Activity), and is written its ssh config and known hosts at start.
func TestSSHSocket(t *testing.T) {
	_, pa, _ := ed25519.GenerateKey(rand.Reader)
	_, pb, _ := ed25519.GenerateKey(rand.Reader)
	ring := sshag.NewKeyring()
	ring.Add(sshag.AddedKey{PrivateKey: pa, Comment: "work"})
	ring.Add(sshag.AddedKey{PrivateKey: pb, Comment: "personal"})
	sa, _ := ssh.NewSignerFromKey(pa)
	dir, _ := os.MkdirTemp("", "ssh")
	defer os.RemoveAll(dir)
	up := filepath.Join(dir, "up.sock")
	ln, err := net.Listen("unix", up)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go sshag.ServeAgent(ring, c)
		}
	}()
	kh := filepath.Join(dir, "known_hosts")
	os.WriteFile(kh, []byte("git.example.org ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\n"), 0o600)

	var log eventLog
	mesh := strings.Replace(testMesh, "backend:  { path: $ROOT/backend,", "backend:  { path: $ROOT/backend, ssh: { keys: ["+ssh.FingerprintSHA256(sa.PublicKey())+"], hosts: [github.com, git.example.org, nowhere.example] },", 1)
	h := newHarness(t, withShortDir(t), withEvents(&log), withMesh(mesh[strings.Index(mesh, "projects:"):]), func(_ *harness, c *Config) {
		c.SSHAgent = func() string { return up }
		c.SSHKnownHosts = []string{kh}
	})
	if err := h.b.ListenAgents(t.Context()); err != nil {
		t.Fatal(err)
	}
	client := func(name string) sshag.ExtendedAgent {
		c, err := net.Dial("unix", SSHSocketPath(h.b.cfg.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(10 * time.Second))
		return sshag.NewClient(c).(sshag.ExtendedAgent)
	}
	ks, err := client("backend").List()
	if err != nil || len(ks) != 1 || ks[0].Comment != "work" {
		t.Fatalf("backend's keys = %v, %v", ks, err)
	}
	if ks, err := client("frontend").List(); err != nil || len(ks) != 0 {
		t.Errorf("frontend has no ssh: but lists %v, %v", ks, err)
	}
	if _, err := client("backend").Sign(sa.PublicKey(), []byte("data")); err == nil {
		t.Error("signed with no session bound")
	}
	var seen []string
	defer func() {
		if t.Failed() {
			t.Logf("events: %q", seen)
		}
	}()
	eventually(t, "the refusal in Activity", func() bool {
		for _, e := range log.takeAll("backend") {
			seen = append(seen, string(e.Op)+" "+e.Msg)
			if e.Op == progress.OpSSH && strings.Contains(e.Msg, "refused the use of your SSH key work") {
				return true
			}
		}
		return false
	})

	// At start: its ssh config and the known hosts of its hosts.
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == "idle" })
	s := h.b.specOf("backend")
	khText, err := os.ReadFile(filepath.Join(s.StateDir(h.b.cfg.Dir), "ssh", "known_hosts"))
	if err != nil || !strings.Contains(string(khText), "git.example.org ssh-ed25519 ") || strings.Count(string(khText), "github.com ") != 3 {
		t.Errorf("known_hosts:\n%s (%v)", khText, err)
	}
	if cfg, _ := os.ReadFile(filepath.Join(s.StateDir(h.b.cfg.Dir), "ssh", "config")); !strings.Contains(string(cfg), "IdentityAgent "+spec.SSHGuestSocket) {
		t.Errorf("config:\n%s", cfg)
	}
	var warned bool
	for _, e := range log.take("backend") {
		if e.Step == progress.StepSSH && strings.Contains(e.Msg, "no host key known for nowhere.example") {
			warned = true
		}
	}
	if !warned {
		t.Error("no warning for a host with no known host key")
	}
}
