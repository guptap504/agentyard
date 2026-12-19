// hostd is the P3 spike's host listener: one Unix socket per agent name,
// NDJSON JSON-RPC 2.0, a printed timeline. The agent is identified only by
// the socket a connection arrived on, never by anything in the payload.
//
//	hostd [-dir ~/.agentyard-spike/agents] [-log events.jsonl] sm-p3-a sm-p3-b
//	hostd stats events.jsonl
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentyard-spike/p2/wire"
)

type logRec struct {
	T      string          `json:"t"`
	Agent  string          `json:"agent"`
	Conn   int64           `json:"conn"`
	Method string          `json:"method"`
	Event  string          `json:"event,omitempty"`
	Hint   string          `json:"hint,omitempty"`
	LatUs  float64         `json:"lat_us,omitempty"` // host recv - guest sent_ns (wall clocks)
	State  string          `json:"state,omitempty"`
	Input  json.RawMessage `json:"input,omitempty"`
}

type server struct {
	names     []string
	mu        sync.Mutex
	state     map[string]string
	log       *json.Encoder
	connID    int64
	dir       string
	since     map[string]time.Time
	lastState map[string]string
	seq       int64
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "stats" {
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: hostd stats <events.jsonl>")
			os.Exit(2)
		}
		if err := stats(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	home, _ := os.UserHomeDir()
	dir := flag.String("dir", filepath.Join(home, ".agentyard-spike", "agents"), "socket directory")
	logPath := flag.String("log", "", "append JSONL event records here")
	flag.Parse()
	names := flag.Args()
	if len(names) == 0 {
		fmt.Fprintln(os.Stderr, "usage: hostd [-dir D] [-log F] <agent>...")
		os.Exit(2)
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		fatal(err)
	}
	s := &server{names: names, state: map[string]string{}, dir: *dir, since: map[string]time.Time{}, lastState: map[string]string{}}
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fatal(err)
		}
		defer f.Close()
		s.log = json.NewEncoder(f)
	}
	var lns []net.Listener
	var paths []string
	for _, n := range names {
		p := filepath.Join(*dir, n+".sock")
		ln, err := listen(p)
		if err != nil {
			fatal(err)
		}
		lns = append(lns, ln)
		paths = append(paths, p)
		s.state[n] = "stopped"
		fmt.Printf("%s  listening %s -> agent %q\n", stamp(time.Now()), p, n)
		go s.accept(n, ln)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	for i, ln := range lns {
		ln.Close()
		os.Remove(paths[i])
	}
	fmt.Printf("%s  shut down, sockets removed\n", stamp(time.Now()))
}

// listen replaces a stale socket file but refuses one a live hostd owns.
func listen(p string) (net.Listener, error) {
	if _, err := os.Lstat(p); err == nil {
		if c, err := net.DialTimeout("unix", p, 200*time.Millisecond); err == nil {
			c.Close()
			return nil, fmt.Errorf("%s is in use by another listener", p)
		}
		if err := os.Remove(p); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", p)
	if err != nil {
		return nil, err
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	os.Chmod(p, 0o600)
	return ln, nil
}

func (s *server) accept(agent string, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			fmt.Fprintf(os.Stderr, "accept %s: %v\n", agent, err)
			continue
		}
		s.mu.Lock()
		s.connID++
		id := s.connID
		s.mu.Unlock()
		go s.serve(agent, id, c)
	}
}

func (s *server) serve(agent string, conn int64, c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	enc := json.NewEncoder(c)
	for sc.Scan() {
		recv := time.Now()
		var m wire.Msg
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			fmt.Printf("%s  %-8s conn=%d  BAD JSON: %v\n", stamp(recv), agent, conn, err)
			continue
		}
		rec := logRec{T: recv.Format(time.RFC3339Nano), Agent: agent, Conn: conn, Method: m.Method}
		var reply any
		switch m.Method {
		case "hook":
			var p wire.HookParams
			json.Unmarshal(m.Params, &p)
			rec.Event, rec.Hint = p.Event, p.AgentHint
			if p.SentNs > 0 {
				rec.LatUs = float64(recv.UnixNano()-p.SentNs) / 1e3
			}
			rec.State = s.transition(agent, p.Event, p.Input)
			rec.Input = p.Input
			s.writeState(agent, p.Event)
			if p.Event == "SessionStart" {
				reply = wire.HookResult{Stdout: s.brief(agent)}
			} else {
				reply = struct{}{}
			}
		case "ping":
			var p wire.PingParams
			json.Unmarshal(m.Params, &p)
			if p.SentNs > 0 {
				rec.LatUs = float64(recv.UnixNano()-p.SentNs) / 1e3
			}
			reply = wire.PingResult{Agent: agent, HostRecvNs: recv.UnixNano()}
		case "whoami":
			reply = map[string]string{"agent": agent}
		}
		s.print(rec, m.Method == "ping")
		if len(m.ID) == 0 {
			continue // notification: never answer
		}
		resp := wire.Msg{JSONRPC: "2.0", ID: m.ID}
		if reply == nil {
			resp.Error = &wire.Error{Code: -32601, Message: "method not found: " + m.Method}
		} else {
			resp.Result, _ = json.Marshal(reply)
		}
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

// transition derives the agent's state from a hook event (P3 guess, to be
// confirmed with real Claude in the second half).
func (s *server) transition(agent, event string, input json.RawMessage) string {
	var in struct {
		NotificationType string `json:"notification_type"`
		Message          string `json:"message"`
		ToolName         string `json:"tool_name"`
	}
	json.Unmarshal(input, &in)
	next := ""
	switch event {
	case "SessionStart", "Stop":
		next = "idle"
	case "PreToolUse":
		// P2 guess: tools that open a question dialog block the agent until answered.
		if in.ToolName == "AskUserQuestion" || in.ToolName == "ExitPlanMode" {
			next = "blocked"
		} else {
			next = "working"
		}
	case "UserPromptSubmit", "PostToolUse", "PostToolUseFailure":
		next = "working"
	case "StopFailure":
		next = "error"
	case "PermissionRequest":
		next = "blocked"
	case "Notification":
		switch {
		case in.NotificationType == "idle_prompt":
			next = "idle"
		case in.NotificationType == "permission_prompt", in.NotificationType == "elicitation_dialog",
			strings.Contains(strings.ToLower(in.Message), "permission"):
			next = "blocked"
		}
	case "SessionEnd":
		next = "stopped"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.state[agent]
	if next == "" || next == prev {
		return prev
	}
	s.state[agent] = next
	return prev + "->" + next
}

// writeState: "<state> <epoch_s_state_began> <seq> <last_event> <last_event_epoch_ms> <since_ms>" for deliver.sh (SM_STATE_CMD).
func (s *server) writeState(agent, event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	st := s.state[agent]
	if _, ok := s.since[agent+"/"+st]; !ok || s.lastState[agent] != st {
		s.since[agent+"/"+st] = time.Now()
	}
	s.lastState[agent] = st
	line := fmt.Sprintf("%s %d %d %s %d %d\n", st, s.since[agent+"/"+st].Unix(), s.seq, event, time.Now().UnixMilli(), s.since[agent+"/"+st].UnixMilli())
	tmp := filepath.Join(s.dir, agent+".state.tmp")
	os.WriteFile(tmp, []byte(line), 0o600)
	os.Rename(tmp, filepath.Join(s.dir, agent+".state"))
}

func (s *server) brief(agent string) string {
	var peers []string
	s.mu.Lock()
	for _, n := range s.names {
		if n != agent {
			peers = append(peers, fmt.Sprintf("`%s` (%s)", n, s.state[n]))
		}
	}
	s.mu.Unlock()
	return fmt.Sprintf("You are `%s` in a agentyard mesh. Peers: %s. Use a2a_send_task to ask a peer for changes in its project; don't edit other projects yourself.",
		agent, strings.Join(peers, ", "))
}

func (s *server) print(r logRec, quiet bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.log != nil {
		s.log.Encode(r)
	}
	if quiet && os.Getenv("HOSTD_PRINT_PINGS") == "" {
		return
	}
	t, _ := time.Parse(time.RFC3339Nano, r.T)
	line := fmt.Sprintf("%s  %-8s conn=%-4d %-7s %-17s", stamp(t), r.Agent, r.Conn, r.Method, r.Event)
	if r.LatUs != 0 {
		line += fmt.Sprintf(" lat=%7.2fms", r.LatUs/1e3)
	}
	if strings.Contains(r.State, "->") {
		line += "  state " + r.State
	}
	if r.Hint != "" && r.Hint != r.Agent {
		line += fmt.Sprintf("  (payload hint %q ignored)", r.Hint)
	}
	fmt.Println(line)
}

func stats(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	groups := map[string][]float64{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var r logRec
		if json.Unmarshal([]byte(l), &r) != nil || r.LatUs == 0 {
			continue
		}
		k := r.Agent + " " + r.Method
		if r.Event != "" {
			k += " " + r.Event
		}
		groups[k] = append(groups[k], r.LatUs/1e3)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Printf("%-40s %5s %8s %8s %8s %8s\n", "group (one-way, guest send -> host recv)", "n", "min", "p50", "p95", "max")
	for _, k := range keys {
		v := groups[k]
		sort.Float64s(v)
		fmt.Printf("%-40s %5d %7.2fms %7.2fms %7.2fms %7.2fms\n", k, len(v), v[0], pct(v, 50), pct(v, 95), v[len(v)-1])
	}
	return nil
}

func pct(v []float64, p float64) float64 {
	i := int(float64(len(v)-1) * p / 100)
	return v[i]
}

func stamp(t time.Time) string { return t.Format("15:04:05.000000") }

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "hostd:", err)
	os.Exit(1)
}
