package setup

import (
	"encoding/json"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// A manifest from before all harnesses were in host_harnesses had the default
// one under its own name. What an agentyard of that time writes beside a newer
// one's is the newer word.
func TestManifestOfAnOlderAgentyard(t *testing.T) {
	old := harness.DefaultName()
	for _, c := range []struct{ has, want string }{
		{`{"` + old + `": {"path": "/a", "version": "1"}, "host_harnesses": {"other": {"path": "/b"}}}`, "/a"},
		{`{"` + old + `": {"path": "/a", "version": "1"}}`, "/a"},
		{`{"` + old + `": {"path": "/a"}, "host_harnesses": {"` + old + `": {"path": "/c"}}}`, "/a"},
		{`{"host_harnesses": {"` + old + `": {"path": "/c"}}}`, "/c"},
		{`{"` + old + `": null, "host_harnesses": {"` + old + `": {"path": "/c"}}}`, "/c"},
	} {
		var m Manifest
		if err := json.Unmarshal([]byte(c.has), &m); err != nil {
			t.Fatal(err)
		}
		if got := m.HostHarnesses[old]; got == nil || got.Path != c.want {
			t.Errorf("%s: %+v", c.has, got)
		}
		b, err := json.Marshal(m)
		var all map[string]json.RawMessage
		if err != nil || json.Unmarshal(b, &all) != nil || all["host_harnesses"] == nil {
			t.Errorf("written again: %s %v", b, err)
		}
		var their struct{ Path string } // that agentyard reads it again
		if err := json.Unmarshal(all[old], &their); err != nil || their.Path != c.want {
			t.Errorf("an older one reads %q of %s: %v", their.Path, b, err)
		}
	}
}
