package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// A daemon that exits at start says why in its own words: only what it
// wrote, a JSON line's message, not the lines of earlier runs.
func TestExitReason(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agentyardd.log")
	old := `{"time":"t","level":"INFO","msg":"shutting down; 1 agent(s) keep running"}` + "\n"
	os.WriteFile(p, []byte(old+`{"time":"t","level":"WARN","msg":"notice: login expires"}`+"\nagentyard: guest binary: open x: no such file\n"), 0o600)
	if got, want := exitReason(p, int64(len(old)), 3), "notice: login expires; agentyard: guest binary: open x: no such file"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := exitReason(p, 1<<20, 2), "notice: login expires; agentyard: guest binary: open x: no such file"; got != want {
		t.Errorf("an offset past the end (the log was cut) reads it all, last 2: %q, want %q", got, want)
	}
	empty := filepath.Join(t.TempDir(), "none.log")
	if got := exitReason(empty, 0, 3); got != "it wrote nothing to "+empty {
		t.Errorf("no log: %q", got)
	}
}
