package ui

import (
	"encoding/json"
	"testing"
)

// An orchestrator of no projects is still one once its settings were sent:
// nil is what says an agent is a project's.
func TestSettingsKeepWhoIsAnOrchestrator(t *testing.T) {
	for name, of := range map[string][]string{"a project": nil, "of none": {}, "of one": {"a"}} {
		b, err := json.Marshal(Settings{Coordinates: of})
		if err != nil {
			t.Fatal(err)
		}
		var got Settings
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if (got.Coordinates == nil) != (of == nil) || len(got.Coordinates) != len(of) {
			t.Errorf("%s: %#v came back as %#v", name, of, got.Coordinates)
		}
	}
}
