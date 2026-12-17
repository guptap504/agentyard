package state

import (
	"testing"
	"time"
)

// agyOSC is agy's status: it alone says blocked (agy has no hook for a
// dialog, P9).
func agyOSC(s, kind string) func(time.Time) Signal {
	return func(t time.Time) Signal { return OSC{State: s, Kind: kind, At: t, BlocksAlone: true} }
}

func TestAgyRules(t *testing.T) {
	cases := []struct {
		name  string
		steps []step
		ms    int
		want  State
	}{
		{"PreInvocation works", []step{start, {10, hk("PreInvocation", `{}`)}}, 3000, Working},
		{"PostInvocation works", []step{start, prompt(10), {20, hk("PostInvocation", `{}`)}}, 3000, Working},
		{"blocked mid-turn, settled", []step{start, prompt(10), {20, hk("PreToolUse", `{}`)}, {30, agyOSC("blocked", "permission")}}, 5000, Blocked},
		{"blocked when idle", []step{start, {10, agyOSC("idle", "")}, {3000, agyOSC("blocked", "question")}}, 8000, Blocked},
		{"answered: a newer hook wins", []step{start, prompt(10), {30, agyOSC("blocked", "permission")}, {40, hk("PostToolUse", `{}`)}, {50, agyOSC("working", "")}}, 5000, Working},
		{"Esc: idle OSC after a working hook", []step{start, prompt(10), {20, hk("PreToolUse", `{}`)}, {30, agyOSC("working", "")}, {5000, agyOSC("idle", "")}}, 9000, Idle},
		{"Claude's blocked still needs agreement", []step{start, prompt(10), {20, hk("PreToolUse", `{}`)}, {30, osc("blocked")}}, 5000, Unknown},
	}
	for _, c := range cases {
		if got := run(c.steps).State(at(c.ms)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// agy's idle status is its start check: the prompt is up, no dialog.
func TestAgyStartCheckByOSC(t *testing.T) {
	late := at(int(StartCheckFor.Milliseconds())*2 + 1000)
	m := run([]step{{0, spawned}})
	if !m.Starting() {
		t.Fatal("not starting after the spawn")
	}
	m = run([]step{{0, spawned}, {50, hk("SessionStart", `{"source":"osc"}`)}})
	if got := m.State(late); got != Blocked {
		t.Fatalf("no box and no status: %s (the check should fail)", got)
	}
	m.Apply(agyOSC("idle", "")(at(100)))
	if got := m.State(late); got != Idle {
		t.Errorf("agy's idle status: %s", got)
	}
	m = run([]step{{0, spawned}, {50, hk("SessionStart", `{"source":"osc"}`)}})
	m.Apply(agyOSC("blocked", "auth")(at(51)))
	if got := m.State(late); got != Blocked || m.OSCKind() != "auth" {
		t.Errorf("sign-in screen: %s kind %q", got, m.OSCKind())
	}
}
