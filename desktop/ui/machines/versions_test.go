package machines

import (
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/versions"
)

func TestVersionsLine(t *testing.T) {
	at := time.Now()
	ok := versions.Status{Label: "Codex", Version: "1.2.0", State: versions.Current, Looked: at}
	bad := versions.Status{Label: "pi", Version: "1.0.0", State: versions.Refused, Looked: at, Failed: &versions.Failed{Version: "1.1.0"}}
	wait := versions.Status{Label: "Rex", Version: "1.0.0", State: versions.Waiting, Note: "the network is away"}
	with := func(v, plugin versions.Status) versions.Status { v.Plugin = &plugin; return v }
	for _, c := range []struct {
		all  []versions.Status
		busy bool
		want string
		bad  bool
	}{
		{[]versions.Status{ok}, false, "1 program, up to date", false},
		{[]versions.Status{ok, ok}, false, "2 programs, up to date", false},
		{[]versions.Status{ok, bad}, true, "looking for newer versions", false},
		{[]versions.Status{ok, wait, bad}, false, "pi: 1.1.0 didn't start here; 1.0.0 stays in use", true},
		{[]versions.Status{bad, bad}, false, "2 programs stay on a version that works: the newest doesn't", true},
		{[]versions.Status{ok, wait}, false, "Rex: the network is away", false},
		{[]versions.Status{with(ok, ok), ok}, false, "2 programs, up to date", false},
		{[]versions.Status{with(ok, versions.Status{Label: "Codex's plugin", Version: "3-aaaaaaaaaaaa", State: versions.Refused, Looked: at, Failed: &versions.Failed{Version: "4-bbbbbbbbbbbb"}})}, false,
			"Codex's plugin: 4 didn't start here; 3 stays in use", true},
		{[]versions.Status{ok, {Label: "agy", State: versions.Current}}, false, "agy: not looked for a newer one yet", false},
	} {
		if got, b := versionsLine(c.all, c.busy); got != c.want || b != c.bad {
			t.Errorf("%q %v, want %q %v", got, b, c.want, c.bad)
		}
	}
}
