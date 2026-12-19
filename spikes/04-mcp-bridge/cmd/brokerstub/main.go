// brokerstub: host side of the P4 bridge. Listens on
// <dir>/<name>.sock for each agent name given; the socket a request arrives
// on is the caller's identity.
//
//	a2a_ping            -> {"pong":true,"agent":..,"server_time":..,"calls_total":..}
//	a2a_wait{seconds,progress} -> sleeps, optionally a "progress" notification every -every, then replies
//	"cancel"{id} notification aborts an in-flight request.
//
// Usage: brokerstub [-dir ~/.agentyard-spike/agents] [-every 10s] name...
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"agentyard-spike/p4/internal/wire"
)

var (
	every = flag.Duration("every", 10*time.Second, "progress interval for a2a_wait{progress:true}")
	// per-agent counters live in the broker, not the shim: a shim restart loses nothing.
	callsMu sync.Mutex
	calls   = map[string]int64{}
	connSeq atomic.Int64
)

func main() {
	home, _ := os.UserHomeDir()
	dir := flag.String("dir", filepath.Join(home, ".agentyard-spike", "agents"), "socket directory")
	flag.Parse()
	if flag.NArg() == 0 {
		log.Fatal("usage: brokerstub [-dir D] [-every 10s] agent-name...")
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		log.Fatal(err)
	}
	var paths []string
	for _, name := range flag.Args() {
		p := filepath.Join(*dir, name+".sock")
		_ = os.Remove(p) // stale socket from a previous run
		ln, err := net.Listen("unix", p)
		if err != nil {
			log.Fatal(err)
		}
		paths = append(paths, p)
		log.Printf("listening agent=%s %s", name, p)
		go accept(name, ln)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	for _, p := range paths {
		os.Remove(p)
	}
	log.Printf("bye")
}

func accept(agent string, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("agent=%s accept: %v", agent, err)
			return
		}
		go serve(agent, connSeq.Add(1), c)
	}
}

func serve(agent string, cn int64, c net.Conn) {
	defer c.Close()
	log.Printf("agent=%s conn=%d open", agent, cn)
	w := wire.NewWriter(c)
	r := wire.NewReader(c)
	var mu sync.Mutex
	inflight := map[string]context.CancelFunc{}
	ctx, cancelAll := context.WithCancel(context.Background())
	defer cancelAll()
	for {
		m, err := r.Next()
		if err != nil {
			mu.Lock()
			n := len(inflight)
			mu.Unlock()
			log.Printf("agent=%s conn=%d closed (%v); abandoning %d in-flight request(s)", agent, cn, err, n)
			return
		}
		if m.Method == "cancel" && len(m.ID) == 0 {
			var cp wire.Cancel
			_ = json.Unmarshal(m.Params, &cp)
			mu.Lock()
			if f := inflight[string(cp.ID)]; f != nil {
				f()
			}
			mu.Unlock()
			log.Printf("agent=%s conn=%d cancel id=%s", agent, cn, cp.ID)
			continue
		}
		if len(m.ID) == 0 {
			log.Printf("agent=%s conn=%d notification %s ignored", agent, cn, m.Method)
			continue
		}
		rctx, cancel := context.WithCancel(ctx)
		mu.Lock()
		inflight[string(m.ID)] = cancel
		mu.Unlock()
		go func(m wire.Msg) {
			defer func() { mu.Lock(); delete(inflight, string(m.ID)); mu.Unlock(); cancel() }()
			res, rerr := handle(rctx, agent, cn, m, w)
			out := wire.Msg{ID: m.ID}
			if rerr != nil {
				out.Error = &wire.Error{Code: -32000, Message: rerr.Error()}
			} else {
				out.Result = wire.MustJSON(res)
			}
			if err := w.Send(out); err != nil {
				log.Printf("agent=%s conn=%d id=%s reply failed: %v", agent, cn, m.ID, err)
			}
		}(m)
	}
}

func handle(ctx context.Context, agent string, cn int64, m wire.Msg, w *wire.Writer) (any, error) {
	callsMu.Lock()
	if m.Method != "hello" {
		calls[agent]++
	}
	n := calls[agent]
	callsMu.Unlock()
	start := time.Now()
	switch m.Method {
	case "hello": // connection handshake from the shim; tells it who it is
		log.Printf("agent=%s conn=%d id=%s hello %s", agent, cn, m.ID, m.Params)
		return map[string]any{"agent": agent, "server_time": time.Now().Format(time.RFC3339Nano)}, nil
	case "a2a_ping":
		log.Printf("agent=%s conn=%d id=%s a2a_ping", agent, cn, m.ID)
		return map[string]any{"pong": true, "agent": agent, "server_time": time.Now().Format(time.RFC3339Nano), "calls_total": n}, nil
	case "a2a_wait":
		var in struct {
			Seconds  int  `json:"seconds"`
			Progress bool `json:"progress"`
		}
		if err := json.Unmarshal(m.Params, &in); err != nil {
			return nil, err
		}
		log.Printf("agent=%s conn=%d id=%s a2a_wait %ds progress=%v", agent, cn, m.ID, in.Seconds, in.Progress)
		deadline := time.After(time.Duration(in.Seconds) * time.Second)
		var tick <-chan time.Time
		if in.Progress {
			t := time.NewTicker(*every)
			defer t.Stop()
			tick = t.C
		}
		sent := 0
		for {
			select {
			case <-deadline:
				log.Printf("agent=%s conn=%d id=%s a2a_wait done after %s, %d progress sent", agent, cn, m.ID, time.Since(start).Round(time.Millisecond), sent)
				return map[string]any{"agent": agent, "waited_s": time.Since(start).Seconds(), "progress_sent": sent, "server_time": time.Now().Format(time.RFC3339Nano), "calls_total": n}, nil
			case <-tick:
				sent++
				el := time.Since(start).Seconds()
				err := w.Send(wire.Msg{Method: "progress", Params: wire.MustJSON(wire.Progress{
					ID: m.ID, Progress: el, Total: float64(in.Seconds), Message: fmt.Sprintf("waited %.0fs of %ds", el, in.Seconds),
				})})
				if err != nil {
					log.Printf("agent=%s conn=%d id=%s progress send failed: %v", agent, cn, m.ID, err)
				}
			case <-ctx.Done():
				log.Printf("agent=%s conn=%d id=%s a2a_wait aborted after %s (%v)", agent, cn, m.ID, time.Since(start).Round(time.Millisecond), ctx.Err())
				return nil, ctx.Err()
			}
		}
	default:
		return nil, fmt.Errorf("unknown method %q", m.Method)
	}
}
