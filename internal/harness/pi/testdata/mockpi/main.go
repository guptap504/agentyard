// Command mockpi serves internal/harness/mockmodel's Anthropic API with a
// script for live pi tests (a models.json in the agent's pi dir sets the
// anthropic provider's baseUrl to http://<addr>): a task
// "[a2a · … · task t-N]" is answered with a2a_reply for t-N, "ping-one"
// with "pong one", "peers-please" with an a2a_list_peers call, "bash-please" with a bash
// call (which pi's agentyard extension asks about first), and
// "long-please" with a wait=true a2a_send_task to -peer. Every request is
// logged to -log as JSON lines, with whether it carried the brief and the
// instructions, and whether its credential was -key (never) or
// -placeholder. It's in testdata so ./... doesn't build it:
// go build ./internal/harness/pi/testdata/mockpi.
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
	peer := flag.String("peer", "", "the peer long-please sends a task to")
	logf := flag.String("log", "", "request log (JSON lines)")
	key := flag.String("key", "", "a key the agent must never send: each request logs whether its credential was it")
	ph := flag.String("placeholder", "", "the placeholder the agent should send: each request logs whether its credential was it")
	flag.Parse()
	turns := []mockmodel.Turn{
		mockmodel.Say("pong one").On("ping-one"),
		mockmodel.Call("a2a_list_peers", map[string]any{}).On("peers-please"),
		mockmodel.Say("peers listed").On("peers-please"),
		// A tool that runs: the extension asks first unless permissions: skip.
		mockmodel.Call("bash", map[string]any{"command": "echo ran-by-pi > ran.txt"}).On("bash-please"),
		mockmodel.Say("bash done").On("bash-please"),
	}
	if *peer != "" {
		turns = append(turns, mockmodel.Call("a2a_send_task", map[string]any{"peer": *peer, "message": "hello from pi", "wait": true}).On("long-please"))
	}
	for n := 1; n <= 30; n++ {
		id := fmt.Sprintf("t-%d", n)
		turns = append(turns, mockmodel.Call("a2a_reply", map[string]any{"task_id": id, "summary": "done " + id + " from pi"}).On("task "+id+"]"))
	}
	s, err := mockmodel.Listen(*addr, mockmodel.Script{Turns: turns, Default: mockmodel.Say("mock reply")})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("mockpi on %s", s.URL())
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
						"time": r.Time, "api": r.API, "path": r.Path, "turn": r.Turn, "tool": r.ToolCalled, "user": r.UserText,
						"results": r.ToolResults, "tools": len(r.Tools), "key": *key != "" && r.Auth.Is(*key), "placeholder": *ph != "" && r.Auth.Is(*ph), "auth": r.Auth.Header + " " + r.Auth.Scheme + " " + r.Auth.Prefix,
						"brief": strings.Contains(body, "agentyard brief"), "instructions": strings.Contains(body, "PI-LIVE-INSTRUCTIONS"),
					})
					f.Write(append(b, '\n'))
				}
				f.Close()
			}
		}
		seen = len(rs)
	}
}
