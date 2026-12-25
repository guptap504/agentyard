package cli

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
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
		if h.RemoteSpaceID() != "" {
			uh.Space = h.Home
		}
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
	res, err := addHost(ctx, b.env, hostAddRequest{Name: req.Name, Target: strings.TrimSpace(req.Target), SSHArgs: req.SSHArgs, Space: req.Space,
		Forward: func(hostAddResult) bool { return forward }}, stepsTo(req.Name, step))
	if err != nil {
		return ui.Machine{}, err
	}
	var space *control.SpaceInfo
	if res.Space != "" {
		space = &control.SpaceInfo{ID: res.Space, Others: res.Others, Owner: res.Owner}
	}
	return remoteMachineOf(req.Name, b.selfName(), res.OS, res.Arch, res.Manifest, res.ClaudeLogin, res.Forward, b.selfCanForward(ctx), space), nil
}

func stepsTo(name string, step func(progress.Event)) *progress.Reporter {
	if step == nil {
		step = func(progress.Event) {}
	}
	return progress.NewReporter(progress.SinkFunc(step), name, progress.OpSetup, nil)
}

func (b *uiBackend) RemoveHost(ctx context.Context, name string, here bool, step func(progress.Event)) ([]string, error) {
	refs, err := b.env.removeHost(ctx, name, removeOptions{Here: here}, stepsTo(name, step))
	if err == nil && b.removed != nil {
		b.removed(name)
	}
	return refs, err
}

func (b *uiBackend) HostRemoval(ctx context.Context, name string) (ui.HostRemoval, error) {
	r, err := b.env.aboutRemoval(ctx, name)
	if err != nil {
		return ui.HostRemoval{}, err
	}
	a := r.About
	out := ui.HostRemoval{Space: r.Space, Unreachable: r.Unreachable, Command: r.Command, Gone: r.Gone, Shared: cleanNames(a.Others), Logins: a.Logins, Bytes: a.Bytes, Inside: a.Inside}
	for _, g := range a.Agents {
		out.Agents = append(out.Agents, ui.RemovedAgent{Name: g.Name, Path: g.Path, Running: g.Running})
	}
	for _, x := range a.Sandboxes {
		out.Sandboxes = append(out.Sandboxes, ui.RemovedSandbox{Agent: x.Agent, Name: x.Name, Kind: x.Kind, Bytes: x.Bytes})
	}
	return out, nil
}

// cleanNames are computers' names another machine told, fit to show.
func cleanNames(in []string) (out []string) {
	for _, n := range in {
		out = append(out, config.CleanName(n))
	}
	return out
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
