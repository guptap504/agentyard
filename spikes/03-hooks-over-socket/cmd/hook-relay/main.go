// hook-relay is what a Claude Code hook runs inside the VM. It wraps the
// hook's stdin JSON as a JSON-RPC "hook" *request* and sends it to
// /run/agentyard.sock, waiting briefly for the host's ack. It must never
// block or fail Claude: every error path exits 0 silently, and the whole run
// is bounded by a short deadline.
//
// Per connection: hello (request) -> replay spooled hooks -> this hook.
// If hello or the hook isn't acked in time, the hook line is appended to a
// guest spool file and replayed, in order, by the next relay run that gets
// a hello ack. So the host sees every hook exactly once in order, or (after
// a broker outage) late, flagged "replayed".
//
//	hook-relay <Event>            < hook-input.json   (prints nothing)
//	hook-relay SessionStart       < hook-input.json   (prints the host's brief)
//	hook-relay ping [N]           round-trip benchmark (prints p50/p95)
//
// Env: AGENTYARD_SOCK (default /run/agentyard.sock), AGENTYARD_AGENT (hint only),
// AGENTYARD_SPOOL (default /state/agentyard-spool.jsonl), AGENTYARD_DEBUG=1
// prints errors to stderr.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"syscall"
	"time"

	"agentyard-spike/p3/wire"
)

const (
	dialTimeout   = 150 * time.Millisecond
	hookBudget    = 400 * time.Millisecond // whole run, from process start
	sessionBudget = 2 * time.Second        // SessionStart waits for the brief
	stdinTimeout  = 1 * time.Second
	maxInput      = 4 << 20
	maxSpool      = 8 << 20 // stop spooling past this (bytes)
)

func main() {
	start := time.Now()
	defer func() { recover(); os.Exit(0) }()
	sock := env("AGENTYARD_SOCK", "/run/agentyard.sock")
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
		return // no broker bridged in at all: nothing to report to
	}
	hint := os.Getenv("AGENTYARD_AGENT")
	if hint == "" {
		hint, _ = os.Hostname()
	}
	params, _ := json.Marshal(wire.HookParams{AgentHint: hint, Event: event, SentNs: start.UnixNano(), Input: input})

	budget := hookBudget
	if event == "SessionStart" {
		budget = sessionBudget
	}
	deadline := start.Add(budget)
	sp := &spool{path: env("AGENTYARD_SPOOL", "/state/agentyard-spool.jsonl")}

	c, err := net.DialTimeout("unix", sock, dialTimeout)
	if err != nil {
		debug(err)
		sp.add(params, deadline)
		return
	}
	defer c.Close()
	c.SetDeadline(deadline)
	r := bufio.NewReader(c)
	if _, err := call(c, r, 1, "hello", json.RawMessage(`{"proto":1}`)); err != nil {
		debug(fmt.Errorf("hello: %w", err))
		sp.add(params, deadline)
		return
	}
	sp.replay(c, r, deadline)
	res, err := call(c, r, 2, "hook", params)
	if err != nil {
		debug(fmt.Errorf("hook: %w", err))
		sp.add(params, deadline)
		return
	}
	var hr wire.HookResult
	if json.Unmarshal(res, &hr) == nil && hr.Stdout != "" {
		fmt.Println(hr.Stdout) // Claude Code adds SessionStart stdout to context
	}
}

// call sends one request and waits for the response with the same id.
func call(c net.Conn, r *bufio.Reader, id int, method string, params json.RawMessage) (json.RawMessage, error) {
	b, _ := json.Marshal(wire.Msg{JSONRPC: "2.0", ID: json.RawMessage(strconv.Itoa(id)), Method: method, Params: params})
	if _, err := c.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var resp wire.Msg
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, err
	}
	if string(resp.ID) != strconv.Itoa(id) {
		return nil, fmt.Errorf("id mismatch: %s", resp.ID)
	}
	if resp.Error != nil {
		return nil, errors.New(resp.Error.Message)
	}
	return resp.Result, nil
}

// spool is an append-only JSONL file of hook params whose call failed.
// Guest processes serialise on flock (host-side locks aren't shared over
// virtio-fs, but only guest relays touch this file).
type spool struct{ path string }

func (s *spool) lock(deadline time.Time) (*os.File, bool) {
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		debug(err)
		return nil, false
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, true
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			debug(fmt.Errorf("flock (continuing unlocked): %w", err))
			return f, true
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, false
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (s *spool) add(params json.RawMessage, deadline time.Time) {
	var p map[string]json.RawMessage
	json.Unmarshal(params, &p)
	p["replayed"] = json.RawMessage("true")
	line, _ := json.Marshal(p)
	f, ok := s.lock(deadline.Add(200 * time.Millisecond))
	if !ok {
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size()+int64(len(line)) > maxSpool {
		debug(errors.New("spool full, dropping"))
		return
	}
	f.Seek(0, io.SeekEnd)
	f.Write(append(line, '\n'))
	debug(fmt.Errorf("spooled to %s", s.path))
}

// replay sends every spooled line, oldest first, and keeps whatever wasn't acked.
func (s *spool) replay(c net.Conn, r *bufio.Reader, deadline time.Time) {
	if fi, err := os.Stat(s.path); err != nil || fi.Size() == 0 {
		return
	}
	f, ok := s.lock(deadline)
	if !ok {
		return
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	sent := 0
	for i, l := range lines {
		if len(l) == 0 || !json.Valid(l) {
			sent = i + 1
			continue
		}
		if _, err := call(c, r, 100+i, "hook", l); err != nil {
			debug(fmt.Errorf("replay: %w", err))
			break
		}
		sent = i + 1
	}
	rest := bytes.Join(lines[sent:], []byte("\n"))
	if len(rest) > 0 {
		rest = append(rest, '\n')
	}
	f.Truncate(0)
	f.WriteAt(rest, 0)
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
		res, err := call(c, r, id, "ping", p)
		if err != nil {
			return
		}
		t1 := time.Now()
		var pr wire.PingResult
		json.Unmarshal(res, &pr)
		mid := t0.UnixNano() + (t1.UnixNano()-t0.UnixNano())/2
		return t1.Sub(t0), time.Duration(pr.HostRecvNs - mid), pr.Agent, nil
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

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func debug(err error) {
	if os.Getenv("AGENTYARD_DEBUG") != "" {
		fmt.Fprintln(os.Stderr, "hook-relay:", err)
	}
}
