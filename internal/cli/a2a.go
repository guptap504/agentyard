package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/guptap504/agentyard/internal/a2a"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
)

const a2aUsage = `Usage: agentyard a2a status [--json]    the A2A HTTP endpoint: address, clients, token source, limits
       agentyard a2a token [--client C]  print the bearer token (the endpoint's, or client C's own)

Turn it on in mesh.yaml (the daemon picks it up within seconds):

  a2a:
    listen: 127.0.0.1:7841
    clients:
      webtool: { peers: [backend] }   # the principal http:webtool may message backend

The token is generated into $AGENTYARD_HOME/secrets/a2a-token (default
~/.agentyard) on first use
(or set token: env:VAR, file:PATH or keychain:SERVICE). A client may have
its own token: clients.<name>.token.
`

// runA2A is `agentyard a2a status|token`.
func runA2A(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(env.Stdout, a2aUsage)
		return nil
	}
	switch args[0] {
	case "status":
		return runA2AStatus(ctx, args[1:], env)
	case "token":
		return runA2AToken(ctx, args[1:], env)
	}
	return usagef("unknown a2a command %q (status or token)", args[0])
}

func (env Env) secrets() a2a.Secrets {
	return a2a.Secrets{Getenv: env.Getenv, Run: creds.HostRunner}
}

// runA2AToken prints a token, generating the endpoint's default one if
// it's missing. Only the token goes to stdout, for $(agentyard a2a token).
func runA2AToken(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("a2a token", "a2a token [--client C]", env)
	client := fs.String("client", "", "print this client's own token (clients.<name>.token)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("a2a token takes no arguments (--client names a client)")
	}
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	cfg := m.A2A
	if cfg == nil {
		return errors.New("the A2A endpoint is off: add an a2a: section to " + m.File + " (agentyard a2a shows how)")
	}
	if *client != "" {
		c := cfg.Client(*client)
		switch {
		case c == nil:
			return fmt.Errorf("no a2a client %q in %s (clients: %s)", *client, m.File, orNone(clientNames(cfg)))
		case c.Token != nil:
			tok, err := env.secrets().Resolve(ctx, *c.Token)
			if err != nil {
				return fmt.Errorf("client %s's token (%s): %w", c.Name, a2a.TokenSource(env.dir(), env.UserHome, c.Token), err)
			}
			fmt.Fprintln(env.Stdout, tok)
			return nil
		}
		// It shares the endpoint token.
	}
	tok, generated, err := a2a.EnsureToken(ctx, env.dir(), cfg, env.secrets())
	if err != nil {
		return fmt.Errorf("the endpoint token (%s): %w", a2a.TokenSource(env.dir(), env.UserHome, cfg.Token), err)
	}
	if generated {
		fmt.Fprintf(env.Stderr, "agentyard: generated the A2A token in %s (0600)\n", config.AbbrevPath(a2a.TokenFile(env.dir()), env.UserHome))
	}
	fmt.Fprintln(env.Stdout, tok)
	return nil
}

func clientNames(cfg *config.A2A) []string {
	var out []string
	for _, c := range cfg.Clients {
		out = append(out, c.Name)
	}
	return out
}

func orNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}

// a2aStatus is `a2a status --json` (fields are only added).
type a2aStatus struct {
	Enabled     bool              `json:"enabled"`
	Listen      *string           `json:"listen"`
	URL         *string           `json:"url"`
	Serving     bool              `json:"serving"`
	Daemon      bool              `json:"daemon_running"`
	Error       *string           `json:"error"`
	Token       *string           `json:"token_source"`
	AllowRemote bool              `json:"allow_remote"`
	CORS        []string          `json:"cors"`
	Clients     []a2aClientStatus `json:"clients"`
	Limits      *config.A2ALimits `json:"limits"`
}

type a2aClientStatus struct {
	Principal string   `json:"principal"`
	Peers     []string `json:"peers"`
	Token     string   `json:"token_source"` // "endpoint" when it shares the endpoint's
}

func runA2AStatus(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("a2a status", "a2a status [--json]", env)
	asJSON := fs.Bool("json", false, "print one JSON object")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usagef("a2a status takes no arguments")
	}
	m, err := env.loadMesh()
	if err != nil {
		return err
	}
	out := a2aStatus{CORS: []string{}, Clients: []a2aClientStatus{}}
	info, daemon := env.a2aInfo(ctx)
	out.Daemon = daemon
	if cfg := m.A2A; cfg != nil {
		lim := cfg.Limits.WithDefaults()
		src := a2a.TokenSource(env.dir(), env.UserHome, cfg.Token)
		out.Enabled, out.Listen, out.Token, out.AllowRemote, out.Limits = true, &cfg.Listen, &src, cfg.AllowRemote, &lim
		out.CORS = append(out.CORS, cfg.CORS...)
		for _, c := range cfg.Clients {
			ts := "endpoint"
			if c.Token != nil {
				ts = a2a.TokenSource(env.dir(), env.UserHome, c.Token)
			}
			out.Clients = append(out.Clients, a2aClientStatus{Principal: c.Principal(), Peers: c.Peers, Token: ts})
		}
		if info != nil {
			out.Serving = info.Serving
			if info.URL != "" {
				out.URL = &info.URL
			}
			if info.Error != "" {
				out.Error = &info.Error
			}
		}
	}
	if *asJSON {
		return json.NewEncoder(env.Stdout).Encode(out)
	}
	writeA2AStatus(env.Stdout, m, out)
	return nil
}

// a2aInfo asks the daemon how the endpoint runs; daemon says one runs.
func (env Env) a2aInfo(ctx context.Context) (*control.A2AInfo, bool) {
	src, err := env.Dial(ctx, env.dir())
	if err != nil {
		return nil, false
	}
	if c, ok := src.(io.Closer); ok {
		defer c.Close()
	}
	s, ok := src.(statuser)
	if !ok {
		return nil, true
	}
	st, err := s.Status(ctx)
	if err != nil || st.Daemon == nil {
		return nil, true
	}
	return st.Daemon.A2A, true
}

func writeA2AStatus(w io.Writer, m *config.Mesh, st a2aStatus) {
	if !st.Enabled {
		fmt.Fprintf(w, "a2a: off (no a2a: section in %s)\n\n", m.File)
		fmt.Fprint(w, a2aUsage[strings.Index(a2aUsage, "Turn it on"):])
		return
	}
	base := "http://" + *st.Listen
	switch {
	case st.Serving && st.URL != nil:
		base = *st.URL
		fmt.Fprintf(w, "a2a:      serving at %s (A2A %s, JSON-RPC)\n", base, a2a.ProtocolVersion)
	case !st.Daemon:
		fmt.Fprintf(w, "a2a:      %s, not serving: the daemon isn't running (agentyard up starts it)\n", *st.Listen)
	case st.Error != nil:
		fmt.Fprintf(w, "a2a:      %s, not serving: %s\n", *st.Listen, *st.Error)
	default:
		fmt.Fprintf(w, "a2a:      %s, starting (the daemon picks up mesh.yaml within seconds)\n", *st.Listen)
	}
	fmt.Fprintf(w, "card:     %s/.well-known/agent-card.json\n", base)
	fmt.Fprintf(w, "token:    %s; agentyard a2a token prints it\n", *st.Token)
	if len(st.Clients) == 0 {
		fmt.Fprintf(w, "clients:  none, so nobody can send tasks: add one under a2a.clients, e.g. webtool: { peers: [backend] }\n")
	}
	for i, c := range st.Clients {
		label := "clients:"
		if i > 0 {
			label = ""
		}
		tok := ""
		if c.Token != "endpoint" {
			tok = " (own token: " + c.Token + ")"
		}
		fmt.Fprintf(w, "%-9s %s → %s%s\n", label, c.Principal, orNone(c.Peers), tok)
	}
	l := st.Limits
	fmt.Fprintf(w, "limits:   per client %d requests/min (burst %d), %d KiB bodies, %d streams, %d open tasks\n", l.RequestsPerMinute, l.Burst, l.MaxBodyKB, l.MaxStreams, l.MaxOpenTasks)
	if len(st.CORS) == 0 {
		fmt.Fprintln(w, "cors:     none (browsers can't call it; a2a.cors lists origins that may)")
	} else {
		fmt.Fprintf(w, "cors:     %s\n", strings.Join(st.CORS, ", "))
	}
	if st.AllowRemote {
		fmt.Fprintln(w, "remote:   allow_remote is on: other machines can reach it (the token is still required)")
	}
	agent := "<agent>"
	if len(st.Clients) > 0 && len(st.Clients[0].Peers) > 0 {
		agent = st.Clients[0].Peers[0]
	}
	fmt.Fprintf(w, `
Try it:
  TOKEN=$(agentyard a2a token)
  curl -s -H "Authorization: Bearer $TOKEN" %[1]s/.well-known/agent-card.json
  curl -sN -H "Authorization: Bearer $TOKEN" -H 'A2A-Version: 1.0' -H 'Content-Type: application/json' %[1]s/agents/%[2]s \
    -d '{"jsonrpc":"2.0","id":1,"method":"SendStreamingMessage","params":{"message":{"role":"ROLE_USER","messageId":"m1","parts":[{"text":"What does this project do?"}]}}}'
`, base, agent)
}

// writeA2ALine is status's a2a line (nothing when it's off).
func writeA2ALine(w io.Writer, a *control.A2AInfo) {
	if a == nil {
		return
	}
	clients := orNone(a.Clients)
	switch {
	case a.Serving:
		fmt.Fprintf(w, "a2a:    serving at %s (clients: %s; agentyard a2a status)\n", a.URL, clients)
	case a.Error != "":
		fmt.Fprintf(w, "a2a:    not serving on %s: %s\n", a.Listen, a.Error)
	default:
		fmt.Fprintf(w, "a2a:    starting on %s\n", a.Listen)
	}
}
