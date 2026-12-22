package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/guptap504/agentyard/internal/control"
)

// writeLinks is status's links to other hosts (hosts: in mesh.yaml).
func writeLinks(w io.Writer, links []control.LinkInfo, now time.Time) {
	if len(links) == 0 {
		return
	}
	self := links[0].Self
	fmt.Fprintf(w, "\nLinks (this host is %q to them):\n", self)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  HOST\tLINK\tSINCE\tRTT\tOUTBOX\tVIA\tNOTE")
	for _, l := range links {
		up := "down"
		if l.Up {
			up = "up"
		}
		since := "-"
		if !l.Since.IsZero() {
			since = now.Sub(l.Since).Round(time.Second).String()
		}
		rtt := "-"
		if l.Up && l.RTTMs > 0 {
			rtt = fmt.Sprintf("%.1fms", l.RTTMs)
		}
		via := or(l.Direction, "-")
		if !l.Up {
			via = "-"
		}
		var note []string
		switch {
		case !l.Up && l.LastError != "":
			note = append(note, l.LastError)
		case !l.Up && !l.Dials:
			note = append(note, "waits for "+l.Host+" to dial in (no url: under hosts:)")
		case !l.Up:
			note = append(note, "connecting")
		}
		if l.Outbox > 0 && !l.Oldest.IsZero() {
			note = append(note, fmt.Sprintf("oldest queued %s ago", now.Sub(l.Oldest).Round(time.Second)))
		}
		if !l.Up && l.Dials {
			note = append(note, "retrying")
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%d\t%s\t%s\n", l.Host, up, since, rtt, l.Outbox, via, or(strings.Join(note, "; "), "-"))
	}
	tw.Flush()
}

// remoteRexHint says how to see a session another host's daemon opened on
// its own Rex server: Rex reaches it over ssh. agentyard never adds the
// remoteRexHint says where another host's agent's session is, and how to
// see it from here.
func remoteRexHint(agent string, res control.OpenResult) string {
	return fmt.Sprintf("%s runs on host %s: its daemon opened session %s there, on that machine's own Rex server. In this terminal: agentyard attach %s", agent, res.RemoteHost, res.Session, agent)
}
