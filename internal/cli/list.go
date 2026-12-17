package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/spec"
	"github.com/smolmesh/smolmesh/internal/state"
)

const listSynopsis = "list [--format table|tsv|json] [--json] [-q] [--state S,…] [--host H] [--kind project|orchestrator] [--watch]"

// runList is `smolmesh list` (PLAN.md §8.1).
func runList(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("list", listSynopsis, env)
	format := fs.String("format", "", "table (default on a terminal), tsv (default in a pipe) or json")
	asJSON := fs.Bool("json", false, "JSON Lines: one agent object per line (same as --format json)")
	quiet := fs.Bool("q", false, "print addresses only, one per line")
	states := fs.String("state", "", "only agents in these states, comma-separated")
	host := fs.String("host", "", "only agents on this host (local, or a host name)")
	kind := fs.String("kind", "", "only project or orchestrator agents")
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
		for _, s := range strings.Split(*states, ",") {
			st, err := state.Parse(s)
			if err != nil {
				return usagef("--state: %v", err)
			}
			filter.States = append(filter.States, st)
		}
	}
	filter.Host = *host
	switch spec.Kind(*kind) {
	case "", spec.KindProject, spec.KindOrchestrator:
		filter.Kind = spec.Kind(*kind)
	default:
		return usagef("--kind %q: use project or orchestrator", *kind)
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
	// state unknown (§8.1).
	src, err := env.Dial(ctx, env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		if *watch {
			return fmt.Errorf("list --watch needs the smolmesh daemon, which isn't running")
		}
		src, err = registry.Offline{}, nil
	}
	if err != nil {
		return err
	}
	live, err := src.Live(ctx)
	if err != nil {
		return err
	}
	cards := filter.Apply(registry.Build(specs, live, env.UserHome))

	if *watch {
		w, ok := src.(registry.Watcher)
		if !ok {
			return fmt.Errorf("list --watch: this daemon can't stream changes")
		}
		enc := jsonLines(env.Stdout)
		for _, c := range cards {
			if err := enc.Encode(c); err != nil {
				return err
			}
		}
		return w.Watch(ctx, cards, func(c registry.Card) error {
			if !filter.Match(c) {
				return nil
			}
			return enc.Encode(c)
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
			if err := enc.Encode(c); err != nil {
				return err
			}
		}
		return nil
	case *format == "tsv":
		return writeTSV(env.Stdout, cards)
	default:
		return writeTable(env.Stdout, cards, useColor(env), env.Width)
	}
}

func jsonLines(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w) // Encode ends each object with a newline
	enc.SetEscapeHTML(false)
	return enc
}

var listHeader = []string{"ADDRESS", "KIND", "STATE", "HOST", "HARNESS", "INBOX", "PATH", "DESCRIPTION"}

// row is a card's columns, in the fixed §8.1 order. New columns are only
// ever appended.
func row(c registry.Card) []string {
	inbox := "-"
	if c.Inbox != nil {
		inbox = strconv.Itoa(c.Inbox.Total())
	}
	return []string{c.Address, string(c.Kind), string(c.State), c.HostName(), c.Harness, inbox, deref(c.Path), deref(c.Description)}
}

func deref(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// writeTSV: same columns, tab-separated, no header, no colour. Tabs and
// newlines inside fields become spaces.
func writeTSV(w io.Writer, cards []registry.Card) error {
	clean := strings.NewReplacer("\t", " ", "\r\n", " ", "\n", " ", "\r", " ")
	for _, c := range cards {
		fields := row(c)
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
func writeTable(w io.Writer, cards []registry.Card, color bool, width int) error {
	rows := [][]string{listHeader}
	for _, c := range cards {
		fields := row(c)
		for i, f := range fields {
			fields[i] = strings.Join(strings.Fields(f), " ")
		}
		rows = append(rows, fields)
	}
	last := len(listHeader) - 1
	widths := make([]int, len(listHeader))
	for _, r := range rows {
		for i, f := range r[:last] {
			widths[i] = max(widths[i], utf8.RuneCountInString(f))
		}
	}
	if width > 0 {
		used := 0
		for _, wd := range widths[:last] {
			used += wd + 2
		}
		room := max(width-used, len("DESCRIPTION"))
		for _, r := range rows {
			r[last] = truncate(r[last], room)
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
