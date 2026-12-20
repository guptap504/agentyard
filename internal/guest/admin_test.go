package guest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/wire"
)

// The orchestrator's tools are the agentyard_* methods, in order, each
// asking for a reason when it changes something.
func TestAdminTools(t *testing.T) {
	defs := adminTools()
	if len(defs) != len(wire.AdminMethods) {
		t.Fatalf("%d tools for %d methods", len(defs), len(wire.AdminMethods))
	}
	for i, d := range defs {
		if d.tool.Name != wire.AdminMethods[i] {
			t.Errorf("tool %d = %s, want %s", i, d.tool.Name, wire.AdminMethods[i])
		}
		schema, _ := json.Marshal(d.tool.InputSchema)
		changes := !d.tool.Annotations.ReadOnlyHint
		if changes != strings.Contains(string(schema), `"reason"`) {
			t.Errorf("%s: changes %v, but its schema %s", d.tool.Name, changes, schema)
		}
		if p, err := d.params(json.RawMessage(`{"agent":"x"}`), "tu"); err != nil || string(p.(json.RawMessage)) != `{"agent":"x"}` {
			t.Errorf("%s params = %v, %v", d.tool.Name, p, err)
		}
	}
}
