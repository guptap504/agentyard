package state

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

var t0 = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

// step is one signal at an offset in ms from t0.
type step struct {
	ms  int
	sig func(time.Time) Signal
}

func hk(event, input string) func(time.Time) Signal {
	return func(t time.Time) Signal { return Hook{Event: event, Input: json.RawMessage(input), At: t} }
}
func detached(event, session string) func(time.Time) Signal {
	return func(t time.Time) Signal {
		evs := harness.OldDialect(event, json.RawMessage(`{"source":"fork","session_id":"`+session+`"}`))
		evs[0].Detached = true
		return Event{Event: evs[0], At: t}
	}
}
func osc(s string) func(time.Time) Signal {
	return func(t time.Time) Signal { return OSC{State: s, At: t} }
}
func oscAuth(t time.Time) Signal  { return OSC{State: "blocked", Kind: "auth", At: t} }
func answered(t time.Time) Signal { return Answered{At: t} }
func exited(t time.Time) Signal   { return ChildExited{At: t} }
func spawned(t time.Time) Signal  { return Spawned{At: t} }
func build(t time.Time) Signal    { return BuildStarted{At: t} }
func restart(t time.Time) Signal  { return BrokerRestart{At: t} }

func run(steps []step) *Machine {
	m := New()
	for _, s := range steps {
		m.Apply(s.sig(at(s.ms)))
	}
	return m
}

var (
	start   = step{0, hk("SessionStart", `{"source":"startup","session_id":"s1"}`)}
	prompt  = func(ms int) step { return step{ms, hk("UserPromptSubmit", `{}`)} }
	stopped = func(ms int) step { return step{ms, hk("Stop", `{"background_tasks":[]}`)} }
)

func TestStateRules(t *testing.T) {
	cases := []struct {
		name  string
		steps []step
		ms    int // evaluate at
		want  State
	}{
		// PLAN §3: after a broker restart (or a fresh machine), unknown until the next hook
		{"fresh machine", nil, 0, Unknown},
		// no hook since the broker (re)started: Claude's own status, read
		// at adoption, says; nothing at all is unknown
		{"OSC alone says (adopted)", []step{{0, osc("working")}}, 1000, Working},
		// Claude Code's background sessions have the agent's hooks too: the
		// window's own status is the agent's state
		{"a background session works", []step{start, {5, osc("idle")}, {10, detached("PreToolUse", "s2")}}, 5000, Idle},
		{"a background session ends its turn", []step{start, {5, osc("idle")}, prompt(10), {20, osc("working")}, {30, detached("Stop", "s2")}}, 5000, Working},
		{"a background session ends", []step{start, {5, osc("idle")}, {10, detached("SessionEnd", "s2")}}, 5000, Idle},
		{"a background session, and the window asks", []step{start, {5, osc("idle")}, prompt(10), {15, osc("working")}, {20, hk("PermissionRequest", `{}`)}, {30, detached("PreToolUse", "s2")}}, 40, Blocked},
		{"mid-turn to the background, a new one at its prompt", []step{start, {5, osc("idle")}, prompt(10), {20, osc("working")}, {30, detached("SessionStart", "s2")}, {40, osc("idle")}, {50, detached("PreToolUse", "s2")}}, 5000, Idle},
		{"to the background, and the window shows it", []step{start, {5, osc("idle")}, {30, detached("SessionStart", "s2")}, {40, osc("working")}, {50, detached("PreToolUse", "s2")}}, 5000, Working},
		{"a background session while it starts", []step{{0, spawned}, {10, detached("SessionStart", "s2")}}, 20, Starting},

		{"broker restart forgets", []step{start, prompt(10), {20, restart}}, 1000, Unknown},
		{"broker restart then OSC", []step{start, {20, restart}, {30, osc("idle")}}, 1000, Idle},
		{"broker restart then OSC blocked", []step{start, {20, restart}, {30, osc("blocked")}}, 1000, Blocked},
		{"broker restart then OSC cleared", []step{start, {20, restart}, {30, osc("idle")}, {40, osc("clear")}}, 1000, Unknown},
		{"broker restart then hook", []step{start, {20, restart}, prompt(30)}, 1000, Working},

		// hook map (P3 part 2 table)
		{"SessionStart startup", []step{start}, 10, Idle},
		{"SessionStart resume", []step{{0, hk("SessionStart", `{"source":"resume"}`)}}, 10, Idle},
		{"SessionStart compact mid-turn", []step{start, prompt(10), {20, hk("SessionStart", `{"source":"compact"}`)}}, 30, Working},
		{"UserPromptSubmit", []step{start, prompt(10)}, 20, Working},
		{"PreToolUse", []step{start, {10, hk("PreToolUse", `{}`)}}, 20, Working},
		{"PostToolUseFailure", []step{start, {10, hk("PostToolUseFailure", `{}`)}}, 20, Working},
		{"PostToolBatch", []step{start, {10, hk("PostToolBatch", `{}`)}}, 20, Working},
		{"PermissionDenied", []step{start, {10, hk("PermissionDenied", `{}`)}}, 20, Working},
		{"ElicitationResult", []step{start, {10, hk("ElicitationResult", `{}`)}}, 20, Working},
		{"PermissionRequest", []step{start, prompt(10), {20, hk("PermissionRequest", `{"tool_name":"Bash"}`)}}, 30, Blocked},
		{"AskUserQuestion is a PermissionRequest", []step{start, prompt(10), {20, hk("PermissionRequest", `{"tool_name":"AskUserQuestion"}`)}}, 30, Blocked},
		{"Elicitation", []step{start, prompt(10), {20, hk("Elicitation", `{}`)}}, 30, Blocked},
		{"PostToolUse after approval", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)}, {5000, hk("PostToolUse", `{}`)}}, 5010, Working},
		{"Notification permission_prompt as backup", []step{start, prompt(10), {6000, hk("Notification", `{"notification_type":"permission_prompt"}`)}}, 6010, Blocked},
		{"late permission_prompt after deny doesn't re-block", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)},
			{3000, hk("Interrupt", `{"reason":"permission_denied"}`)}, {6020, hk("Notification", `{"notification_type":"permission_prompt"}`)}}, 6030, Idle},
		{"agent_needs_input", []step{start, prompt(10), {20, hk("Notification", `{"notification_type":"agent_needs_input"}`)}}, 30, Blocked},
		{"idle_prompt", []step{start, prompt(10), stopped(20), {60020, hk("Notification", `{"notification_type":"idle_prompt"}`)}}, 60030, Idle},
		{"idle_prompt keeps waiting", []step{start, prompt(10), {20, hk("Stop", `{"background_tasks":[{"type":"subagent"}]}`)},
			{60020, hk("Notification", `{"notification_type":"idle_prompt"}`)}}, 60030, Waiting},
		{"Stop", []step{start, prompt(10), stopped(20)}, 30, Idle},
		{"Stop with background_tasks", []step{start, prompt(10), {20, hk("Stop", `{"background_tasks":[{"type":"subagent","status":"running"}]}`)}}, 30, Waiting},
		{"Stop with session_crons", []step{start, prompt(10), {20, hk("Stop", `{"background_tasks":[],"session_crons":[{}]}`)}}, 30, Waiting},
		{"Interrupt (Esc, Ctrl-C, deny)", []step{start, prompt(10), {20, hk("Interrupt", `{"reason":"stop"}`)}}, 30, Idle},
		{"StopFailure", []step{start, prompt(10), {20, hk("StopFailure", `{"error":"server_error"}`)}}, 30, Error},
		{"next prompt clears error", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, prompt(40)}, 50, Working},
		{"PreCompact manual", []step{start, {10, hk("PreCompact", `{"trigger":"manual"}`)}}, 20, Working},
		{"PostCompact manual", []step{start, {10, hk("PreCompact", `{"trigger":"manual"}`)}, {20, hk("PostCompact", `{"trigger":"manual"}`)}}, 30, Idle},
		{"PreCompact auto changes nothing", []step{start, {10, hk("PreCompact", `{"trigger":"auto"}`)}}, 20, Idle},
		{"SessionEnd", []step{start, {10, hk("SessionEnd", `{"reason":"prompt_input_exit"}`)}}, 20, Stopped},
		{"SessionEnd clear is followed by SessionStart", []step{start, {10, hk("SessionEnd", `{"reason":"clear"}`)}}, 20, Idle},
		{"SessionEnd resume ignored", []step{start, {10, hk("SessionEnd", `{"reason":"resume"}`)}}, 20, Idle},
		{"unknown event", []step{start, {10, hk("FileChanged", `{}`)}}, 20, Idle},
		{"non-object input still applies", []step{start, {10, hk("UserPromptSubmit", `"not json stdin"`)}}, 20, Working},

		// Rule 0: subagent hooks carry agent_id and don't change the main state
		{"subagent Stop ignored", []step{start, prompt(10), {20, hk("Stop", `{"agent_id":"a1"}`)}}, 30, Working},
		{"subagent PreToolUse while waiting", []step{start, prompt(10), {20, hk("Stop", `{"background_tasks":[{}]}`)},
			{30, hk("PreToolUse", `{"agent_id":"a1","tool_name":"SubagentHandback"}`)}}, 40, Waiting},
		{"subagent PermissionRequest ignored", []step{start, prompt(10), {20, hk("PermissionRequest", `{"agent_id":"a1"}`)}}, 30, Working},

		// Rex child_exited and broker phases
		{"child_exited mid-turn", []step{start, prompt(10), {3000, exited}}, 3010, Stopped},
		{"relaunch after exit", []step{start, prompt(10), {3000, exited}, {9000, hk("SessionStart", `{"source":"resume"}`)}}, 9010, Idle},
		{"building", []step{{0, build}}, 10, Building},
		{"starting", []step{{0, build}, {60000, spawned}}, 60010, Starting},
		{"starting ends at SessionStart", []step{{0, spawned}, {5000, hk("SessionStart", `{"source":"startup"}`)}}, 5010, Idle},
		{"exit while starting", []step{{0, spawned}, {2000, exited}}, 2010, Stopped},
		{"spawn after a stop", []step{start, {10, hk("SessionEnd", `{"reason":"other"}`)}, {20, spawned}}, 30, Starting},

		// start timers (PLAN §8: the broker's): a start is late at 15 s
		// without SessionStart, and an error at 60 s; then the harness's
		// signals alone, whatever its screen shows
		{"still starting at 9.9 s", []step{{0, spawned}}, 9900, Starting},
		{"no SessionStart in 15 s → still starting (late)", []step{{0, spawned}}, 15000, Starting},
		{"no SessionStart in 60 s → error", []step{{0, spawned}}, 60000, Error},
		{"14 s without one is still starting (the login shell may take 5)", []step{{0, spawned}}, 14000, Starting},
		{"late SessionStart clears the start error", []step{{0, spawned}, {12000, hk("SessionStart", `{"source":"startup"}`)}}, 20000, Idle},
		{"building has no start timeout", []step{{0, build}}, 90000, Building},
		{"idle long after SessionStart: no screen check", []step{{0, spawned}, {2000, hk("SessionStart", `{"source":"startup"}`)}}, 60000, Idle},
		{"a prompt taken after SessionStart", []step{{0, spawned}, {2000, hk("SessionStart", `{"source":"startup"}`)}, prompt(2100)}, 8000, Working},
		{"/clear after a start stays idle", []step{{0, spawned}, {2000, hk("SessionStart", `{"source":"startup"}`)},
			{9000, hk("SessionStart", `{"source":"clear"}`)}}, 20000, Idle},
		{"exit after a start", []step{{0, spawned}, {2000, hk("SessionStart", `{"source":"startup"}`)}, {3000, exited}}, 9000, Stopped},
		// a harness whose status says it's up (Codex): idle at once
		{"a status's SessionStart is idle", []step{{0, spawned}, {3000, hk("SessionStart", `{"source":"osc"}`)}, {3000, osc("idle")}}, 60000, Idle},

		// combining with OSC (PLAN §3 rules, skeleton surprise 10)
		{"no OSC: hook alone", []step{start, prompt(10)}, 5000, Working},
		{"agree working", []step{start, {10, osc("working")}, prompt(15)}, 5000, Working},
		{"OSC first within window", []step{start, {10, osc("working")}}, 15, Working},
		{"OSC working without a hook, past window (a command typed with !)", []step{start, {10, osc("working")}}, 300, Working},
		{"and idle again after it", []step{start, {10, osc("working")}, {5000, osc("idle")}}, 6000, Idle},
		{"Stop before OSC done, within window", []step{start, {10, osc("working")}, prompt(15), stopped(1000)}, 1005, Idle},
		{"Stop then OSC done", []step{start, {10, osc("working")}, prompt(15), stopped(1000), {1010, osc("done")}}, 5000, Idle},
		// Claude 2.1.351 refused with a 401: its status asks for a login 15 ms later
		{"a refused turn, a minute later: at its prompt", []step{start, {5, osc("working")}, prompt(15), {1000, hk("StopFailure", `{}`)}, {1015, osc("idle")}}, 61100, Idle},
		{"a refused turn, not yet a minute", []step{start, {5, osc("working")}, prompt(15), {1000, hk("StopFailure", `{}`)}, {1015, osc("idle")}}, 60000, Error},
		{"only its status says error", []step{start, prompt(10), {3000, osc("error")}}, 62000, Error},
		{"only its status says error, a minute later", []step{start, prompt(10), {3000, osc("error")}}, 63100, Idle},
		{"signed in again", []step{start, prompt(15), {1000, hk("StopFailure", `{"error":"authentication_failed"}`)}, {1015, oscAuth}, {61000, hk("Notification", `{"notification_type":"idle_prompt"}`)}, {70000, osc("idle")}}, 75000, Idle},
		{"Esc on a dialog: no hook, OSC idle", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)}, {25, osc("blocked")}, {3000, osc("idle")}}, 3300, Idle},
		{"status error mid-turn with no hook", []step{start, {5, osc("working")}, prompt(10), {3000, osc("error")}}, 9000, Error},
		{"status error with no prompt hook at all", []step{start, {5, osc("idle")}, {3000, osc("error")}}, 9000, Error},
		{"next prompt clears a status error", []step{start, prompt(10), {3000, osc("error")}, prompt(9000), {9010, osc("working")}}, 12000, Working},
		{"Esc mid-turn with no hook", []step{start, {5, osc("working")}, prompt(10), {3000, osc("idle")}}, 3300, Idle},
		// Claude's status says blocked only ~6 s after PermissionRequest
		// (seen live: "blocked", then "unknown" 0.3 s in, then "blocked"
		// again, each prompt): blocked meanwhile, until a hook, the status,
		// or your keys in its window (Answered) say otherwise.
		{"OSC lags a prompt: still blocked", []step{start, {5, osc("working")}, prompt(10), {20, hk("PermissionRequest", `{}`)}}, 3000, Blocked},
		{"OSC lags a prompt: your keys answer it", []step{start, {5, osc("working")}, prompt(10), {20, hk("PermissionRequest", `{}`)}, {1500, answered}}, 60000, Working},
		{"OSC lags a prompt: keys that didn't, then OSC blocked", []step{start, {5, osc("working")}, prompt(10), {20, hk("PermissionRequest", `{}`)}, {1500, answered}, {6000, osc("blocked")}}, 6300, Unknown},
		{"OSC lags a prompt: answered, then the tool ends", []step{start, {5, osc("working")}, prompt(10), {20, hk("PermissionRequest", `{}`)}, {1500, answered}, {9000, hk("PostToolUse", `{}`)}}, 9300, Working},
		{"OSC lags a prompt: then OSC blocked", []step{start, {5, osc("working")}, prompt(10), {20, hk("PermissionRequest", `{}`)}, {6000, osc("blocked")}}, 6300, Blocked},
		{"approval: OSC working while hook blocked", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)}, {25, osc("blocked")}, {3000, osc("working")}}, 3300, Working},
		{"hook newer than OSC disagreeing → hold", []step{start, {10, osc("idle")}, prompt(20)}, 400, Unknown},
		// Claude 2.1.351's "Make auto mode your default permission mode?", as
		// it came: 350 ms after SessionStart, with no hook.
		{"a question at its first start", []step{start, {350, osc("blocked")}}, 700, Blocked},
		{"a question at its first start, answered", []step{start, {350, osc("blocked")}, {9000, osc("idle")}}, 9300, Idle},
		{"a question at its prompt, after a turn", []step{start, prompt(10), {20, osc("working")}, {500, hk("Stop", `{}`)}, {505, osc("idle")}, {9000, osc("blocked")}}, 9300, Blocked},
		{"a prompt's status left over after its denial → hold", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)}, {25, osc("blocked")}, {3000, hk("Stop", `{}`)}}, 3300, Unknown},
		{"OSC blocked, hook working → hold", []step{start, {5, osc("working")}, prompt(10), {3000, osc("blocked")}}, 3300, Unknown},
		{"waiting agrees with OSC working", []step{start, {5, osc("working")}, prompt(10), {20, hk("Stop", `{"background_tasks":[{}]}`)}}, 5000, Waiting},
		{"waiting agrees with OSC done", []step{start, prompt(10), {20, hk("Stop", `{"background_tasks":[{}]}`)}, {30, osc("done")}}, 5000, Waiting},
		{"error agrees with OSC done", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, {30, osc("done")}}, 5000, Error},
		{"error agrees with OSC error", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, {30, osc("error")}}, 5000, Error},
		{"a refused turn is over when the idle note comes, though its status shows it", []step{start, prompt(10), {15, osc("working")}, {20, osc("error")}, {300, hk("StopFailure", `{"error":"unknown"}`)}, {60300, hk("Notification", `{"notification_type":"idle_prompt"}`)}}, 60400, Idle},
		{"and a minute on", []step{start, prompt(10), {15, osc("working")}, {20, osc("error")}, {300, hk("StopFailure", `{"error":"unknown"}`)}, {60300, hk("Notification", `{"notification_type":"idle_prompt"}`)}}, 90000, Idle},
		{"the same with the idle note alone, adopted after it failed", []step{start, {20, restart}, {30, osc("error")}, {50000, hk("Notification", `{"notification_type":"idle_prompt"}`)}}, 90000, Idle},
		{"its next turn takes it out of the error", []step{start, prompt(10), {20, osc("error")}, {300, hk("StopFailure", `{}`)}, {60300, hk("Notification", `{"notification_type":"idle_prompt"}`)}, prompt(70000), {70010, osc("working")}, stopped(71000), {71010, osc("idle")}}, 75000, Idle},
		{"login refused: error agrees with OSC blocked (auth)", []step{start, prompt(10), {15, osc("working")}, {20, oscAuth}, {300, hk("StopFailure", `{"error":"authentication_failed"}`)}}, 5000, Error},
		{"login refused, a minute on", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, {30, oscAuth}, {60000, hk("Notification", `{"notification_type":"idle_prompt"}`)}}, 65000, Blocked},
		{"login mended", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, {30, oscAuth}, prompt(60000), {60010, osc("working")}}, 65000, Working},
		{"error, then a question → hold", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, {30, osc("blocked")}}, 5000, Unknown},
		{"SessionEnd wins over OSC", []step{start, {5, osc("working")}, {10, hk("SessionEnd", `{"reason":"prompt_input_exit"}`)}}, 5000, Stopped},
		{"OSC clear: hook alone again", []step{start, {5, osc("working")}, {10, osc("clear")}}, 5000, Idle},
		{"OSC idle agrees at start", []step{start, {50, osc("idle")}}, 5000, Idle},

		// your keys only ever answer a prompt the status doesn't show yet
		{"keys at idle change nothing", []step{start, {100, answered}}, 5000, Idle},
		{"keys on a prompt the status shows change nothing", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)}, {25, osc("blocked")}, {1000, answered}}, 5000, Blocked},
		{"keys on a prompt with no status change nothing", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)}, {1000, answered}}, 5000, Blocked},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := run(c.steps).State(at(c.ms)); got != c.want {
				t.Fatalf("State = %s, want %s", got, c.want)
			}
		})
	}
}

func TestReason(t *testing.T) {
	cases := []struct {
		name  string
		steps []step
		ms    int
		want  Reason
	}{
		{"fresh", nil, 0, ReasonBrokerRestart},
		{"after a broker restart", []step{start, {10, restart}}, 1000, ReasonBrokerRestart},
		{"disagreeing signals", []step{start, {10, osc("idle")}, prompt(20)}, 400, ReasonSignalsDisagree},
		{"a late start is still starting", []step{{0, spawned}}, 15000, ReasonNone},
		{"start timeout", []step{{0, spawned}}, 60000, ReasonStartTimeout},
		{"idle after a start has no reason", []step{{0, spawned}, {2000, hk("SessionStart", `{}`)}}, 7000, ReasonNone},
		{"plain idle", []step{start}, 1000, ReasonNone},
		{"a prompt Claude's status doesn't show yet has no reason", []step{start, {5, osc("working")}, prompt(10), {20, hk("PermissionRequest", `{}`)}}, 1200, ReasonNone},
		{"blocked by a hook has no reason", []step{start, prompt(10), {20, hk("PermissionRequest", `{}`)}}, 30, ReasonNone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := run(c.steps).Reason(at(c.ms)); got != c.want {
				t.Fatalf("Reason = %q, want %q", got, c.want)
			}
		})
	}
}

func TestStableIdle(t *testing.T) {
	turn := []step{start, {5, osc("working")}, prompt(10), stopped(1000), {1010, osc("done")}}
	with := func(extra ...step) []step { return append(append([]step(nil), turn...), extra...) }
	cases := []struct {
		name  string
		steps []step
		ms    int
		want  bool
	}{
		{"under 2 s", turn, 2900, false},
		{"2 s after the later of Stop and OSC done", turn, 3010, true},
		{"no OSC: 2 s after Stop", []step{start, prompt(10), stopped(1000)}, 3000, true},
		{"repeated OSC done doesn't restart the clock", with(step{2500, osc("done")}), 3010, true},
		{"OSC working msg updates don't restart the clock",
			[]step{start, {5, osc("working")}, prompt(10), {500, func(t time.Time) Signal { return OSC{State: "working", Msg: "Writing main.go", At: t} }}, stopped(1000), {1010, osc("done")}}, 3010, true},
		{"waiting is never stable", []step{start, prompt(10), {20, hk("Stop", `{"background_tasks":[{}]}`)}}, 10000, false},
		{"self-started turn right after Stop", with(prompt(1026)), 3100, false},
		{"Stop then OSC still working past the window", []step{start, {5, osc("working")}, prompt(10), stopped(1000)}, 5000, false},
		{"error is not idle", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}}, 10000, false},
		{"idle a while after an error its status keeps", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, {25, osc("error")}, {60000, hk("Notification", `{"notification_type":"idle_prompt"}`)}}, 63000, true},
		{"over an error of a minute ago", []step{start, prompt(10), {20, hk("StopFailure", `{}`)}, {25, osc("idle")}}, 61000, true},
		{"unknown after restart", with(step{4000, restart}), 10000, false},
		// adopted after a restart, Claude's status read then: it stands for the hooks
		{"adopted idle, 2 s later", with(step{4000, restart}, step{4010, osc("idle")}), 6010, true},
		{"adopted idle, under 2 s", with(step{4000, restart}, step{4010, osc("idle")}), 5000, false},
		{"adopted working", with(step{4000, restart}, step{4010, osc("working")}), 10000, false},
		{"relaunch: SessionStart restarts the clock", []step{start, {3000, exited}, {9000, hk("SessionStart", `{"source":"resume"}`)}}, 10000, false},
		{"relaunch, 2 s later", []step{start, {3000, exited}, {9000, hk("SessionStart", `{"source":"resume"}`)}}, 11000, true},
		{"Interrupt then 2 s", []step{start, prompt(10), {20, hk("Interrupt", `{}`)}}, 2020, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := run(c.steps).StableIdle(at(c.ms)); got != c.want {
				t.Fatalf("StableIdle = %v, want %v", got, c.want)
			}
		})
	}
}

func TestAccessors(t *testing.T) {
	m := run([]step{
		start,
		{5, func(t time.Time) Signal { return OSC{State: "working", Msg: "Running tests", At: t} }},
		prompt(10),
		{20, hk("Stop", `{"background_tasks":[{"type":"subagent"},{"type":"mcp"}]}`)},
	})
	if m.BackgroundTasks() != 2 {
		t.Errorf("BackgroundTasks = %d", m.BackgroundTasks())
	}
	if m.SessionID() != "s1" {
		t.Errorf("SessionID = %q", m.SessionID())
	}
	if m.LastEvent() != "Stop" {
		t.Errorf("LastEvent = %q", m.LastEvent())
	}
	if m.Msg() != "Running tests" {
		t.Errorf("Msg = %q", m.Msg())
	}
	m.Apply(Hook{Event: "UserPromptSubmit", At: at(40)})
	if m.BackgroundTasks() != 0 {
		t.Errorf("a new turn clears the background count, got %d", m.BackgroundTasks())
	}
	m.Apply(Hook{Event: "SessionStart", Input: json.RawMessage(`{"source":"clear","session_id":"s2"}`), At: at(50)})
	if m.SessionID() != "s2" {
		t.Errorf("SessionID after /clear = %q", m.SessionID())
	}
}

func TestParse(t *testing.T) {
	for _, s := range All {
		if got, err := Parse(string(s)); err != nil || got != s {
			t.Errorf("Parse(%q) = %v, %v", s, got, err)
		}
	}
	if _, err := Parse("idle-bg"); err == nil {
		t.Error("Parse(idle-bg) should fail")
	}
}

// A start past its timeout is late, still starting; past StartGiveUp
// times it, an error. A harness's own timeout moves both.
func TestStartLate(t *testing.T) {
	for _, c := range []struct {
		within time.Duration
		ms     int
		late   bool
		want   State
	}{
		{0, 14000, false, Starting},
		{0, 15000, true, Starting},
		{0, 59000, true, Starting},
		{0, 60000, false, Error},
		{30 * time.Second, 20000, false, Starting},
		{30 * time.Second, 30000, true, Starting},
		{30 * time.Second, 119000, true, Starting},
		{30 * time.Second, 120000, false, Error},
	} {
		m := New()
		m.Apply(Spawned{At: t0, Within: c.within})
		now := at(c.ms)
		if got, late := m.State(now), m.StartLate(now); got != c.want || late != c.late {
			t.Errorf("within %s at %d ms: %s, late %v; want %s, late %v", c.within, c.ms, got, late, c.want, c.late)
		}
	}
	// A late start that reaches SessionStart is no longer late.
	m := New()
	m.Apply(Spawned{At: t0})
	m.Apply(hk("SessionStart", `{"source":"startup"}`)(at(18000)))
	if m.StartLate(at(18001)) || m.State(at(18001)) == Error {
		t.Errorf("after a late SessionStart: %s, late %v", m.State(at(18001)), m.StartLate(at(18001)))
	}
}

// A failed model request is an error only once the harness has stopped
// asking: its status goes idle with no turn end. A request that fails
// beside a turn, or before one that goes on, isn't.
func TestRequestFailed(t *testing.T) {
	at := func(s float64) time.Time { return time.Unix(1000, 0).Add(time.Duration(s * float64(time.Second))) }
	ev := func(k harness.EventKind, s float64) Signal {
		return Event{harness.Event{Kind: k, Name: string(k)}, at(s)}
	}
	osc := func(st string, s float64) Signal { return OSC{State: st, At: at(s)} }
	start := []Signal{ev(harness.SessionStart, 0), osc("idle", 0), ev(harness.PromptSubmitted, 10), osc("working", 10.2)}
	for name, c := range map[string]struct {
		sigs []Signal
		want State
	}{
		"gave up":                 {[]Signal{ev(harness.RequestFailed, 11), osc("idle", 11.1)}, Error},
		"asks again":              {[]Signal{ev(harness.RequestFailed, 11), ev(harness.RequestFailed, 13)}, Working},
		"went on":                 {[]Signal{ev(harness.RequestFailed, 11), ev(harness.ToolStart, 12), osc("idle", 13)}, Idle},
		"answered":                {[]Signal{ev(harness.RequestFailed, 11), ev(harness.TurnEnd, 12), osc("idle", 12.1)}, Idle},
		"interrupted":             {[]Signal{ev(harness.RequestFailed, 11), ev(harness.Interrupted, 12), osc("idle", 12.1)}, Idle},
		"after the turn":          {[]Signal{ev(harness.TurnEnd, 11), osc("idle", 11.1), ev(harness.RequestFailed, 12)}, Idle},
		"a subagent's":            {[]Signal{Event{harness.Event{Kind: harness.RequestFailed, Subagent: true}, at(11)}}, Working},
		"the next prompt":         {[]Signal{ev(harness.RequestFailed, 11), osc("idle", 11.1), ev(harness.PromptSubmitted, 20), osc("working", 20.1)}, Working},
		"other events in between": {[]Signal{ev(harness.RequestFailed, 11), ev(harness.Other, 11.05), osc("idle", 11.1)}, Error},
	} {
		m := New()
		for _, s := range append(append([]Signal(nil), start...), c.sigs...) {
			m.Apply(s)
		}
		if got := m.State(at(60)); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	// Too quick for the status ever to say working.
	m := New()
	for _, s := range []Signal{start[0], start[1], start[2], ev(harness.RequestFailed, 10.1)} {
		m.Apply(s)
	}
	if got := m.State(at(20)); got != Error {
		t.Errorf("a quick one: %s", got)
	}
}

// Codex fires no hook when it gives a turn up. A daemon that starts anew
// then has nothing but Last: it isn't working for good.
func TestLastOfAFailedRequest(t *testing.T) {
	m := run([]step{start, prompt(10), {1000, func(t time.Time) Signal {
		return Event{harness.Event{Kind: harness.RequestFailed, Name: "PostModelRequest"}, t}
	}}, {1100, osc("idle")}})
	l := m.Last(false)
	if l == nil || l.State != Error {
		t.Fatalf("last = %+v", l)
	}
	n := New()
	n.Restore(*l)
	if s := n.State(at(5000)); s != Error {
		t.Errorf("restored: %s", s)
	}
	if s := n.State(at(62000)); s != Idle || !n.StableIdle(at(62000)) {
		t.Errorf("a minute later: %s", s)
	}
}

// A conversation that went to the background mid-turn doesn't keep its window
// from taking a task.
func TestStableIdleAfterMovedToBackground(t *testing.T) {
	m := run([]step{start, {5, osc("idle")}, prompt(10), {20, osc("working")}, {40, osc("idle")}, {50, detached("Stop", "s1")}, {60, detached("UserPromptSubmit", "s1")}})
	if !m.StableIdle(at(20000)) {
		t.Errorf("not at its prompt: %s", m.State(at(20000)))
	}
}
