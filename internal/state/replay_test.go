package state

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Fixtures are trimmed excerpts of real recorded sessions (P3 part 2 and the
// walking skeleton), one agent each, in receive order. Lines:
//
//	{"comment": "..."}                                  first line: the scenario
//	{"t","event":"<Hook>","input":{...},"replayed"?}    a hook (input trimmed to what the rules read)
//	{"t","event":"osc7501","input":{"state","msg"}}     Claude's OSC 7501 root record
//	{"t","event":"child_exited|spawned|building|broker_restart","synthetic":true}
//	{"t","event":"screen","box":"empty|text|none","synthetic":true}
//	{"t","check":"<state>"}                             assert State(t)
//	{"t","check_stable_idle":bool}                      assert StableIdle(t)
//	{"t","check_session":"<prefix>"}                    assert SessionID()
//
// Synthetic lines stand in for signals the recordings don't have (Rex
// events, broker actions, screen samples taken from the run notes).
type fixtureLine struct {
	Comment     string          `json:"comment"`
	T           time.Time       `json:"t"`
	Event       string          `json:"event"`
	Input       json.RawMessage `json:"input"`
	Box         string          `json:"box"`
	Check       *State          `json:"check"`
	CheckStable *bool           `json:"check_stable_idle"`
	CheckSess   *string         `json:"check_session"`
}

var fixtures = []struct{ file, covers string }{
	{"p3a-permissions.jsonl", "PermissionRequest→blocked, late Notification, PostToolUse after approve, deny/Esc→Interrupt→idle, AskUserQuestion, Esc/Ctrl-C mid-answer"},
	{"p3a-restart-compact-clear.jsonl", "broker restart→unknown, spooled replay, SessionEnd→stopped, resume, manual /compact, SubagentStop ignored, /clear keeps idle and changes session_id"},
	{"p3a-error-vmstop.jsonl", "StopFailure→error and recovery, idle_prompt, Esc during a tool, VM stop (child_exited, no hook)→stopped, spawned→starting, resume"},
	{"p3b-subagent.jsonl", "starting→SessionStart, AskUserQuestion, subagent hooks with agent_id ignored, Stop with background_tasks→waiting, self-started turn"},
	{"run2-frontend-background.jsonl", "OSC interleaving at turn boundaries, background MCP task: waiting while OSC says working, stable idle only 2 s after OSC done"},
	{"run3-frontend-selfturn.jsonl", "Stop with background_tasks==[] then a self-started turn 26 ms later: never stable idle"},
	{"run4-frontend-human.jsonl", "OSC idle at start, waiting, unsent human text in the box blocks stable idle until the box is empty"},
	{"run5-frontend-stable.jsonl", "stable-idle timing of the held typed reply (2 s after hook Stop + OSC done)"},
}

func TestReplayFixtures(t *testing.T) {
	for _, fx := range fixtures {
		t.Run(fx.file, func(t *testing.T) {
			f, err := os.Open(filepath.Join("testdata", fx.file))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			m := New()
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			n, checks := 0, 0
			for sc.Scan() {
				n++
				var l fixtureLine
				if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
					t.Fatalf("line %d: %v", n, err)
				}
				if l.Comment != "" {
					continue
				}
				switch {
				case l.Check != nil:
					checks++
					if got := m.State(l.T); got != *l.Check {
						t.Errorf("line %d (%s): State = %s, want %s (hook=%s osc=%s last=%s)",
							n, l.T.Format("15:04:05.000000"), got, *l.Check, m.hook, m.osc, m.lastEvent)
					}
				case l.CheckStable != nil:
					checks++
					if got := m.StableIdle(l.T); got != *l.CheckStable {
						t.Errorf("line %d (%s): StableIdle = %v, want %v (state=%s)",
							n, l.T.Format("15:04:05.000000"), got, *l.CheckStable, m.State(l.T))
					}
				case l.CheckSess != nil:
					checks++
					if got := m.SessionID(); got != *l.CheckSess {
						t.Errorf("line %d: SessionID = %q, want %q", n, got, *l.CheckSess)
					}
				default:
					m.Apply(toSignal(t, n, l))
				}
			}
			if err := sc.Err(); err != nil {
				t.Fatal(err)
			}
			if checks == 0 {
				t.Fatal("fixture has no checks")
			}
		})
	}
}

func toSignal(t *testing.T, n int, l fixtureLine) Signal {
	t.Helper()
	switch l.Event {
	case "osc7501":
		var o struct{ State, Kind, Msg string }
		if err := json.Unmarshal(l.Input, &o); err != nil {
			t.Fatalf("line %d: osc: %v", n, err)
		}
		return OSC{State: o.State, Kind: o.Kind, Msg: o.Msg, At: l.T}
	case "child_exited":
		return ChildExited{At: l.T}
	case "spawned":
		return Spawned{At: l.T}
	case "building":
		return BuildStarted{At: l.T}
	case "broker_restart":
		return BrokerRestart{At: l.T}
	case "screen":
		boxes := map[string]Box{"empty": BoxEmpty, "text": BoxText, "none": BoxNone}
		b, ok := boxes[l.Box]
		if !ok {
			t.Fatalf("line %d: unknown box %q", n, l.Box)
		}
		return Screen{Box: b, At: l.T}
	case "":
		t.Fatalf("line %d: no event", n)
	}
	return Hook{Event: l.Event, Input: l.Input, At: l.T}
}
