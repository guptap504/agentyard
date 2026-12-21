// Command mockgemini serves internal/harness/mockmodel's Gemini API with a
// script for live agy tests (GOOGLE_GEMINI_BASE_URL=http://<addr>): a task
// "[a2a · … · task t-N]" is answered with a2a_reply for t-N, "ping-one"
// with "pong one", "peers-please" with an a2a_list_peers call, and
// "bg-please" with a wait=true a2a_send_task to -peer (an agy background
// task). Every request is logged to -log as JSON lines, with whether it
// carried agentyard's brief and whether its credential was -key (which
// it never should be) or -placeholder. It's in testdata so ./... doesn't
// build it: go build ./internal/harness/agy/testdata/mockgemini.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/guptap504/agentyard/internal/harness/mockmodel"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8089", "listen address")
	peer := flag.String("peer", "", "the peer bg-please sends a task to")
	logf := flag.String("log", "", "request log (JSON lines)")
	key := flag.String("key", "", "a key the agent must never send: each request logs whether its credential was it")
	ph := flag.String("placeholder", "", "the placeholder the agent should send: each request logs whether its credential was it")
	flag.Parse()
	turns := []mockmodel.Turn{
		mockmodel.Say("pong one").On("ping-one"),
		// agy adds a toolSummary argument to every tool.
		mockmodel.Call("a2a_list_peers", map[string]any{"toolSummary": "peers"}).On("peers-please"),
		mockmodel.Say("peers listed").On("peers-please"),
	}
	if *peer != "" {
		turns = append(turns, mockmodel.Call("a2a_send_task", map[string]any{"toolSummary": "ask peer", "peer": *peer, "message": "hello from agy", "wait": true}).On("bg-please"))
	}
	for n := 1; n <= 30; n++ {
		id := fmt.Sprintf("t-%d", n)
		turns = append(turns, mockmodel.Call("a2a_reply", map[string]any{"toolSummary": "reply", "task_id": id, "summary": "done " + id + " from agy"}).On("task "+id+"]"))
	}
	s, err := mockmodel.Listen(*addr, mockmodel.Script{Turns: turns, Default: mockmodel.Say("mock reply")})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("mockgemini on %s", s.URL())
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	seen := 0
	for {
		select {
		case <-stop:
			s.Close()
			return
		case <-time.After(200 * time.Millisecond):
		}
		rs := s.Requests()
		if *logf != "" && len(rs) > seen {
			f, err := os.OpenFile(*logf, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err == nil {
				for _, r := range rs[seen:] {
					b, _ := json.Marshal(map[string]any{"time": r.Time, "api": r.API, "path": r.Path, "turn": r.Turn, "tool": r.ToolCalled, "user": r.UserText, "results": r.ToolResults, "tools": len(r.Tools), "key": *key != "" && r.Auth.Is(*key), "placeholder": *ph != "" && r.Auth.Is(*ph), "auth": r.Auth.Prefix, "brief": strings.Contains(string(r.Body), "agentyard brief")})
					f.Write(append(b, '\n'))
				}
				f.Close()
			}
		}
		seen = len(rs)
	}
}
