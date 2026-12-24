package claude

import (
	"encoding/json"
	"testing"
)

// A refused turn says why in Claude's own words: the hook's error alone is
// "unknown" for a 402.
func TestStopFailureSaysWhy(t *testing.T) {
	for in, want := range map[string]string{
		`{"error":"unknown","last_assistant_message":"API Error: 402 no credit"}`:        "API Error: 402 no credit",
		`{"error":"rate_limit","last_assistant_message":"API Error: 429 limit reached"}`: "rate_limit: API Error: 429 limit reached",
		`{"last_assistant_message":"API Error: 500"}`:                                    "API Error: 500",
		`{"error":"server_error"}`:                                                       "server_error",
		`{"error":"unknown"}`:                                                            "unknown",
		`{}`:                                                                             "",
	} {
		_, _, evs := Translate("StopFailure", json.RawMessage(in))
		if len(evs) != 1 || evs[0].Error != want {
			t.Errorf("%s: %+v, want %q", in, evs, want)
		}
	}
}
