package cli

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/ui"
)

// The app's Machines: the hosts in mesh.yaml, adding one (host add), and
// taking one out.

func (b *uiBackend) Hosts() ([]ui.Host, error) {
	m, err := config.LoadMesh(config.MeshFile(b.env.dir()), b.env.UserHome)
	if err != nil {
		return nil, err
	}
	out := []ui.Host{}
	for _, h := range m.Hosts {
		uh := ui.Host{Name: h.Name, Target: strings.TrimPrefix(h.URL, "ssh://"), SSHArgs: h.SSHArgs, ForwardLogin: h.ForwardLogin, Agents: []string{}}
		for _, p := range m.Projects {
			if p.Host == h.Name {
				uh.Agents = append(uh.Agents, p.Address().String())
			}
		}
		out = append(out, uh)
	}
	return out, nil
}

func (b *uiBackend) AddHost(ctx context.Context, req ui.HostRequest, step func(progress.Event)) (ui.Machine, error) {
	// Updating a host keeps its forwarding. A new one starts with it, so that
	// an agent there needs no login step; the app says so, with the way to
	// turn it off.
	forward := true
	if m, err := config.LoadMesh(config.MeshFile(b.env.dir()), b.env.UserHome); err == nil {
		if h := m.Host(req.Name); h != nil {
			forward = h.ForwardLogin
		}
	}
	if step == nil {
		step = func(progress.Event) {}
	}
	rep := progress.NewReporter(progress.SinkFunc(step), req.Name, progress.OpSetup, nil)
	res, err := addHost(ctx, b.env, hostAddRequest{Name: req.Name, Target: strings.TrimSpace(req.Target), SSHArgs: req.SSHArgs,
		Forward: func(hostAddResult) bool { return forward }}, rep)
	if err != nil {
		return ui.Machine{}, err
	}
	return remoteMachineOf(req.Name, b.selfName(), res.OS, res.Arch, res.Manifest, res.ClaudeLogin, res.Forward, b.selfCanForward(ctx)), nil
}

func (b *uiBackend) RemoveHost(name string) ([]string, error) {
	return config.RemoveHost(config.MeshFile(b.env.dir()), b.env.UserHome, name)
}

func (b *uiBackend) SSHTargets() []ui.SSHTarget {
	out := []ui.SSHTarget{}
	for _, n := range sshNames(filepath.Join(b.env.UserHome, ".ssh")) {
		out = append(out, ui.SSHTarget{Alias: n})
	}
	if m, err := config.LoadMesh(config.MeshFile(b.env.dir()), b.env.UserHome); err == nil {
		for i := range out {
			for _, h := range m.Hosts {
				if t := strings.TrimPrefix(h.URL, "ssh://"); t == out[i].Alias || strings.HasSuffix(t, "@"+out[i].Alias) {
					out[i].Host = h.Name
				}
			}
		}
	}
	return out
}
