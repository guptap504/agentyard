// hook-relay is what a Claude Code hook runs inside the VM. It wraps the
// hook's stdin JSON as a JSON-RPC "hook" message and writes one line to
// /run/agentyard.sock. It must never block or fail Claude: every error path
// exits 0 silently, and the whole run is bounded by a short deadline.
//
//	hook-relay <Event>            < hook-input.json   (notification)
//	hook-relay SessionStart       < hook-input.json   (request; prints the host's brief)
//	hook-relay ping [N]           round-trip benchmark (prints p50/p95)
//
// Env: AGENTYARD_SOCK (default /run/agentyard.sock), AGENTYARD_AGENT (hint only),
// AGENTYARD_DEBUG=1 prints errors to stderr.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"time"

	"agentyard-spike/p2/wire"
)

const (
	dialTimeout  = 250 * time.Millisecond
	writeBudget  = 500 * time.Millisecond // total for a notification
	replyBudget  = 2 * time.Second        // total for SessionStart
	stdinTimeout = 1 * time.Second
	maxInput     = 4 << 20
)

func main() {
	start := time.Now()
	defer func() { recover(); os.Exit(0) }()
	sock := os.Getenv("AGENTYARD_SOCK")
	if sock == "" {
		sock = "/run/agentyard.sock"
	}
	if len(os.Args) > 1 && os.Args[1] == "ping" {
		n := 200
		if len(os.Args) > 2 {
			n, _ = strconv.Atoi(os.Args[2])
		}
		ping(sock, n)
		return
	}
	event := ""
	if len(os.Args) > 1 {
		event = os.Args[1]
	}
	input := readStdin()
	if event == "" {
		var in struct {
			E string `json:"hook_event_name"`
		}
		json.Unmarshal(input, &in)
		event = in.E
	}
	if _, err := os.Stat(sock); err != nil {
		debug(err)
		return // no broker bridged in: silently do nothing
	}
	c, err := net.DialTimeout("unix", sock, dialTimeout)
	if err != nil {
		debug(err)
		return
	}
	defer c.Close()
	isReq := true // P2 copy: every hook is an acked request (P3 finding)
	if event == "SessionStart" {
		c.SetDeadline(start.Add(replyBudget))
	} else {
		c.SetDeadline(start.Add(writeBudget))
	}
	hint := os.Getenv("AGENTYARD_AGENT")
	if hint == "" {
		hint, _ = os.Hostname()
	}
	p, _ := json.Marshal(wire.HookParams{AgentHint: hint, Event: event, SentNs: start.UnixNano(), Input: input})
	m := wire.Msg{JSONRPC: "2.0", Method: "hook", Params: p}
	if isReq {
		m.ID = json.RawMessage("1")
	}
	b, _ := json.Marshal(m)
	if _, err := c.Write(append(b, '\n')); err != nil {
		debug(err)
		return
	}
	if !isReq {
		return
	}
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		debug(err)
		return
	}
	var resp wire.Msg
	var res wire.HookResult
	if json.Unmarshal(line, &resp) == nil && json.Unmarshal(resp.Result, &res) == nil && res.Stdout != "" {
		fmt.Println(res.Stdout) // Claude Code adds SessionStart stdout to context
	}
}

// readStdin returns the hook input as raw JSON (a JSON string if the input
// isn't valid JSON, null if there is none), never waiting more than stdinTimeout.
func readStdin() json.RawMessage {
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
		return nil
	}
	ch := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(os.Stdin, maxInput))
		ch <- b
	}()
	var b []byte
	select {
	case b = <-ch:
	case <-time.After(stdinTimeout):
		return nil
	}
	if len(b) == 0 {
		return nil
	}
	if json.Valid(b) {
		return b
	}
	s, _ := json.Marshal(string(b))
	return s
}

// ping measures round trips on a fresh connection per call and on one
// persistent connection, and estimates the guest-host clock offset.
func ping(sock string, n int) {
	one := func(c net.Conn, r *bufio.Reader, id int) (rtt, offset time.Duration, agent string, err error) {
		t0 := time.Now()
		p, _ := json.Marshal(wire.PingParams{SentNs: t0.UnixNano()})
		b, _ := json.Marshal(wire.Msg{JSONRPC: "2.0", ID: json.RawMessage(strconv.Itoa(id)), Method: "ping", Params: p})
		if _, err = c.Write(append(b, '\n')); err != nil {
			return
		}
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		t1 := time.Now()
		var resp wire.Msg
		var res wire.PingResult
		json.Unmarshal(line, &resp)
		json.Unmarshal(resp.Result, &res)
		mid := t0.UnixNano() + (t1.UnixNano()-t0.UnixNano())/2
		return t1.Sub(t0), time.Duration(res.HostRecvNs - mid), res.Agent, nil
	}
	var fresh, persist, offs []time.Duration
	agent := ""
	for i := 0; i < n; i++ {
		t0 := time.Now()
		c, err := net.DialTimeout("unix", sock, dialTimeout)
		if err != nil {
			fmt.Println("dial:", err)
			return
		}
		c.SetDeadline(time.Now().Add(2 * time.Second))
		_, off, a, err := one(c, bufio.NewReader(c), i)
		c.Close()
		if err != nil {
			fmt.Println("ping:", err)
			return
		}
		fresh = append(fresh, time.Since(t0))
		offs = append(offs, off)
		agent = a
	}
	c, err := net.DialTimeout("unix", sock, dialTimeout)
	if err != nil {
		fmt.Println("dial:", err)
		return
	}
	defer c.Close()
	r := bufio.NewReader(c)
	for i := 0; i < n; i++ {
		c.SetDeadline(time.Now().Add(2 * time.Second))
		rtt, off, _, err := one(c, r, i)
		if err != nil {
			fmt.Println("ping:", err)
			return
		}
		persist = append(persist, rtt)
		offs = append(offs, off)
	}
	fmt.Printf("host says agent=%q  n=%d\n", agent, n)
	report("rtt dial+ping+close", fresh)
	report("rtt persistent conn", persist)
	report("clock offset host-guest", offs)
}

func report(name string, v []time.Duration) {
	sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
	p := func(q int) time.Duration { return v[(len(v)-1)*q/100] }
	fmt.Printf("%-24s min=%v p50=%v p95=%v max=%v\n", name, v[0], p(50), p(95), v[len(v)-1])
}

func debug(err error) {
	if os.Getenv("AGENTYARD_DEBUG") != "" {
		fmt.Fprintln(os.Stderr, "hook-relay:", err)
	}
}
