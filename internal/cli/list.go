package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

const listSynopsis = "list [--format table|tsv|json] [--json] [-q] [--state S,…] [--host H] [--kind project|scratch|orchestrator|worker] [--watch]"

// runList is `agentyard list` (PLAN.md §8.1).
func runList(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("list", listSynopsis, env)
	format := fs.String("format", "", "table (default on a terminal), tsv (default in a pipe) or json")
	asJSON := fs.Bool("json", false, "JSON Lines: one agent object per line (same as --format json)")
	quiet := fs.Bool("q", false, "print addresses only, one per line")
	states := fs.String("state", "", "only agents in these states, comma-separated")
	host := fs.String("host", "", "only agents on this host (local, or a host name)")
	kind := fs.String("kind", "", "only project, scratch, orchestrator or worker agents")
	watch := fs.Bool("watch", false, "with --json: keep printing a line per agent each time its state changes (needs the daemon)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("list takes no arguments (got %q); filter with --state, --host or --kind", pos[0])
	}

	switch {
	case *asJSON && *format != "" && *format != "json":
		return usagef("--json conflicts with --format %s", *format)
	case *asJSON:
		*format = "json"
	case *format == "":
		*format = "tsv"
		if env.IsTTY {
			*format = "table"
		}
	case *format != "table" && *format != "tsv" && *format != "json":
		return usagef("--format %q: use table, tsv or json", *format)
	}
	if *watch && *format != "json" {
		return usagef("--watch prints JSON Lines: add --json")
	}

	var filter registry.Filter
	if *states != "" {
		for s := range strings.SplitSeq(*states, ",") {
			st, err := state.Parse(s)
			if err != nil {
				return usagef("--state: %v", err)
			}
			filter.States = append(filter.States, st)
		}
	}
	filter.Host = *host
	switch spec.Kind(*kind) {
	case "", spec.KindProject, spec.KindOrchestrator, spec.KindScratch, spec.KindWorker:
		filter.Kind = spec.Kind(*kind)
	default:
		return usagef("--kind %q: use project, scratch, orchestrator or worker", *kind)
	}

	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	specs, err := spec.ResolveAll(m)
	if err != nil {
		return err
	}
	for _, s := range specs {
		env.warn(s.Warnings)
	}

	// The registry is config: with no daemon every agent is listed, with
	// the state smolvm's machines imply (§8.1).
	src, err := env.Dial(ctx, env.dir())
	var live map[string]registry.Live
	switch {
	case errors.Is(err, registry.ErrNoDaemon):
		if *watch {
			return fmt.Errorf("list --watch needs the agentyard daemon, which isn't running (agentyard up starts it)")
		}
		live = env.offlineLive(ctx, specs)
	case err != nil:
		return err
	default:
		if live, err = src.Live(ctx); err != nil {
			return err
		}
	}
	peers := map[string][]string{}
	for _, s := range specs {
		peers[s.Address()] = s.Peers
	}
	all := registry.Build(specs, live, env.UserHome)
	cards := filter.Apply(all)
	if len(cards) == 0 && env.IsTTY && !*watch {
		if len(all) == 0 {
			fmt.Fprintln(env.Stderr, "no agents yet: agentyard add <path>")
		} else {
			fmt.Fprintf(env.Stderr, "no agents match (%d in the mesh; agentyard list shows them all)\n", len(all))
		}
	}

	if *watch {
		w, ok := src.(registry.Watcher)
		if !ok {
			return fmt.Errorf("list --watch: this daemon can't stream changes")
		}
		enc := jsonLines(env.Stdout)
		for _, c := range cards {
			if err := enc.Encode(listCard{c, peersOf(peers, c.Address)}); err != nil {
				return err
			}
		}
		return w.Watch(ctx, cards, func(c registry.Card) error {
			if !filter.Match(c) {
				return nil
			}
			return enc.Encode(listCard{c, peersOf(peers, c.Address)})
		})
	}
	switch {
	case *quiet:
		for _, c := range cards {
			fmt.Fprintln(env.Stdout, c.Address)
		}
		return nil
	case *format == "json":
		enc := jsonLines(env.Stdout)
		for _, c := range cards {
			if err := enc.Encode(listCard{c, peersOf(peers, c.Address)}); err != nil {
				return err
			}
		}
		return nil
	case *format == "tsv":
		return writeTSV(env.Stdout, cards, peers)
	case len(cards) == 0:
		return nil // the hint above says why; a bare header says nothing
	default:
		if err := writeTable(env.Stdout, cards, peers, useColor(env), env.Width); err != nil {
			return err
		}
		for _, c := range cards {
			if c.StartError != "" {
				reason := state.ReasonNone
				if c.StateReason != nil {
					reason = state.Reason(*c.StateReason)
				}
				fmt.Fprintln(env.Stderr, whyDown(c.Address, c.State, reason, c.StartError))
			}
		}
		return nil
	}
}

// listCard is a card as `list --json` prints it: the registry's card plus
// the agents it may message (fields are only ever added, §8.1).
type listCard struct {
	registry.Card
	Peers []string `json:"peers"`
}

func peersOf(peers map[string][]string, addr string) []string {
	if p := peers[addr]; p != nil {
		return p
	}
	return []string{}
}

// reasonDaemonDown: no daemon runs, but the agent's VM does, so its
// harness may be up; nothing knows its state until the daemon returns.
const reasonDaemonDown = state.Reason("daemon_down")

// RexLabels asks a Rex server for its sessions' labels: with no daemon they
// tell which agents without a VM run.
var RexLabels func(ctx context.Context, addr string) ([]string, error)

// offlineLive is live state without a daemon, from one `smolvm machine
// ls`: a local agent with no VM, or a stopped one, is stopped; one whose VM
// runs, or that has no VM of its own and has a session in Rex, is unknown
// (daemon_down). Without smolvm, every agent is unknown.
func (env Env) offlineLive(ctx context.Context, specs []*spec.Spec) map[string]registry.Live {
	out := map[string]registry.Live{}
	for _, s := range specs {
		if !s.Local() { // only a daemon links to its machine
			out[s.Address()] = registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown}
		}
	}
	if env.Machines == nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ms, err := env.Machines(ctx)
	if err != nil {
		return out
	}
	byAgent, byName := map[string]driver.Machine{}, map[string]driver.Machine{}
	for _, m := range ms {
		if m.Labels[spec.LabelRole] == spec.RoleWorker {
			continue // an ephemeral worker's VM: its project's agent has none (offline, workers aren't listed)
		}
		if a := m.Labels[spec.LabelAgent]; a != "" {
			byAgent[a] = m
		}
		byName[m.Name] = m
	}
	// Agents without a VM are processes of agentyard's own Rex server's,
	// which only `agentyard down` ends.
	rexUp := false
	if conn, err := dialSocket(ctx, strings.TrimPrefix(env.rexAddr(), "unix://")); err == nil {
		conn.Close()
		rexUp = true
	}
	inRex := func(s *spec.Spec) bool { return rexUp }
	if rexUp && RexLabels != nil {
		if labels, err := RexLabels(ctx, env.rexAddr()); err == nil {
			inRex = func(s *spec.Spec) bool { return slices.Contains(labels, s.RexSession()) }
		} // else any of them may run
	}
	noVM := func(s *spec.Spec) bool {
		if s.Isolation != "" {
			return s.Isolation != spec.IsolationVM
		}
		m, ok := setup.Load(env.dir())
		return ok && m.Sandbox != setup.SandboxSmolvm
	}
	for _, s := range specs {
		if !s.Local() {
			continue
		}
		m, ok := byAgent[s.Name]
		if !ok {
			m, ok = byName[s.VMName()]
		}
		if ok && m.Running || !ok && noVM(s) && inRex(s) {
			out[s.Address()] = registry.Live{State: state.Unknown, StateReason: reasonDaemonDown}
		} else {
			out[s.Address()] = registry.Live{State: state.Stopped}
		}
	}
	return out
}

func jsonLines(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w) // Encode ends each object with a newline
	enc.SetEscapeHTML(false)
	return enc
}

var listHeader = []string{"ADDRESS", "KIND", "STATE", "HOST", "HARNESS", "INBOX", "PATH", "DESCRIPTION", "PEERS"}

// descCol is the column cut to fit the terminal.
const descCol = 7

// row is a card's columns, in the fixed §8.1 order. New columns are only
// ever appended: PEERS (who it may message, comma-separated) is the 9th.
func row(c registry.Card, peers []string) []string {
	inbox := "-"
	if c.Inbox != nil {
		inbox = strconv.Itoa(c.Inbox.Total())
	}
	p := "-"
	if len(peers) > 0 {
		p = strings.Join(peers, ",")
	}
	return []string{c.Address, string(c.Kind), string(c.State), c.HostName(), c.Harness, inbox, deref(c.Path), deref(c.Description), p}
}

func deref(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// writeTSV: same columns, tab-separated, no header, no colour. Tabs and
// newlines inside fields become spaces.
func writeTSV(w io.Writer, cards []registry.Card, peers map[string][]string) error {
	clean := strings.NewReplacer("\t", " ", "\r\n", " ", "\n", " ", "\r", " ")
	for _, c := range cards {
		fields := row(c, peers[c.Address])
		for i, f := range fields {
			fields[i] = clean.Replace(f)
		}
		if _, err := fmt.Fprintln(w, strings.Join(fields, "\t")); err != nil {
			return err
		}
	}
	return nil
}

// writeTable: aligned columns with a header. The description is cut to fit
// the terminal when its width is known. Colour marks the state.
func writeTable(w io.Writer, cards []registry.Card, peers map[string][]string, color bool, width int) error {
	rows := [][]string{listHeader}
	for _, c := range cards {
		fields := row(c, peers[c.Address])
		for i, f := range fields {
			fields[i] = strings.Join(strings.Fields(f), " ")
		}
		rows = append(rows, fields)
	}
	last := len(listHeader) - 1
	widths := make([]int, len(listHeader))
	for _, r := range rows {
		for i, f := range r {
			widths[i] = max(widths[i], utf8.RuneCountInString(f))
		}
	}
	if width > 0 {
		used := 0
		for i, wd := range widths {
			if i != descCol {
				used += wd + 2
			}
		}
		room := max(width-used, len("DESCRIPTION"))
		for _, r := range rows {
			r[descCol] = truncate(r[descCol], room)
		}
		widths[descCol] = 0
		for _, r := range rows {
			widths[descCol] = max(widths[descCol], utf8.RuneCountInString(r[descCol]))
		}
	}
	var b strings.Builder
	for n, r := range rows {
		for i, f := range r {
			cell := f
			if i < last {
				cell += strings.Repeat(" ", widths[i]-utf8.RuneCountInString(f)+2)
			}
			if color && n > 0 && i == 2 {
				cell = colorState(state.State(f), cell)
			}
			b.WriteString(cell)
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func useColor(env Env) bool {
	return env.IsTTY && env.Getenv("NO_COLOR") == "" && env.Getenv("TERM") != "dumb"
}

var stateColors = map[state.State]string{
	state.Idle:     "32",   // green
	state.Waiting:  "36",   // cyan
	state.Working:  "33",   // yellow
	state.Blocked:  "1;31", // bold red: needs you
	state.Error:    "31",   // red
	state.Starting: "34",   // blue
	state.Building: "34",
	state.Stopped:  "2", // faint
	state.Unknown:  "90",
}

// colorState wraps the padded cell; the padding stays inside so alignment
// is unaffected by the escape codes.
func colorState(s state.State, cell string) string {
	code, ok := stateColors[s]
	if !ok {
		return cell
	}
	trimmed := strings.TrimRight(cell, " ")
	return "\x1b[" + code + "m" + trimmed + "\x1b[0m" + cell[len(trimmed):]
}
