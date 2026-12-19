package cli

import (
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
)

// runPeer is `agentyard peer <a> <b> [--one-way]` (add) and `agentyard
// unpeer <a> <b> [--one-way]`: who may message whom, in mesh.yaml's
// peers: section (PLAN.md §8). Both ways by default.
func runPeer(args []string, env Env, add bool) error {
	cmd := "peer"
	if !add {
		cmd = "unpeer"
	}
	fs := newFlagSet(cmd, cmd+" <a> <b> [--one-way]", env)
	oneWay := fs.Bool("one-way", false, "only a → b (a may message b; b may not message a)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 {
		return usagef("usage: agentyard %s <a> <b> [--one-way], e.g. agentyard %s frontend backend", cmd, cmd)
	}
	path := config.MeshFile(env.dir())
	edit := config.Peer
	if !add {
		edit = config.Unpeer
	}
	changes, err := edit(path, env.UserHome, pos[0], pos[1], *oneWay)
	if err != nil {
		return err
	}
	var did []string
	for _, c := range changes {
		if c.Changed {
			did = append(did, c.String())
		}
	}
	file := config.AbbrevPath(path, env.UserHome)
	verb, state := "may now message", "already allowed"
	if !add {
		verb, state = "may no longer message", "already not allowed"
	}
	paint := painter(env)
	for _, c := range changes {
		mark := paint("\x1b[32m", "✓")
		if !add {
			mark = paint("\x1b[33m", "✗")
		}
		if !c.Changed {
			mark = paint("\x1b[2m", "·")
			fmt.Fprintf(env.Stdout, "%s %s → %s: %s\n", mark, c.From, c.To, state)
			continue
		}
		fmt.Fprintf(env.Stdout, "%s %s %s %s\n", mark, c.From, verb, c.To)
	}
	if len(did) == 0 {
		fmt.Fprintf(env.Stdout, "nothing to change in %s\n", file)
		return nil
	}
	fmt.Fprintf(env.Stdout, "updated peers in %s (%s); agentyard list shows them\n", file, strings.Join(did, ", "))
	return nil
}
