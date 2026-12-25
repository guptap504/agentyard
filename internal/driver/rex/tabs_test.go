package rex

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/driver"
)

// block_created and window_created, as Rex 1.0.1 sends them (an undo sends
// only window_created).
func TestTranslateTabEvents(t *testing.T) {
	d := New(WithRunner(newScript()))
	tr := &sessionTrack{exited: map[string]bool{}}
	var got []driver.Event
	for _, l := range []string{
		sessEv(`{"type":"block_created","payload":{"block_id":"` + blkB + `"}}`),
		sessEv(`{"type":"block_owner_changed","payload":{"block_id":"` + blkB + `","owner":"client:x","reason":"create"}}`),
		sessEv(`{"type":"window_created","payload":{"window_id":"` + winA + `","label":"capt"}}`),
		sessEv(`{"type":"block_created","payload":{}}`),
	} {
		evs, _ := d.translate([]byte(l), tr)
		got = append(got, evs...)
	}
	want := []driver.Event{
		{Kind: driver.EventBlockCreated, SessionID: sid, Block: blkB},
		{Kind: driver.EventWindowCreated, SessionID: sid, Window: winA, Label: "capt"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %s", fmtEvents(got))
	}
}

// process: a plain macOS tab is login(1) with the shell as its foreground;
// a tab with a command runs it as its child; a tab just made has no child.
func TestProcess(t *testing.T) {
	for _, c := range []struct {
		name, out string
		want      driver.Proc
	}{
		{"plain mac tab", `{"last_exit":null,"child":{"pid":1,"name":"login","path":"/usr/bin/login","argv0":"login"},"foreground":{"pid":2,"name":"fish","argv0":"-fish"}}`, driver.Proc{Started: true, Program: "login", PID: 1, Shell: true, Foreground: "fish", ForegroundSelf: true}},
		{"vim in a linux tab", `{"last_exit":null,"child":{"pid":1,"name":"bash","path":"/bin/bash","argv0":"-bash"},"foreground":{"pid":3,"name":"nvim","argv0":"nvim"},"ancestors":[{"pid":1,"name":"bash","argv0":"-bash"}]}`, driver.Proc{Started: true, Program: "bash", PID: 1, Shell: true, Foreground: "nvim"}},
		{"a VM shell", `{"last_exit":null,"child":{"pid":5,"name":"smolvm","argv0":"smolvm"},"foreground":{"pid":5,"name":"smolvm","argv0":"smolvm"}}`, driver.Proc{Started: true, Program: "smolvm", PID: 5, Foreground: "smolvm", ForegroundSelf: true}},
		{"plain linux tab", `{"last_exit":null,"child":{"pid":1,"name":"bash","path":"/bin/bash","argv0":"-bash"}}`, driver.Proc{Started: true, Program: "bash", PID: 1, Shell: true}},
		{"command", `{"last_exit":null,"child":{"pid":1,"name":"smolvm","path":"/opt/homebrew/bin/smolvm","argv0":"smolvm"}}`, driver.Proc{Started: true, Program: "smolvm", PID: 1}},
		{"starting", `{"last_exit":null,"child":null}`, driver.Proc{}},
		{"exited", `{"last_exit":{"exit_code":0},"child":null}`, driver.Proc{Exited: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newScript()
			s.answer("block.method", c.out)
			p, err := New(WithRunner(s)).Process(context.Background(), sid, blkA)
			if err != nil || p != c.want {
				t.Fatalf("Process = %+v, %v; want %+v", p, err, c.want)
			}
			var req map[string]any
			json.Unmarshal(s.stdins["block.method"], &req)
			if req["method"] != "process" || req["block_id"] != blkA || req["session_id"] != sid {
				t.Errorf("request %v", req)
			}
		})
	}
}

func TestLayout(t *testing.T) {
	s := newScript()
	s.answer("session.view", `{"windows":[{"window_id":"w1","label":"agent","layers":[{"blocks":[{"block_id":"b1"}]}]},{"window_id":"w2","label":"shell","layers":[{"blocks":[{"block_id":"b2"},{"block_id":"b3"}]},{"blocks":[{"block_id":"b4"}]}]}]}`)
	ws, err := New(WithRunner(s)).Layout(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 || ws[0].Label != "agent" || !slices.Equal(ws[1].Blocks, []string{"b2", "b3", "b4"}) {
		t.Fatalf("layout = %+v", ws)
	}
}

// ReplaceBlock: a split anchored on the block, with the command, then
// block.close of the old block.
func TestReplaceBlock(t *testing.T) {
	s := newScript()
	s.answer("session.new_split", `{"window_id":"`+winA+`","block_ids":["`+blkB+`"],"revision":3}`)
	s.answer("block.close", `{}`)
	s.answer("server.status", `{"instance_id":"`+inst1+`"}`)
	d := New(WithRunner(s))
	b, err := d.ReplaceBlock(context.Background(), sid, blkA, []string{"smolvm", "machine", "exec", "-it"}, "shell", true)
	if err != nil || b.ID != blkB || b.SessionID != sid || b.Instance != inst1 {
		t.Fatalf("ReplaceBlock = %+v, %v", b, err)
	}
	var split map[string]any
	json.Unmarshal(s.stdins["session.new_split"], &split)
	j, _ := json.Marshal(split)
	for _, want := range []string{`"anchor_id":"` + blkA + `"`, `"focus":true`, `"flavor":"com.superlogical.terminal.shell"`, `"command":["smolvm","machine","exec","-it"]`, `"label":"shell"`} {
		if !strings.Contains(string(j), want) {
			t.Errorf("new_split %s: no %s", j, want)
		}
	}
	var cl map[string]any
	json.Unmarshal(s.stdins["block.close"], &cl)
	if cl["block_id"] != blkA {
		t.Errorf("closed %v", cl)
	}
	var order []string
	for _, c := range s.calls {
		if i := slices.Index(c, "call"); i >= 0 {
			order = append(order, c[i+1])
		}
	}
	if i, k := slices.Index(order, "session.new_split"), slices.Index(order, "block.close"); i < 0 || k < i {
		t.Errorf("calls %q", order)
	}
	if _, err := d.ReplaceBlock(context.Background(), sid, blkA, nil, "", false); err == nil {
		t.Error("replaced with nothing")
	}
}
