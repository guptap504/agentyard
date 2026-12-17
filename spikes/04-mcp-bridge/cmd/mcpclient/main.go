// mcpclient: a scripted MCP client (official Go SDK) that launches an MCP
// server over stdio and runs a list of ops against it.
//
// Usage: mcpclient [-ops LIST] -- command [args...]
//
// ops (comma separated):
//
//	list        tools/list
//	ping        one a2a_ping, print result
//	ping:N      N pings, print latency stats
//	wait:S      a2a_wait S seconds, no progress, no token
//	waitp:S     a2a_wait S seconds, broker progress on, client progress token set
//	waitnt:S    a2a_wait S seconds, broker progress on, NO client token (shim must not relay)
//	cancel:S    a2a_wait S seconds but cancel the call client-side after 2 s
//	par:N       N concurrent 3 s waits on one session
//	sleep:S     client-side pause (time to kill/restart things by hand)
//	restart     close the session (shim exits on stdin EOF) and launch a fresh one
//
// Example: mcpclient -ops ping,ping:200,waitp:30 -- ./bin/shim-darwin
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var t0 = time.Now()

func logf(format string, a ...any) {
	fmt.Printf("[%8.3fs] %s\n", time.Since(t0).Seconds(), fmt.Sprintf(format, a...))
}

func main() {
	ops := flag.String("ops", "list,ping", "comma-separated ops")
	flag.Parse()
	argv := flag.Args()
	if len(argv) == 0 {
		log.Fatal("usage: mcpclient [-ops LIST] -- command [args...]")
	}
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "p4-mcpclient", Version: "p4"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			p := req.Params
			logf("  progress token=%v %.1f/%.0f %q", p.ProgressToken, p.Progress, p.Total, p.Message)
		},
	})
	connect := func() *mcp.ClientSession {
		st := time.Now()
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Stderr = os.Stderr
		s, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			log.Fatalf("connect: %v", err)
		}
		logf("connected (spawn+initialize %s)", time.Since(st).Round(time.Millisecond))
		return s
	}
	sess := connect()
	defer sess.Close()

	ntok := 0
	callCtx := ctx
	call := func(name string, args map[string]any, token bool) {
		p := &mcp.CallToolParams{Name: name, Arguments: args}
		if token {
			ntok++
			p.Meta = mcp.Meta{"progressToken": fmt.Sprintf("tok-%d", ntok)}
		}
		st := time.Now()
		res, err := sess.CallTool(callCtx, p)
		el := time.Since(st).Round(time.Millisecond)
		switch {
		case err != nil:
			logf("%s %v -> PROTOCOL ERROR after %s: %v", name, args, el, err)
		case res.IsError:
			logf("%s %v -> TOOL ERROR after %s: %s", name, args, el, text(res))
		default:
			logf("%s %v -> ok after %s: %s", name, args, el, text(res))
		}
	}

	for _, op := range strings.Split(*ops, ",") {
		name, arg, _ := strings.Cut(strings.TrimSpace(op), ":")
		n, _ := strconv.Atoi(arg)
		switch name {
		case "list":
			r, err := sess.ListTools(ctx, nil)
			if err != nil {
				logf("list: %v", err)
				continue
			}
			for _, t := range r.Tools {
				logf("tool %s: %s", t.Name, t.Description)
			}
		case "ping":
			if n <= 1 {
				call("a2a_ping", nil, false)
				continue
			}
			var ds []time.Duration
			fails := 0
			for range n {
				st := time.Now()
				res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "a2a_ping"})
				if err != nil || res.IsError {
					fails++
					continue
				}
				ds = append(ds, time.Since(st))
			}
			slices.Sort(ds)
			if len(ds) == 0 {
				logf("ping x%d: all failed", n)
				continue
			}
			pct := func(q float64) time.Duration { return ds[int(q*float64(len(ds)-1))].Round(time.Microsecond) }
			logf("ping x%d: ok=%d fail=%d min=%s p50=%s p95=%s p99=%s max=%s", n, len(ds), fails, pct(0), pct(.5), pct(.95), pct(.99), ds[len(ds)-1].Round(time.Microsecond))
		case "wait":
			call("a2a_wait", map[string]any{"seconds": n}, false)
		case "waitp":
			call("a2a_wait", map[string]any{"seconds": n, "progress": true}, true)
		case "waitnt":
			call("a2a_wait", map[string]any{"seconds": n, "progress": true}, false)
		case "cancel":
			var cancel context.CancelFunc
			callCtx, cancel = context.WithTimeout(ctx, 2*time.Second)
			logf("a2a_wait %ds with a 2s client-side deadline (SDK should send notifications/cancelled)", n)
			call("a2a_wait", map[string]any{"seconds": n}, false)
			cancel()
			callCtx = ctx
		case "par":
			// n concurrent 3 s waits over one session: does the shim multiplex?
			st := time.Now()
			done := make(chan struct{})
			for range n {
				go func() { call("a2a_wait", map[string]any{"seconds": 3}, false); done <- struct{}{} }()
			}
			for range n {
				<-done
			}
			logf("par x%d: all done in %s (3s each; ~3s means concurrent)", n, time.Since(st).Round(time.Millisecond))
		case "sleep":
			logf("sleep %ds", n)
			time.Sleep(time.Duration(n) * time.Second)
		case "restart":
			st := time.Now()
			sess.Close()
			logf("session closed (%s)", time.Since(st).Round(time.Millisecond))
			sess = connect()
		default:
			log.Fatalf("unknown op %q", op)
		}
	}
}

func text(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}
