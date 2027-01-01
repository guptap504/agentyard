package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/guptap504/agentyard/internal/testkit"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

func specs() []*spec.Spec {
	return []*spec.Spec{
		{Name: "zeta", Kind: spec.KindProject, Path: testkit.Abs("/home/me/z"), Harness: "claude", Lifecycle: "on-demand", Inbound: "auto"},
		{Name: "trainer", Host: "devbox", Kind: spec.KindProject, Path: "~/ml", Harness: "claude"},
		{Name: "alpha", Host: "box2", Kind: spec.KindProject, Path: "~/a", Harness: "claude"},
		{Name: "lead", Kind: spec.KindOrchestrator, Harness: "claude", Model: "opus"},
		{Name: "backend", Kind: spec.KindProject, Path: testkit.Abs("/home/me/code/backend"), Harness: "claude", Description: "  API  "},
	}
}

func TestBuildSortsLocalFirst(t *testing.T) {
	cards := Build(specs(), nil, testkit.Abs("/home/me"))
	var got []string
	for _, c := range cards {
		got = append(got, c.Address)
	}
	if strings.Join(got, " ") != "backend lead zeta alpha@box2 trainer@devbox" {
		t.Errorf("order = %v", got)
	}
	for _, c := range cards {
		if c.State != state.Unknown || c.Inbox != nil || c.Stale != nil {
			t.Errorf("%s: with no live state everything is unknown/null: %+v", c.Address, c)
		}
	}
	if *cards[0].Path != "~/code/backend" || *cards[0].Description != "API" || cards[0].RexSession != "backend" {
		t.Errorf("backend = %+v", cards[0])
	}
	if cards[1].Path != nil || cards[1].RexSession != "mesh" || *cards[1].Model != "opus" {
		t.Errorf("lead = %+v", cards[1])
	}
	if cards[4].HostName() != "devbox" || cards[0].HostName() != "local" {
		t.Error("host names")
	}
}

func TestBuildAppliesLive(t *testing.T) {
	stale := true
	live := map[string]Live{
		"backend":        {State: state.Working, Stale: &stale, Inbox: &Inbox{Queued: 1, AwaitingApproval: 2}},
		"trainer@devbox": {State: state.Idle},
	}
	cards := Build(specs(), live, testkit.Abs("/home/me"))
	be := cards[0]
	if be.State != state.Working || !*be.Stale || be.Inbox.Total() != 3 {
		t.Errorf("backend = %+v", be)
	}
	if cards[4].State != state.Idle || cards[3].State != state.Unknown {
		t.Errorf("remote states: %v %v", cards[4].State, cards[3].State)
	}
}

func TestCardJSONHasEveryField(t *testing.T) {
	b, _ := json.Marshal(Build(specs(), nil, testkit.Abs("/home/me"))[0])
	want := `{"address":"backend","name":"backend","host":null,"kind":"project","state":"unknown","stale":null,"harness":"claude","model":null,"lifecycle":"","inbound":"","approval_required":false,"inbox":null,"task":null,"trace":null,"path":"~/code/backend","rex_session":"backend","description":"API","updated_at":null,"state_reason":null}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

func TestFilter(t *testing.T) {
	live := map[string]Live{"backend": {State: state.Blocked}, "zeta": {State: state.Idle}}
	cards := Build(specs(), live, testkit.Abs("/home/me"))
	for _, tc := range []struct {
		f    Filter
		want string
	}{
		{Filter{}, "backend lead zeta alpha@box2 trainer@devbox"},
		{Filter{States: []state.State{state.Blocked, state.Idle}}, "backend zeta"},
		{Filter{Host: "local"}, "backend lead zeta"},
		{Filter{Host: "devbox"}, "trainer@devbox"},
		{Filter{Kind: spec.KindOrchestrator}, "lead"},
		{Filter{Kind: spec.KindProject, States: []state.State{state.Unknown}}, "alpha@box2 trainer@devbox"},
		{Filter{Host: "nowhere"}, ""},
	} {
		var got []string
		for _, c := range tc.f.Apply(cards) {
			got = append(got, c.Address)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%+v: got %v, want %s", tc.f, got, tc.want)
		}
	}
}

func TestVisible(t *testing.T) {
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  backend: { path: /b }\n  zeta: { path: /z }\norchestrator:\n  lead: { coordinates: [backend, zeta] }\npeers:\n  zeta: [backend]\n"), testkit.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	cards := Build(specs(), nil, testkit.Abs("/home/me"))
	if v := Visible(m.PeersOf("zeta"), cards); len(v) != 1 || v[0].Address != "backend" {
		t.Errorf("zeta sees %v", v)
	}
	if v := Visible(m.PeersOf("lead"), cards); len(v) != 2 {
		t.Errorf("lead sees %v", v)
	}
	if v := Visible(m.PeersOf("backend"), cards); len(v) != 0 {
		t.Errorf("backend sees %v", v)
	}
	if l, err := (Offline{}).Live(context.Background()); err != nil || len(l) != 0 {
		t.Error("Offline")
	}
}

// A subagent is listed right under its agent, whatever the names around it.
func TestSubagentsUnderTheirAgent(t *testing.T) {
	var ss []*spec.Spec
	for _, n := range []string{"web2", "web", "web-a"} {
		s := &spec.Spec{Name: n, Kind: spec.KindProject}
		ss = append(ss, s, s.Told("review"), s.Told("api"))
		r := &spec.Spec{Name: n, Host: "orb", Kind: spec.KindProject}
		ss = append(ss, r.Told("review"), r)
	}
	var got []string
	for _, c := range Build(ss, nil, "/home/me") {
		got = append(got, c.Address)
	}
	want := []string{"web", "web/api", "web/review", "web-a", "web-a/api", "web-a/review", "web2", "web2/api", "web2/review",
		"web-a@orb", "web-a/review@orb", "web2@orb", "web2/review@orb", "web@orb", "web/review@orb"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// The further instances of a subagent are listed while they run, and the first
// says how many are at work.
func TestInstances(t *testing.T) {
	web := &spec.Spec{Name: "web", Kind: spec.KindProject}
	ss := []*spec.Spec{web}
	for _, n := range []string{"report", "report#10", "report#2", "report#3", "one"} {
		x := web.Told(n)
		if n == "report" {
			x.Instances = 10
		}
		ss = append(ss, x)
	}
	var got []string
	for _, c := range Build(ss, map[string]Live{
		"web":           {State: state.Waiting, StateReason: state.ReasonSubagents, Awaits: 2},
		"web/report":    {State: state.Idle},
		"web/report#2":  {State: state.Working},
		"web/report#3":  {State: state.Stopped},
		"web/report#10": {State: state.Blocked},
	}, "/home/me") {
		got = append(got, fmt.Sprintf("%s %s %d %d/%d %s", c.Address, c.State, c.Awaits, c.InstancesWorking, c.Instances, c.InstanceOf))
	}
	want := []string{"web waiting 2 0/0 ", "web/one unknown 0 0/0 ", "web/report idle 0 2/10 ", "web/report#2 working 0 0/0 web/report", "web/report#10 blocked 0 0/0 web/report"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
