// Command mockopencode serves internal/harness/mockmodel (opencode reaches
// it as its anthropic provider: providers.anthropic.settings.baseURL =
// http://<addr>/v1) with a script for live opencode tests in any sandbox:
// a task "[a2a · … · task t-N]" is answered with a2a_reply for t-N,
// "ping-one" with "pong one", "peers-please" with an a2a_list_peers call,
// "shell-please" with a shell call (a permission prompt under ask),
// "slow-please" with a wait=true a2a_send_task to -peer, and "brief-please"
// with the system prompt's agentyard brief, if any. Every request is
// logged to -log as JSON lines, with whether its credential was -key
// (never) or -placeholder. It's in testdata so ./... doesn't build it:
// go build ./internal/harness/opencode/testdata/mockopencode.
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
	peer := flag.String("peer", "", "the peer slow-please sends a task to")
	logf := flag.String("log", "", "request log (JSON lines)")
	key := flag.String("key", "", "a key the agent must never send: each request logs whether its credential was it")
	ph := flag.String("placeholder", "", "the placeholder the agent should send: each request logs whether its credential was it")
	flag.Parse()
	turns := []mockmodel.Turn{
		mockmodel.Say("pong one").On("ping-one"),
		mockmodel.Call("a2a_list_peers", map[string]any{}).On("peers-please"),
		mockmodel.Say("peers listed").On("peers-please"),
		mockmodel.Call("shell", map[string]any{"command": "echo hi > ran.txt && ls", "description": "write a file"}).On("shell-please"),
		mockmodel.Say("shell done").On("shell-please"),
	}
	if *peer != "" {
		turns = append(turns,
			mockmodel.Call("a2a_send_task", map[string]any{"peer": *peer, "message": "hello from opencode", "wait": true}).On("slow-please"),
			mockmodel.Say("slow done").On("slow-please"))
	}
	for n := 1; n <= 30; n++ {
		id := fmt.Sprintf("t-%d", n)
		turns = append(turns, mockmodel.Call("a2a_reply", map[string]any{"task_id": id, "summary": "done " + id + " from opencode"}).On("task "+id+"]"))
	}
	s, err := mockmodel.Listen(*addr, mockmodel.Script{Turns: turns, Default: mockmodel.Say("mock reply")})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("mockopencode on %s", s.URL())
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
					b, _ := json.Marshal(map[string]any{"time": r.Time, "api": r.API, "path": r.Path, "turn": r.Turn, "tool": r.ToolCalled,
						"user": r.UserText, "results": r.ToolResults, "tools": r.Tools, "key": *key != "" && r.Auth.Is(*key), "placeholder": *ph != "" && r.Auth.Is(*ph), "auth": r.Auth.Prefix, "auth_header": r.Auth.Header,
						"brief": strings.Contains(string(r.Body), "agentyard brief"), "body_len": len(r.Body)})
					f.Write(append(b, '\n'))
				}
				f.Close()
			}
		}
		seen = len(rs)
	}
}
