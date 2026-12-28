package broker

import (
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/state"
)

// ready is an idle agent nobody is looking at, with every guard passing.
func ready() decision {
	return decision{CanSpawn: true, State: state.Idle, Policy: "auto", Presence: notFocused, Alive: true, Free: true}
}

func with(f func(*decision)) decision {
	d := ready()
	f(&d)
	return d
}

func forced(f func(*decision)) decision {
	d := ready()
	d.Forced = true
	f(&d)
	return d
}

// Every row of the PLAN §3 target-state table.
func TestDeliveryTable(t *testing.T) {
	cases := []struct {
		name string
		d    decision
		want action
		why  string
	}{
		{"not running → start it with the envelope", with(func(d *decision) { d.State = state.Stopped }), actSpawn, "start it"},
		{"not running, can't start it here", with(func(d *decision) { d.State, d.CanSpawn = state.Stopped, false }), actHold, "can't start"},
		{"idle, no background tasks, no human → send", ready(), actSend, "guards passed"},
		{"idle, human active → the inbound policy", with(func(d *decision) { d.Presence = humanActive }), actAsk, "asks first"},
		{"idle, pane just focused → the inbound policy", with(func(d *decision) { d.Presence, d.Policy = focusedStill, "queue" }), actHold, "hand over"},
		{"working → queue", with(func(d *decision) { d.State = state.Working }), actHold, "next stable idle"},
		{"waiting (background tasks) → send", with(func(d *decision) { d.State = state.Waiting }), actSend, "guards passed"},
		{"waiting, human active → the inbound policy", with(func(d *decision) { d.State, d.Presence = state.Waiting, humanActive }), actAsk, "asks first"},
		{"waiting, text left in its box → hold", with(func(d *decision) { d.State, d.Unsent = state.Waiting, true }), actHold, "without sending it"},
		{"waiting for under 2 s → hold", with(func(d *decision) { d.State, d.Free = state.Waiting, false }), actHold, "2 s"},
		// Send now
		{"forced: working → send", forced(func(d *decision) { d.State, d.Free = state.Working, false }), actSend, "sent by you"},
		{"forced: error → send", forced(func(d *decision) { d.State = state.Error }), actSend, "sent by you"},
		{"forced: unknown → send", forced(func(d *decision) { d.State = state.Unknown }), actSend, "sent by you"},
		{"forced: past the policy, the pause and your text", forced(func(d *decision) { d.Policy, d.Presence, d.Paused, d.Unsent = "queue", humanActive, true, true }), actSend, "sent by you"},
		{"forced: a dialog still holds it", forced(func(d *decision) { d.State, d.Dialog = state.Blocked, true }), actHold, "answered"},
		{"forced: a dialog under disagreeing signals too", forced(func(d *decision) { d.State, d.Dialog = state.Unknown, true }), actHold, "answered"},
		{"forced: starting holds it", forced(func(d *decision) { d.State = state.Starting }), actHold, "started"},
		{"forced: a start that takes too long, maybe at a question", forced(func(d *decision) { d.State, d.Reason = state.Error, state.ReasonStartTimeout }), actHold, "started"},
		{"forced: just up", forced(func(d *decision) { d.Settling = true }), actHold, "started"},
		{"forced: a dead pane", forced(func(d *decision) { d.Alive = false }), actHold, "exited"},
		{"forced: stopped → start it", forced(func(d *decision) { d.State = state.Stopped }), actSpawn, "start it"},
		{"forced: needs approval still", forced(func(d *decision) { d.AwaitingApproval = true }), actHold, "approve"},
		{"forced: a reply already read → drop", forced(func(d *decision) { d.Seen = true }), actDrop, "already read"},
		{"blocked → queue, never type into a dialog", with(func(d *decision) { d.State = state.Blocked }), actHold, "never type into a dialog"},
		{"error → queue and badge", with(func(d *decision) { d.State = state.Error }), actHold, "badge"},
		{"unknown (broker restart) → queue", with(func(d *decision) { d.State, d.Reason = state.Unknown, state.ReasonBrokerRestart }), actHold, "broker_restart"},
		{"unknown (signals disagree) → queue", with(func(d *decision) { d.State, d.Reason = state.Unknown, state.ReasonSignalsDisagree }), actHold, "signals_disagree"},
		{"building → queue", with(func(d *decision) { d.State = state.Building }), actHold, "building"},
		{"starting → queue", with(func(d *decision) { d.State = state.Starting }), actHold, "starting"},
		// before the table
		{"a reply the sender already read → drop", with(func(d *decision) { d.Seen = true }), actDrop, "already read"},
		{"approval_required → wait for approve", with(func(d *decision) { d.AwaitingApproval = true }), actHold, "approve"},
		{"approval before spawning", with(func(d *decision) { d.AwaitingApproval, d.State = true, state.Stopped }), actHold, "approve"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, why := decide(c.d)
			if got != c.want || !strings.Contains(why, c.why) {
				t.Fatalf("decide = %s (%s), want %s (%q)", got, why, c.want, c.why)
			}
		})
	}
}

// Every cell of the PLAN §3 inbound policy table, and accept.
func TestInboundPolicy(t *testing.T) {
	cells := []struct {
		policy string
		p      presence
		want   action
	}{
		{"auto", humanActive, actAsk}, {"auto", focusedStill, actSend}, {"auto", notFocused, actSend},
		{"ask", humanActive, actAsk}, {"ask", focusedStill, actAsk}, {"ask", notFocused, actSend},
		{"queue", humanActive, actHold}, {"queue", focusedStill, actHold}, {"queue", notFocused, actSend},
	}
	for _, c := range cells {
		t.Run(c.policy+"/"+[]string{"not focused", "focused, still", "human active"}[c.p], func(t *testing.T) {
			// Nothing is left unsent here, so only the policy decides.
			d := with(func(d *decision) { d.Policy, d.Presence = c.policy, c.p })
			if got, why := decide(d); got != c.want {
				t.Fatalf("decide = %s (%s), want %s", got, why, c.want)
			}
			// agentyard accept hands it over: then only the guards decide.
			d.Accepted = true
			if got, _ := decide(d); got != actSend {
				t.Errorf("accepted: %s, want send", got)
			}
		})
	}
}

// The send guards (§3 guards 1–3); accept never skips them.
func TestSendGuards(t *testing.T) {
	cases := []struct {
		name string
		f    func(*decision)
		why  string
	}{
		{"1 alive: the pane has exited", func(d *decision) { d.Alive = false }, "exited"},
		{"2 stable idle: under 2 s, or background tasks", func(d *decision) { d.Free = false }, "2 s"},
		{"3 unsent: you typed in its window and didn't send it", func(d *decision) { d.Unsent = true }, "without sending it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := with(c.f)
			d.Accepted = true
			if got, why := decide(d); got != actHold || !strings.Contains(why, c.why) {
				t.Fatalf("decide = %s (%s), want hold (%q)", got, why, c.why)
			}
		})
	}
}
