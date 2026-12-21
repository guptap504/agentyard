// Command mockcodex serves internal/harness/mockmodel's OpenAI Responses
// API (WebSocket and HTTPS) with a script for live Codex tests: point
// Codex at it with openai_base_url = "http://<addr>/v1" in the agent's
// config.toml (agentyard's merge keeps it). A task "[a2a · … · task t-N]"
// is answered with a2a_reply for t-N, "ping-one" with "pong one",
// "peers-please" with an a2a_list_peers call, and "long-please" with a
// wait=true a2a_send_task to -peer. Every request is logged to -log as
// JSON lines: the auth header's first characters only, and whether the
// request carried agentyard's brief and -mark, and whether its
// credential was -key (never) or -placeholder. It's in testdata so ./...
// doesn't build it: go build ./internal/harness/codex/testdata/mockcodex.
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
	addr := flag.String("addr", "127.0.0.1:18431", "listen address")
	peer := flag.String("peer", "", "the peer long-please sends a task to")
	mark := flag.String("mark", "AGENTYARD-IT-INSTRUCTIONS", "text the spec's instructions carry")
	logf := flag.String("log", "", "request log (JSON lines)")
	key := flag.String("key", "", "a key the agent must never send: each request logs whether its credential was it")
	ph := flag.String("placeholder", "", "the placeholder the agent should send: each request logs whether its credential was it")
	flag.Parse()
	turns := []mockmodel.Turn{
		mockmodel.Say("pong one").On("ping-one"),
		mockmodel.Call("a2a_list_peers", nil).On("peers-please"),
		mockmodel.Say("peers listed").On("peers-please"),
	}
	if *peer != "" {
		turns = append(turns,
			mockmodel.Call("a2a_send_task", map[string]any{"peer": *peer, "message": "hello from codex", "wait": true}).On("long-please"),
			mockmodel.Say("long done").On("long-please"))
	}
	for n := 1; n <= 30; n++ {
		id := fmt.Sprintf("t-%d", n)
		turns = append(turns,
			mockmodel.Call("a2a_reply", map[string]any{"task_id": id, "summary": "done " + id + " from codex"}).On("task "+id+"]"),
			mockmodel.Say("replied "+id).On("task "+id+"]"))
	}
	s, err := mockmodel.Listen(*addr, mockmodel.Script{Turns: turns, Default: mockmodel.Say("mock reply"), WebSocket: true})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("mockcodex on %s", s.URL())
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
					body := string(r.Body)
					b, _ := json.Marshal(map[string]any{
						"time": r.Time, "api": r.API, "path": r.Path, "ws": r.WebSocket, "turn": r.Turn, "tool": r.ToolCalled,
						"user": r.UserText, "results": r.ToolResults, "tools": len(r.Tools), "key": *key != "" && r.Auth.Is(*key), "placeholder": *ph != "" && r.Auth.Is(*ph), "auth": r.Auth.Prefix,
						"brief": strings.Contains(body, "agentyard brief"), "mark": strings.Contains(body, *mark),
					})
					f.Write(append(b, '\n'))
				}
				f.Close()
			}
		}
		seen = len(rs)
	}
}
