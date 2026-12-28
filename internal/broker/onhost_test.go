package broker

import "testing"

// What another machine says of its agent, as it reads here: its names, its
// computer, its commands, and nothing else changed.
func TestOnHost(t *testing.T) {
	for _, c := range []struct{ msg, want string }{
		{"", ""},
		{"rex: timed out", "rex: timed out"},
		{"y: start failed: no", "y@b: start failed: no"},
		{"y's turn failed: a limit", "y@b's turn failed: a limit"},
		{"agentyard open y, or agentyard restart y.", "agentyard open y@b, or agentyard restart y@b."},
		{"agentyard open y@b", "agentyard open y@b"},
		{"agentyard open y-2; agentyard approve t-3; agentyard open x.y", "agentyard open y-2; agentyard approve t-3; agentyard open x.y"},
		{"agentyard clean shows it; agentyard clean --yes removes it; y starts by itself then", "on b, agentyard clean shows it; agentyard clean --yes removes it; y@b starts by itself then"},
		{"on b, agentyard clean shows it", "on b, agentyard clean shows it"},
		{"is this computer's network up?", "is b's network up?"},
		{"this machine has 1 MB free, on this Mac", "b has 1 MB free, on b"},
		{"set auth for it in mesh.yaml", "set auth for it in b's mesh.yaml"},
		{"~/y/mesh.yaml: agentyard's own, say why: y", "~/y/mesh.yaml: agentyard's own, say why: y"},
	} {
		if got := OnHost(c.msg, "y", "b"); got != c.want {
			t.Errorf("%q\n got %q\nwant %q", c.msg, got, c.want)
		}
		if got := OnHost(c.msg, "y", ""); got != c.msg {
			t.Errorf("of this machine: %q became %q", c.msg, got)
		}
	}
	// A host whose name reads as a pattern's replacement is only a name.
	if got := OnHost("this machine", "$1", "$0"); got != "$0" {
		t.Error(got)
	}
	if a, b := LogOf("y"), LogOf("y@b"); a != "agentyard log --agent y" || b != "on b, agentyard log --agent y" {
		t.Error(a, b)
	}
}
