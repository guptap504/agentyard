package smolvm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Denial is one thing a VM's egress policy refused, as smolvm notes it: a
// name that wasn't resolved, or a connection. That's all smolvm says: what
// a request it let through asked for, and how it was answered, it doesn't
// record.
type Denial struct {
	At        time.Time `json:"timestamp"`
	Operation string    `json:"operation"` // resolve, connect (TCP) or sendto (UDP)
	Dest      string    `json:"dest"`      // a host name, or address:port
}

// Denials are the last things name's egress policy refused.
func (c *CLI) Denials(ctx context.Context, name string) ([]Denial, error) {
	out, err := c.run(ctx, 2, []string{"machine", "egress-events", "--name", name, "--json"}, nil)
	if err != nil {
		return nil, err
	}
	var ds []Denial
	if err := json.Unmarshal(out, &ds); err != nil {
		return nil, fmt.Errorf("smolvm machine egress-events %s: %w", name, err)
	}
	return ds, nil
}

// denialsEvery is how often a running VM's denials are read.
const denialsEvery = 30 * time.Second

// watchDenials logs what vm's egress policy refuses until done: each
// destination once, so why a harness complained can be read there and a
// guest can't fill the log.
func (p *Ports) watchDenials(ctx context.Context, vm string, done <-chan struct{}) {
	if p.Log == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// What an earlier run of the daemon logged isn't news; timestamps have
	// whole seconds.
	since := time.Now().Truncate(time.Second)
	seen := map[string]bool{}
	const most = 100 // destinations a VM's log names
	for ended := false; !ended && len(seen) < most; {
		select {
		case <-ctx.Done():
			return
		case <-done:
			ended = true // what came since the last look
		case <-time.After(denialsEvery):
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		ds, err := p.CLI.Denials(cctx, vm)
		cancel()
		if err != nil {
			continue // stopped or deleted meanwhile, or an older smolvm
		}
		for _, d := range ds {
			key := d.Operation + " " + d.Dest
			if d.At.Before(since) || seen[key] || len(seen) >= most {
				continue
			}
			seen[key] = true
			p.Log.Info("egress refused: not on the agent's allowlist", "vm", vm, "operation", oneWord(d.Operation), "host", oneWord(d.Dest))
		}
	}
}

// oneWord keeps a guest's text (a name it looked up) to one short word.
func oneWord(s string) string {
	s = strings.Map(func(r rune) rune {
		if r <= ' ' || r > '~' {
			return '?'
		}
		return r
	}, s)
	return s[:min(len(s), 255)]
}
