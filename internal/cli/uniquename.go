package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/spec"
)

// nameElsewhere refuses name for a new agent of this home when another
// agentyard home on this machine has an agent of that name: their
// sandboxes would both be <name>-agent. Other homes are the ones listed in
// ~/.agentyard/homes, and any whose VM of that name smolvm has. It also
// lists this home, so the others can check against it.
func (env Env) nameElsewhere(name string) error {
	dir := env.dir()
	_ = config.RegisterHome(env.UserHome, dir)
	vm := name + "-agent"
	var extra []string
	foreign := ""
	if env.Smolvm != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		ms, _ := env.Smolvm.Machines(ctx)
		cancel()
		for _, m := range ms {
			if m.Name != vm {
				continue
			}
			h := m.Labels[spec.LabelHome]
			if h == spec.HomeID(dir) {
				continue
			}
			for _, f := range m.Folders {
				if f.Guest == "/state" {
					// <home>/state/<name>
					if home := filepath.Dir(filepath.Dir(f.Host)); home != dir {
						extra = append(extra, home)
						foreign = home
					}
				}
			}
			if foreign == "" && h != "" {
				foreign = "the one with agentyard.home=" + h
			}
		}
	}
	home := config.AgentElsewhere(env.UserHome, dir, name, extra...)
	if home == "" {
		home = foreign
	}
	if home == "" {
		return nil
	}
	if !strings.HasPrefix(home, "the one") {
		home = config.AbbrevPath(home, env.UserHome)
	}
	return fmt.Errorf("%s is already an agent's name in another agentyard home on this machine (%s), and an agent's name must be unique on its machine: both would run in a sandbox named %s. Give this one another name (--name), or remove that one there first", name, home, vm)
}

// sharedNames warns about agents of this home whose name another home on
// this machine also has (two homes made before names had to be unique on
// a machine, or a hand-edited mesh.yaml). They aren't stopped: whichever
// starts second is refused, since its sandbox's name is taken.
func (env Env) sharedNames(m *config.Mesh) []string {
	var out []string
	var names []string
	for _, p := range m.Projects {
		if p.Host == "" {
			names = append(names, p.Name)
		}
	}
	for _, o := range m.Orchestrators {
		names = append(names, o.Name)
	}
	for _, n := range names {
		if h := config.AgentElsewhere(env.UserHome, env.dir(), n); h != "" {
			out = append(out, fmt.Sprintf("%s is also an agent's name in %s on this machine: both run in a sandbox named %s-agent, so only one of them can run at a time. Rename one of them (remove it and add it again with another name)", n, config.AbbrevPath(h, env.UserHome), n))
		}
	}
	return out
}
