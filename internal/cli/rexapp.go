package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/proc"
)

// RexApp is what `agentyard open` needs from Rex to show a session in
// Rex.app. The real one runs the rex CLI; tests use a fake.
type RexApp interface {
	// AppClients lists the app clients (Rex.app) connected to the server
	// ("" = the default server), local ones first. It never starts a
	// server.
	AppClients(ctx context.Context, server string) ([]RexClient, error)
	// Select asks the app client to show the session, and in it the
	// window if one is given (`rex -C <client> do session.select
	// session_id=<id> [window_id=<id>]`).
	Select(ctx context.Context, server, client, sessionID, windowID string) error
	// Launch starts Rex.app (macOS `open -a Rex`). It returns once the app
	// is starting, not once it has connected.
	Launch(ctx context.Context) error
}

// RexClient is one connected Rex client.
type RexClient struct {
	ID    string // client:…
	Label string // the name a person gave it, if any
	Name  string // e.g. "Rex"
	Local bool   // connected over the server's unix socket (this Mac)
}

// RexCLI is the real RexApp: it shells out to rex.
type RexCLI struct {
	Bin string // default "rex"
	// Run replaces the process runner in tests.
	Run func(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error)
}

func (r RexCLI) run(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	if r.Run != nil {
		return r.Run(ctx, name, args...)
	}
	cmd := proc.CommandContext(ctx, name, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return out.Bytes(), errOut.Bytes(), err
}

func (r RexCLI) rex(ctx context.Context, server string, args ...string) ([]byte, error) {
	bin := r.Bin
	if bin == "" {
		bin = "rex"
	}
	full := []string{}
	if server != "" {
		full = append(full, "-S", server)
	}
	full = append(full, "--autostart=false", "--timeout", "8s")
	out, errOut, err := r.run(ctx, bin, append(full, args...)...)
	if err != nil {
		msg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(errOut)), "Error: "))
		if msg == "" {
			msg = err.Error()
		}
		return out, errors.New(msg)
	}
	return out, nil
}

// clientList is the part of `rex client ls --json` read here.
type clientList struct {
	Clients []struct {
		ID    string `json:"client_id"`
		Label string `json:"label"`
		Info  struct {
			Kind  string `json:"kind"` // app, cli, …
			Name  string `json:"name"`
			Label string `json:"label"`
		} `json:"info"`
		Principal struct {
			Transport string `json:"transport"`
		} `json:"principal"`
		State string `json:"connection_state"`
	} `json:"clients"`
}

// AppClients runs `rex client ls --json` and keeps the connected app
// clients.
func (r RexCLI) AppClients(ctx context.Context, server string) ([]RexClient, error) {
	out, err := r.rex(ctx, server, "client", "ls", "--json")
	if err != nil {
		return nil, err
	}
	var cl clientList
	if err := json.Unmarshal(out, &cl); err != nil {
		return nil, fmt.Errorf("rex client ls --json: %w", err)
	}
	var local, remote []RexClient
	for _, c := range cl.Clients {
		if c.Info.Kind != "app" || (c.State != "" && c.State != "connected") {
			continue
		}
		rc := RexClient{ID: c.ID, Label: c.Label, Name: c.Info.Name, Local: c.Principal.Transport == "unix"}
		if rc.Label == "" {
			rc.Label = c.Info.Label
		}
		if rc.Local {
			local = append(local, rc)
		} else {
			remote = append(remote, rc)
		}
	}
	return append(local, remote...), nil
}

// Select runs `rex -C <client> do session.select session_id=<id>
// [window_id=<id>]`.
func (r RexCLI) Select(ctx context.Context, server, client, sessionID, windowID string) error {
	args := []string{"-C", client, "do", "session.select", "session_id=" + sessionID}
	if windowID != "" {
		args = append(args, "window_id="+windowID)
	}
	_, err := r.rex(ctx, server, args...)
	return err
}

// Launch runs `open -a Rex`.
func (r RexCLI) Launch(ctx context.Context) error {
	_, errOut, err := r.run(ctx, "open", "-a", "Rex")
	if err != nil {
		if msg := strings.TrimSpace(string(errOut)); msg != "" {
			return errors.New(msg)
		}
	}
	return err
}

// appConnectWait is how long open waits for a Rex.app it launched to
// connect to the server.
var appConnectWait = 5 * time.Second

// focusInRex asks Rex.app to show the agent's session (and in it the
// window, if given). It returns whether the app switched to it, and
// otherwise one line saying what to do instead.
func focusInRex(ctx context.Context, env Env, session, sessionID, windowID string) (bool, string) {
	app := env.RexApp
	if app == nil || sessionID == "" {
		return false, ""
	}
	pick := fmt.Sprintf("press ⌘K S in Rex.app and pick %s", session)
	server := env.rexServer()
	clients, err := app.AppClients(ctx, server)
	if err != nil {
		return false, fmt.Sprintf("couldn't ask Rex which apps are connected (%v): %s", err, pick)
	}
	if len(clients) == 0 {
		if server != "" {
			return false, fmt.Sprintf("Rex.app isn't connected to %s, so it can't show %s there; see it with rex -S %s capture -s %s, or connect Rex.app to that server", server, session, server, session)
		}
		if err := app.Launch(ctx); err != nil {
			return false, fmt.Sprintf("Rex.app isn't running and couldn't be started (%v): open it, then %s", err, strings.TrimPrefix(pick, "press "))
		}
		deadline := time.Now().Add(appConnectWait)
		for len(clients) == 0 && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return false, ""
			case <-time.After(200 * time.Millisecond):
			}
			clients, _ = app.AppClients(ctx, server)
		}
		if len(clients) == 0 {
			return false, fmt.Sprintf("Rex.app didn't connect within %s: once it's up, %s", appConnectWait, pick)
		}
	}
	err = app.Select(ctx, server, clients[0].ID, sessionID, windowID)
	switch {
	case err == nil:
		return true, ""
	case refusedByApp(err):
		return false, fmt.Sprintf("Turn on Rex.app › Settings › General › Remote Control so agentyard open can switch to the session, or press ⌘K S and pick %s", session)
	default:
		return false, fmt.Sprintf("couldn't switch Rex.app to %s (%v): %s", session, err, pick)
	}
}

// refusedByApp: the app declined the action, which it does while Remote
// Control is off (Rex answers the call with code "refused").
func refusedByApp(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "refused") || strings.Contains(msg, "remote control") || strings.Contains(msg, "not allowed")
}
