package broker

import (
	"cmp"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/accept"
	"github.com/guptap504/agentyard/internal/atomicfile"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sshagent"
)

// A sandboxed agent with ssh: keys reaches the user's SSH agent only
// through its ssh socket, where sshagent's filter lets it use those keys
// for logins to its SSH hosts. Each signature, and each refusal, goes to
// Activity.

func (b *Broker) serveSSH(addr string, ln net.Listener) {
	srv := &sshagent.Server{
		Source: b.sshSource,
		Policy: func() *sshagent.Policy { return b.sshPolicy(addr) },
		Log:    func(u sshagent.Use) { b.sshUsed(addr, u) },
	}
	limit := accept.Limit{Max: maxConns}
	for {
		c, err := accept.Next(ln)
		if err != nil {
			return
		}
		if c, ok := limit.Take(c); ok {
			go srv.Serve(c)
		}
	}
}

func (b *Broker) sshSource() string {
	if b.cfg.SSHAgent != nil {
		return b.cfg.SSHAgent()
	}
	return sshagent.Source()
}

func (b *Broker) knownHostsFiles() []string {
	if b.cfg.SSHKnownHosts != nil {
		return b.cfg.SSHKnownHosts
	}
	return sshagent.KnownHostsFiles(cmp.Or(b.cfg.UserHome, b.mesh().Home))
}

// sshPolicy is what addr may do with the user's keys now: nil if it may
// not (no ssh: keys, no sandbox, unknown).
func (b *Broker) sshPolicy(addr string) *sshagent.Policy {
	b.mu.Lock()
	a := b.agents[addr]
	var s *spec.Spec
	if a != nil {
		s = a.spec
	}
	if cur := b.specOf(addr); cur != nil {
		s = cur // the settings now: a key taken away stops working at once
	}
	off := s == nil || b.unisolated(s) || !s.UsesSSH(spec.IsolationVM)
	b.mu.Unlock()
	if off {
		return nil
	}
	return &sshagent.Policy{Keys: s.SSH.Keys, Hosts: sshagent.HostKeys(s.SSH.Hosts, b.knownHostsFiles())}
}

func (b *Broker) sshUsed(addr string, u sshagent.Use) {
	key := u.Key
	if u.Comment != "" {
		key = u.Comment + " (" + u.Key + ")"
	}
	detail := map[string]any{"key": u.Key, "host": u.Host}
	msg := "used your SSH key " + key + " to log in to " + u.Host
	if u.Refused != "" {
		msg = "refused the use of your SSH key " + key + ": " + u.Refused
		detail["refused"] = u.Refused
	}
	rep := progress.NewReporter(b.sink(), addr, progress.OpSSH, b.clk.Now)
	if u.Refused != "" {
		rep.Warn(progress.StepSSH, msg, detail)
	} else {
		rep.Info(progress.StepSSH, msg, detail)
	}
}

// renderSSH writes the agent's /state/ssh (its ssh config and the known
// hosts of its SSH hosts) before a start, and says which keys it gets.
// A host with no known host key can't be logged in to: the start says
// how to fix that.
func (b *Broker) renderSSH(s *spec.Spec, p *spec.Plan, rep *progress.Reporter) error {
	dir := filepath.Join(s.StateDir(b.cfg.Dir), "ssh")
	if !s.UsesSSH(p.Isolation) {
		_ = os.RemoveAll(dir)
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	keys := sshagent.HostKeys(s.SSH.Hosts, b.knownHostsFiles())
	if err := atomicfile.Write(filepath.Join(dir, "config"), []byte(spec.SSHConfig(p.Isolation == spec.IsolationGVisor || p.Isolation == spec.IsolationContainer)), 0o644); err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(dir, "known_hosts"), []byte(sshagent.KnownHostsText(keys)), 0o644); err != nil {
		return err
	}
	var unknown []string
	for _, h := range s.SSH.Hosts {
		if len(keys[h]) == 0 {
			unknown = append(unknown, h)
		}
	}
	detail := map[string]any{"keys": s.SSH.Keys, "hosts": s.SSH.Hosts}
	n := fmt.Sprintf("%d of your SSH keys", len(s.SSH.Keys))
	if len(s.SSH.Keys) == 1 {
		n = "1 of your SSH keys"
	}
	rep.Info(progress.StepSSH, n+" for "+strings.Join(s.SSH.Hosts, ", ")+", through agentyard (the keys stay on this computer)", detail)
	if len(unknown) > 0 {
		rep.Warn(progress.StepSSH, "no host key known for "+strings.Join(unknown, ", ")+", so it can't log in there: connect once from this computer (ssh "+unknown[0]+") to trust it, then restart the agent",
			map[string]any{"unknown": unknown})
	}
	return nil
}
