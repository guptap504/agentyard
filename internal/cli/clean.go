package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/setup"
)

// cleanInputs is what a clean plan looks at, for this home and mesh.
func (env Env) cleanInputs(m *config.Mesh, seeds bool) clean.Inputs {
	in := clean.Inputs{Home: env.dir(), UserHome: env.UserHome, Mesh: m, VMs: env.Smolvm, Cache: env.SmolvmCache, Size: env.Size, Seeds: seeds,
		RexAddr: env.rexAddr(), Alive: rexhome.Alive}
	if m, ok := setup.Load(env.dir()); ok && m.Smolvm == nil {
		in.VMs, in.NoSmolvm = nil, true
	}
	if clean.UsesContainers(env.dir()) {
		if c, err := env.containerCLI(context.Background()); err == nil {
			in.Containers = append(in.Containers, c.ForClean())
		}
	}
	if clean.UsesGVisor(env.dir()) {
		if g := env.gvisorCLI(); g != nil {
			in.Containers = append(in.Containers, g.ForClean())
		}
	}
	return in
}

// diskCheck is the free-space preflight for builds this process runs (nil
// without Env.Free).
func (env Env) diskCheck(m *config.Mesh) *disk.Check {
	if env.Free == nil {
		return nil
	}
	in := env.cleanInputs(m, false)
	return &disk.Check{
		Paths: []string{env.dir(), env.SmolvmCache},
		Free:  env.Free,
		Reclaim: func(ctx context.Context) disk.Reclaim {
			p, err := clean.Make(ctx, in)
			if err != nil {
				return disk.Reclaim{}
			}
			return p.Reclaim()
		},
	}
}

// cleanOutput is `clean --json`: the plan, and with --yes what was done.
type cleanOutput struct {
	DryRun bool `json:"dry_run"`
	*clean.Plan
	Result *clean.Result `json:"result,omitempty"`
	Free   *int64        `json:"free_bytes,omitempty"` // after, with --yes
}

// runClean is `agentyard clean [--yes] [--seeds] [--json]`: what agentyard
// left on disk that nothing uses any more. Without --yes it only lists.
func runClean(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("clean", "clean [--yes] [--seeds] [--json]", env)
	yes := fs.Bool("yes", false, "remove what it lists (without it, nothing is removed)")
	seeds := fs.Bool("seeds", false, "also remove smolvm's storage seeds of templates nothing uses (macOS)")
	asJSON := fs.Bool("json", false, "print one JSON object")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("clean takes no arguments")
	}
	m, err := env.loadMesh()
	if err != nil {
		return fmt.Errorf("%w\n(clean needs a valid mesh.yaml to tell what's still used)", err)
	}
	p, err := clean.Make(ctx, env.cleanInputs(m, *seeds))
	if err != nil {
		return err
	}
	out := cleanOutput{DryRun: !*yes, Plan: p}
	if *yes {
		r := p.Do(ctx)
		out.Result = &r
		if env.Free != nil {
			if free, err := env.Free(env.dir()); err == nil {
				out.Free = &free
			}
		}
	}
	if *asJSON {
		if err := json.NewEncoder(env.Stdout).Encode(out); err != nil {
			return err
		}
	} else {
		writeClean(env.Stdout, env, out)
	}
	if out.Result != nil && len(out.Result.Failed) > 0 {
		return fmt.Errorf("%d of %d couldn't be removed (see above)", len(out.Result.Failed), len(p.Remove))
	}
	return nil
}

func writeClean(w io.Writer, env Env, out cleanOutput) {
	p := out.Plan
	section := func(title string, items []disk.Item) {
		var shown []disk.Item
		for _, it := range items {
			if it.Kind != clean.KindSeed || title == "" {
				shown = append(shown, it)
			}
		}
		if len(shown) == 0 {
			return
		}
		fmt.Fprintln(w, title)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, it := range shown {
			size := disk.Human(it.Bytes)
			if it.Bytes == 0 && (it.Kind == clean.KindVM || it.Kind == clean.KindBuildVM) && env.SmolvmCache == "" {
				size = "?"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", kindWord(it.Kind), it.Name, size, it.Why)
		}
		tw.Flush()
		fmt.Fprintln(w)
	}
	switch {
	case out.Result != nil:
		r := out.Result
		for _, it := range r.Removed {
			fmt.Fprintf(w, "removed %s %s (%s)\n", kindWord(it.Kind), it.Name, disk.Human(it.Bytes))
		}
		for _, f := range r.Failed {
			fmt.Fprintf(w, "couldn't remove %s %s: %s\n", kindWord(f.Kind), f.Name, f.Error)
		}
		if len(r.Removed)+len(r.Failed) == 0 {
			fmt.Fprintln(w, "nothing to remove")
		}
		if len(r.Removed) > 0 {
			line := "freed " + disk.Human(r.Freed)
			if out.Free != nil {
				line += "; " + disk.Human(*out.Free) + " free now"
			}
			fmt.Fprintln(w, line)
		}
		fmt.Fprintln(w)
	case len(p.Remove) == 0:
		fmt.Fprintln(w, "Nothing to remove.")
		fmt.Fprintln(w)
	default:
		section(fmt.Sprintf("Would remove (%s):", disk.Human(p.Total)), p.Remove)
	}
	section("Kept (in use):", p.Kept)
	section("Not ours, left alone:", p.NotOurs)
	if s := p.Seeds; s != nil {
		fmt.Fprintf(w, "smolvm's storage seeds: %s in %s\n", disk.Human(s.Bytes), config.AbbrevPath(s.Dir, env.UserHome))
		var parts []string
		if s.Unused > 0 {
			if hasSeeds(p.Remove) {
				parts = append(parts, disk.Human(s.Unused)+" of templates nothing uses (listed above)")
			} else {
				parts = append(parts, disk.Human(s.Unused)+" of templates nothing uses: agentyard clean --seeds removes them too")
			}
		}
		if s.InUse > 0 {
			parts = append(parts, disk.Human(s.InUse)+" of templates in use")
		}
		if s.Other > 0 {
			parts = append(parts, disk.Human(s.Other)+" not tied to this home's templates (left alone)")
		}
		for _, x := range parts {
			fmt.Fprintln(w, "  "+x)
		}
		fmt.Fprintf(w, "  smolvm's budget for them: %s\n", s.Budget)
		fmt.Fprintln(w)
	}
	for _, n := range p.Notes {
		fmt.Fprintln(w, "note: "+n)
	}
	if len(p.Notes) > 0 {
		fmt.Fprintln(w)
	}
	if out.DryRun && len(p.Remove) > 0 {
		fmt.Fprintf(w, "Nothing was removed. Run agentyard clean --yes to remove the %s above.\n", disk.Human(p.Total))
	}
}

func hasSeeds(items []disk.Item) bool {
	for _, it := range items {
		if it.Kind == clean.KindSeed {
			return true
		}
	}
	return false
}

func kindWord(kind string) string {
	switch kind {
	case clean.KindVM:
		return "VM"
	case clean.KindBuildVM:
		return "build VM"
	case clean.KindBuild:
		return "build dir"
	case clean.KindState:
		return "state dir"
	case clean.KindRexState:
		return "Rex state"
	case clean.KindFill:
		return "layer fill dir"
	case clean.KindContainer:
		return "dev container"
	case clean.KindImage:
		return "template image"
	case clean.KindShared:
		return "smolvm cache"
	case clean.KindSandbox:
		return "gVisor sandbox"
	case clean.KindRootfs:
		return "template rootfs"
	case clean.KindSecret:
		return "API key copy"
	}
	return kind
}
