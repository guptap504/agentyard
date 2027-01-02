package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all" // every adapter
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/wire"
)

// HookLimits bound one hook run. A hook must never hold the harness up.
type HookLimits struct {
	Connect      time.Duration // dial (250 ms)
	Total        time.Duration // the whole run, from Start (400 ms)
	SessionStart time.Duration // the whole run for SessionStart, which waits for the brief (2 s)
}

// DefaultHookLimits are the P3 budgets.
var DefaultHookLimits = HookLimits{Connect: 250 * time.Millisecond, Total: 400 * time.Millisecond, SessionStart: 2 * time.Second}

const maxHookInput = 4 << 20

// HookOptions is one `agentyard guest hook <Event>` run.
type HookOptions struct {
	Event  string    // the hook event; "" = hook_event_name or the harness's own name for that, from the input
	Stdin  io.Reader // the hook's JSON input
	Stdout io.Writer // gets the broker's answer (the SessionStart brief) and nothing else
	Stderr io.Writer // used only with AGENTYARD_DEBUG
	Getenv func(string) string
	Start  time.Time     // when the process started; zero = now
	Limits HookLimits    // zero fields take DefaultHookLimits
	TTY    func() string // the controlling terminal; nil = controllingTTY
	// Harness is whose hook it is ("" for the default harness): its
	// adapter translates the input and says what the hook prints.
	Harness string
}

// Hook relays one harness hook to the broker as an acked request (hello
// first), as neutral events its adapter translates it into, and prints
// what the broker answers as the harness takes it (for SessionStart, the
// brief, which the harness adds to the session's context). It never fails
// and never blocks for longer than the limits: when the broker doesn't ack in time, the
// hook goes to the spool ($AGENTYARD_STATE/agentyard-spool.jsonl) and is replayed,
// in order and flagged replayed, by the next hook run that reaches the broker.
// The caller exits 0 whatever happens.
func Hook(ctx context.Context, o HookOptions) {
	defer func() { _ = recover() }() // never take the harness's hook down with us
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	scriptErr := plugins.UseStarted(envOr(o.Getenv, "AGENTYARD_STATE", DefaultState))
	a, ok := harness.Get(o.Harness)
	if !ok {
		a = harness.Default() // "": the default harness's hook
	}
	hev := a.Events()
	var brief, instructions string
	if hev.Always {
		// A harness that needs an answer on stdout whatever happens
		// (one needs JSON, and fails open).
		ev := o.Event
		defer func() {
			if o.Stdout != nil {
				io.WriteString(o.Stdout, hev.Reply(ev, brief, instructions)+"\n")
			}
		}()
	}
	debug := func(format string, args ...any) {
		if o.Getenv("AGENTYARD_DEBUG") != "" && o.Stderr != nil {
			fmt.Fprintf(o.Stderr, "agentyard guest hook: "+format+"\n", args...)
		}
	}
	if scriptErr != nil {
		debug("the plugin it was started with, so the one agentyard comes with is used: %v", scriptErr)
	}
	lim := o.Limits
	if lim.Connect <= 0 {
		lim.Connect = DefaultHookLimits.Connect
	}
	if lim.Total <= 0 {
		lim.Total = DefaultHookLimits.Total
	}
	if lim.SessionStart <= 0 {
		lim.SessionStart = DefaultHookLimits.SessionStart
	}
	start := o.Start
	if start.IsZero() {
		start = time.Now()
	}
	budget := lim.Total
	if slices.Contains(hev.Waits, o.Event) {
		budget = lim.SessionStart
	}
	deadline := start.Add(budget)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	// Input that never ends gets half the budget; the other half is for
	// the dial, the hello and the ack, so the event still counts.
	input := readInput(o.Stdin, start.Add(budget/2))
	event, input, evs := hev.Translate(o.Event, input)
	if event == "" {
		debug("no event name")
		return
	}
	if hev.Detached != nil {
		if job, from, ok := hev.Detached(o.Getenv); ok {
			for i := range evs {
				evs[i].Detached, evs[i].Job, evs[i].MovedFrom = true, job, from
			}
		}
	}
	sock := envOr(o.Getenv, "AGENTYARD_SOCK", DefaultSock)
	state := envOr(o.Getenv, "AGENTYARD_STATE", DefaultState)
	if _, err := os.Stat(sock); err != nil {
		// A daemon that ends takes its agents' sockets with it, so one that
		// restarts leaves none for a moment: the hook is kept for the next.
		if _, serr := os.Stat(state); serr != nil {
			debug("no agent socket, and no state folder: %v", err) // not an agent of agentyard's: nobody to report to
			return
		}
	}
	tty := controllingTTY
	if o.TTY != nil {
		tty = o.TTY
	}
	params := wire.HookParams{AgentHint: o.Getenv("AGENTYARD_AGENT"), Event: event, SentNs: start.UnixNano(), Events: evs, Input: input, TTY: tty(), Harness: o.Harness}

	// Hold the spool for the whole run, so hooks stay in order. Give up on
	// it halfway through the budget rather than lose the hook.
	path := filepath.Join(state, SpoolName)
	sp, spErr := openSpool(path, start.Add(budget/2))
	if err := spErr; err != nil {
		debug("spool unavailable, sending unordered: %v", err)
	}
	defer func() {
		if sp != nil {
			if err := sp.close(); err != nil {
				debug("spool: %v", err)
			}
		}
	}()
	spoolIt := func(why error) {
		debug("%s not acked (%v)", event, why)
		p := params
		p.Replayed = true
		line, err := json.Marshal(p)
		if err != nil {
			return
		}
		if sp == nil {
			if !errors.Is(spErr, errSpoolBusy) {
				return // no spool here at all
			}
			// No lock in time: kept apart, taken in by the next hook that has it.
			if err := spoolLate(path, line); err != nil {
				debug("spool: dropped %s: %v", event, err)
			} else {
				debug("spooled %s late", event)
			}
			return
		}
		if !sp.push(line) {
			debug("spool full: dropped %s", event)
			return
		}
		debug("spooled %s to %s", event, path)
	}

	dctx, dcancel := context.WithTimeout(ctx, lim.Connect)
	c, err := dialHook(dctx, ctx, sock, params.AgentHint)
	dcancel()
	if err != nil {
		spoolIt(err)
		return
	}
	defer c.close()
	if dl, ok := ctx.Deadline(); ok {
		c.c.SetDeadline(dl)
	}

	if sp != nil && len(sp.lines) > 0 {
		sent := 0
		for _, l := range sp.lines {
			_, err := c.call(ctx, wire.MethodHook, json.RawMessage(l), nil)
			var we *wire.Error
			if err != nil && !errors.As(err, &we) {
				debug("replay stopped after %d: %v", sent, err)
				break
			}
			if we != nil {
				debug("broker rejected a replayed hook: %s", we.Message) // acked all the same
			}
			sent++
		}
		sp.drop(sent)
		if len(sp.lines) > 0 { // what's left goes first next time, and this hook after it
			spoolIt(errors.New("the spool didn't drain"))
			return
		}
		debug("replayed %d spooled hooks", sent)
	}

	raw, err := c.call(ctx, wire.MethodHook, params, nil)
	var we *wire.Error
	switch {
	case errors.As(err, &we):
		debug("broker rejected %s: %s", event, we.Message) // an answer is an ack
		return
	case err != nil:
		spoolIt(err)
		return
	}
	var res wire.HookResult
	if hev.Always {
		if json.Unmarshal(raw, &res) == nil {
			brief, instructions = res.Stdout, res.Instructions
		}
		return
	}
	if json.Unmarshal(raw, &res) == nil && o.Stdout != nil {
		if out := hev.Reply(event, res.Stdout, res.Instructions); out != "" {
			if !strings.HasSuffix(out, "\n") {
				out += "\n"
			}
			io.WriteString(o.Stdout, out)
		}
	}
}

// dialHook connects within dctx (the connect limit) and finishes the hello
// within ctx (the run's budget).
func dialHook(dctx, ctx context.Context, sock, hint string) (*conn, error) {
	var d net.Dialer
	nc, err := d.DialContext(dctx, "unix", sock)
	if err != nil {
		return nil, err
	}
	return handshake(ctx, nc, wire.RoleHook, hint)
}

// readInput returns the hook's stdin as raw JSON: a JSON string if it
// isn't JSON, nil if there's none or it doesn't arrive by deadline.
func readInput(r io.Reader, deadline time.Time) json.RawMessage {
	if r == nil {
		return nil
	}
	if f, ok := r.(*os.File); ok {
		if fi, err := f.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
			return nil // a terminal: someone ran it by hand
		}
	}
	ch := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(r, maxHookInput))
		ch <- b
	}()
	var b []byte
	select {
	case b = <-ch:
	case <-time.After(time.Until(deadline)):
		return nil
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	if json.Valid(b) {
		return b
	}
	s, _ := json.Marshal(string(b))
	return s
}

func envOr(getenv func(string) string, k, def string) string {
	if v := getenv(k); v != "" {
		return v
	}
	return def
}
