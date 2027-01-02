package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/sys"
)

// The agents of a machine show on every computer that dials the folder they
// are in, whichever of them made one. Each lists them in its own mesh.yaml,
// and has it follow what the machine says it has: a new one is added, one
// that's gone there is taken off.
//
// config.ListedFile remembers, per machine, what it said before. So an agent
// that was taken off this computer's list (agentyard remove --here, or by
// hand) isn't new, and stays off; and an entry somebody wrote for an agent
// that the machine never had isn't touched.

// hostAgents is what a machine said last. all: these are all it has; else
// (an agentyard before 0.9.2) only those it shares, and that one is missing
// says nothing.
type hostAgents struct {
	names []string
	all   bool
}

// PeerAgents: host, which this one dials, has these agents.
func (l *linkLocal) PeerAgents(host string, names []string, all bool) {
	l.d.saidAgents.Store(host, hostAgents{names, all})
	go func() { // it writes a file, and the link goes on
		l.d.followAgents(host)
		l.d.tellAgents()
	}()
}

// followAgents has mesh.yaml list the agents of host as host said last.
func (d *Daemon) followAgents(host string) {
	d.listing.Lock()
	defer d.listing.Unlock()
	v, ok := d.saidAgents.Load(host)
	if !ok || d.ctx.Err() != nil {
		return
	}
	names, all := v.(hostAgents).names, v.(hostAgents).all
	d.ReloadConfig()
	m := d.Broker.Mesh()
	if h := m.Host(host); h == nil || !h.Dials() {
		return
	}
	file := filepath.Join(d.o.Dir, config.ListedFile)
	said := map[string][]string{}
	b, err := sys.ReadAtomic(file)
	if err == nil {
		err = json.Unmarshal(b, &said)
	}
	if err != nil && !os.IsNotExist(err) {
		d.log.Warn("what machines said of their agents can't be read, so all of them are listed again", "file", file, "error", err.Error())
		said = map[string][]string{}
	}
	before := said[host]
	now := slices.Clone(names)
	if !all {
		for _, n := range before {
			if !slices.Contains(now, n) {
				now = append(now, n)
			}
		}
	}

	mesh, changed := config.MeshFile(d.o.Dir), false
	for _, n := range names {
		at := config.Address{Name: n, Host: host}
		if slices.Contains(before, n) || m.ProjectAt(at) != nil {
			continue
		}
		if err := config.AddRemoteProject(mesh, d.o.UserHome, n, host); err != nil {
			d.log.Warn("an agent on another machine can't be listed here", "agent", at.String(), "error", err.Error())
			if m.HostNameTaken(n) == "" { // else for good
				now = slices.DeleteFunc(now, func(x string) bool { return x == n })
			}
			continue
		}
		changed = true
		d.log.Info("listed an agent that's new on another machine", "agent", at.String())
	}
	for _, n := range before {
		at := config.Address{Name: n, Host: host}
		if slices.Contains(now, n) || m.ProjectAt(at) == nil {
			continue
		}
		if _, err := config.RemoveProject(mesh, d.o.UserHome, at.String()); err != nil {
			d.log.Warn("an agent that's gone on its machine is still listed here", "agent", at.String(), "error", err.Error())
			continue
		}
		changed = true
		d.log.Info("took an agent off the list that's gone on its machine", "agent", at.String())
	}
	slices.Sort(now)
	if !slices.Equal(now, before) {
		said[host] = now
		for h := range said {
			if m.Host(h) == nil {
				delete(said, h)
			}
		}
		b, _ := json.Marshal(said)
		if err := sys.WriteAtomic(file, append(b, '\n'), 0o600); err != nil {
			d.log.Warn("what a machine said of its agents can't be kept", "file", file, "error", err.Error())
		}
	}
	if changed {
		d.ReloadConfig()
	}
}

// Agents are this machine's own, for a computer that dials it as its user.
func (l *linkLocal) Agents() []string {
	return l.d.Broker.Mesh().NamesOn("")
}
