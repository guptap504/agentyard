package broker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// The launch's login shell report shows in Activity at SessionStart, once:
// what the shell set up, or (a warning, not a notification) why the
// harness started without it.
func TestLoginEnvInActivity(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	report := filepath.Join(h.dir, "state", "backend", spec.LoginEnvReport)
	os.MkdirAll(filepath.Dir(report), 0o700)
	os.WriteFile(report, []byte(`{"shell":"bash","hooks":true,"changed":4,"took_ms":120}`), 0o600)
	h.up("backend")
	var env []string
	for _, e := range log.takeAll("backend") {
		if e.Step == progress.StepEnv {
			env = append(env, string(e.Status)+" "+e.Msg)
		}
	}
	if len(env) != 1 || !strings.Contains(env[0], "its sandbox's shell's environment: bash's startup files and prompt hooks in /workspace (4 variables") {
		t.Fatalf("Activity: %q", env)
	}
	if _, err := os.Stat(report); err == nil {
		t.Fatal("the report is still there")
	}

	os.WriteFile(report, []byte(`{"shell":"zsh","error":"zsh's startup files took more than 5s"}`), 0o600)
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	env = nil
	for _, e := range log.takeAll("backend") {
		if e.Step == progress.StepEnv {
			env = append(env, string(e.Status)+" "+e.Msg)
		}
	}
	if len(env) != 1 || !strings.HasPrefix(env[0], "warn started without its sandbox's shell's environment: zsh's startup files took more than 5s") {
		t.Fatalf("Activity: %q", env)
	}
}
