package rex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Privacy is what the server says about macOS's privacy permissions
// (server.apple.privacy_status): the executable macOS holds responsible
// for it, whose app every program in its terminals answers to, and each
// service's status (granted, denied, not_determined, unknown).
type Privacy struct {
	Responsible string
	Services    map[string]string
}

// Privacy asks the server who macOS holds responsible for it (macOS only;
// elsewhere Rex has no answer).
func (d *Driver) Privacy(ctx context.Context) (Privacy, error) {
	var out struct {
		Responsible string `json:"responsible_path"`
		Services    []struct {
			Service string `json:"service"`
			Status  string `json:"status"`
		} `json:"services"`
	}
	if err := d.call(ctx, "server.apple.privacy_status", map[string]any{}, &out); err != nil {
		return Privacy{}, err
	}
	p := Privacy{Responsible: out.Responsible, Services: map[string]string{}}
	for _, s := range out.Services {
		p.Services[s.Service] = s.Status
	}
	return p, nil
}

// RunCheck runs argv as a program of the server, in a session of its own
// labelled label, and returns the end of what it printed once it exits.
// The session is destroyed after. It's how the daemon asks macOS a
// question as an agent would be judged: a program in the server's
// terminals answers to the same app as every agent there.
func (d *Driver) RunCheck(ctx context.Context, label string, argv []string, timeout time.Duration) ([]string, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("rex: run what? (no command)")
	}
	args := append(d.global(), append([]string{"new", label, "--window", "check", "--json", "--keep-open", "--"}, argv...)...)
	stdout, err := d.run.Run(ctx, args, nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		SessionID string `json:"session_id"`
		Windows   []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := json.Unmarshal(stdout, &out); err != nil || out.SessionID == "" || len(out.Windows) == 0 || len(out.Windows[0].BlockIDs) == 0 {
		return nil, fmt.Errorf("rex new: no session or block in %q", clip(stdout))
	}
	sid, blk := out.SessionID, out.Windows[0].BlockIDs[0]
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = d.DestroySession(ctx, sid)
	}()
	deadline := time.Now().Add(timeout)
	for {
		p, err := d.Process(ctx, sid, blk)
		if err != nil {
			return nil, err
		}
		if p.Exited {
			break
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s didn't finish within %s", argv[0], timeout)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	lines, _, err := d.Text(ctx, sid, blk, 20)
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return lines, err
}
