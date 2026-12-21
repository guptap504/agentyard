package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// porter is a daemon connection that reads agents' tab state and
// forwards their ports.
type porter interface {
	TabState(ctx context.Context, agent string) (wire.TabState, error)
	Forward(ctx context.Context, p control.ForwardParams) (wire.TabState, error)
}

func (b *uiBackend) porter(ctx context.Context) (porter, error) {
	src, err := b.src(ctx)
	if err != nil {
		return nil, err
	}
	c, ok := src.(porter)
	if !ok {
		return nil, errors.New("this daemon can't show ports: agentyard daemon restart")
	}
	return c, nil
}

func olderDaemon(err error) error {
	if err != nil && (strings.Contains(err.Error(), "unknown method "+control.MethodTabState) || strings.Contains(err.Error(), "unknown method "+control.MethodForward)) {
		return errors.New("the daemon is older than this app and has no ports: restart it (agentyard daemon restart; agents keep running)")
	}
	return err
}

func (b *uiBackend) TabState(ctx context.Context, agent string) (wire.TabState, error) {
	c, err := b.porter(ctx)
	if err != nil {
		return wire.TabState{}, err
	}
	st, err := c.TabState(ctx, agent)
	return st, olderDaemon(err)
}

func (b *uiBackend) Forward(ctx context.Context, agent string, port int, open bool) (wire.TabState, error) {
	c, err := b.porter(ctx)
	if err != nil {
		return wire.TabState{}, err
	}
	st, err := c.Forward(ctx, control.ForwardParams{Agent: agent, Port: port, Open: open})
	return st, olderDaemon(err)
}

// SetForwardPorts writes defaults.forward_ports; the daemon reads
// mesh.yaml again before its next call.
func (b *uiBackend) SetForwardPorts(_ context.Context, mode string) error {
	return config.SetForwardPorts(b.meshFile(), b.env.UserHome, mode)
}

const portsSynopsis = "ports [agents…] [--format table|tsv|json] [--json]"

// portRow is one port as `ports --json` prints it (fields are only ever
// added).
type portRow struct {
	Agent string `json:"agent"`
	wire.Port
}

// runPorts is `agentyard ports`: every running agent's listening ports
// (or the named agents'), where each opens on this machine, and its
// forward. Forwards are opened and closed in the app.
func runPorts(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("ports", portsSynopsis, env)
	format := fs.String("format", "", "table (default on a terminal), tsv (default in a pipe) or json")
	asJSON := fs.Bool("json", false, "JSON Lines: one port object per line (same as --format json)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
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
	src, err := env.Dial(ctx, env.dir())
	if err != nil {
		return err
	}
	c, ok := src.(porter)
	if !ok {
		return errors.New("this daemon can't show ports: agentyard daemon restart")
	}
	agents := pos
	if len(agents) == 0 {
		live, err := src.Live(ctx)
		if err != nil {
			return err
		}
		for a, l := range live {
			if l.State != state.Stopped {
				agents = append(agents, a)
			}
		}
		slices.Sort(agents)
	}
	var rows []portRow
	for _, a := range agents {
		st, err := c.TabState(ctx, a)
		if err != nil {
			if len(pos) > 0 {
				return olderDaemon(err)
			}
			continue // gone meanwhile, or its machine isn't linked
		}
		for _, p := range st.Ports {
			rows = append(rows, portRow{Agent: a, Port: p})
		}
	}
	switch *format {
	case "json":
		enc := jsonLines(env.Stdout)
		for _, r := range rows {
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		return nil
	case "tsv":
		return writePorts(env.Stdout, rows, false)
	}
	if len(rows) == 0 {
		fmt.Fprintln(env.Stderr, "nothing listens: no running agent's programs have a port open")
		return nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	if err := writePorts(tw, rows, true); err != nil {
		return err
	}
	return tw.Flush()
}

// writePorts: agent, port, process, where it listens, its URL here and
// its forward ("-" none); a header for the table only.
func writePorts(w io.Writer, rows []portRow, header bool) error {
	clean := strings.NewReplacer("\t", " ", "\r\n", " ", "\n", " ", "\r", " ")
	if header {
		fmt.Fprintln(w, "AGENT\tPORT\tPROCESS\tLISTENS\tURL\tFORWARD")
	}
	for _, r := range rows {
		where := "host"
		if r.Sandbox {
			where = "sandbox"
			if r.Published > 0 {
				where += " (published " + strconv.Itoa(r.Published) + ")"
			}
		}
		fwd := "-"
		switch f := r.Forward; {
		case f != nil && f.Error != "":
			fwd = "failed: " + f.Error
		case f != nil && f.Local == 0:
			fwd = "starting (" + f.Via + ")"
		case f != nil:
			fwd = "localhost:" + strconv.Itoa(f.Local) + " (" + f.Via
			if f.Auto {
				fwd += ", auto"
			}
			fwd += ")"
		case r.Reach == "forward":
			fwd = "not forwarded"
		}
		fields := []string{r.Agent, strconv.Itoa(r.Port.Port), orDash(r.Process), where, orDash(r.URL), fwd}
		for i, f := range fields {
			fields[i] = clean.Replace(f)
		}
		if _, err := fmt.Fprintln(w, strings.Join(fields, "\t")); err != nil {
			return err
		}
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
