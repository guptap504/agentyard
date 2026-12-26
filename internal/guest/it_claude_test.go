package guest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/testkit"
)

type recorder struct {
	mu sync.Mutex
	es []audit.Entry
}

func (r *recorder) Record(e audit.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.es = append(r.es, e)
	return nil
}

func (r *recorder) entries() []audit.Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]audit.Entry(nil), r.es...)
}

// TestITClaude is one real Claude Code (haiku) run in a VM against the real
// broker: the SessionStart brief reaches its context, it calls the guest MCP
// server's tools over protocol 2026-07-28, and claudecode/toolUseId reaches
// the audit trail. It needs AGENTYARD_IT=1 and AGENTYARD_IT_CLAUDE=1, plus the
// host-only token file that mkagent.sh's WITH_CLAUDE_CRED=1 binds (the guest
// sees only a placeholder).
func TestITClaude(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") == "" || os.Getenv("AGENTYARD_IT_CLAUDE") == "" {
		t.Skip("set AGENTYARD_IT=1 AGENTYARD_IT_CLAUDE=1 to run Claude in a VM")
	}
	const vm = "smtest-c-2"
	home, _ := os.UserHomeDir()
	if _, err := os.Stat(filepath.Join(home, ".agentyard-spike", "secrets", "claude-access-token")); err != nil {
		t.Skip("no host token file for WITH_CLAUDE_CRED")
	}
	_, here, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(here), "..", "..")
	dir := testkit.ShortDir(t)
	guestDir := filepath.Join(dir, "guest")
	build := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(guestDir, "agentyard"), "./cmd/agentyard")
	build.Dir = repo
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=arm64")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	// MCP config and hooks, as the Claude adapter renders them.
	mcpCfg := `{"mcpServers":{"agentyard":{"type":"stdio","command":"/opt/agentyard/agentyard","args":["guest","mcp"]}}}`
	os.WriteFile(filepath.Join(guestDir, "mcp.json"), []byte(mcpCfg), 0o644)
	hooks := map[string]any{}
	for _, ev := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "SessionEnd"} {
		hooks[ev] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "/opt/agentyard/agentyard guest hook " + ev, "timeout": 5}}}}
	}
	settings, _ := json.Marshal(map[string]any{"hooks": hooks})

	ws := filepath.Join(dir, "ws")
	os.MkdirAll(ws, 0o755)
	rec := &recorder{}
	sock, _ := startRealBrokerAudited(t, dir, broker.Options{}, rec)
	stateDir := filepath.Join(home, ".agentyard-spike", "state", vm)
	exec.Command("smolvm", "machine", "delete", "--name", vm, "-f").Run()
	os.RemoveAll(stateDir)
	t.Cleanup(func() {
		exec.Command("smolvm", "machine", "stop", "--name", vm).Run()
		exec.Command("smolvm", "machine", "delete", "--name", vm, "-f").Run()
		os.RemoveAll(stateDir)
	})
	if err := os.MkdirAll(filepath.Join(stateDir, "claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(stateDir, "claude", "settings.json"), settings, 0o600)

	create := exec.Command("sh", filepath.Join(repo, "internal", "guest", "testdata", "vm", "mkagent.sh"), vm, ws,
		"-v", guestDir+":/opt/agentyard:ro", "--mount-socket", sock+":/run/agentyard.sock", "-e", "AGENTYARD_AGENT=frontend",
		"--allow-host", "api.anthropic.com",
		"-e", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "-e", "DISABLE_AUTOUPDATER=1",
		"-e", "CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1", "-e", "ENABLE_CLAUDEAI_MCP_SERVERS=false")
	create.Env = append(os.Environ(), "NO_SOCKET=1", "WITH_CLAUDE_CRED=1")
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("mkagent: %v\n%s", err, out)
	}

	prompt := "Answer from your context first: what is your name in the agentyard mesh, according to the agentyard brief? " +
		"Then call a2a_list_peers, then a2a_send_task to peer backend with message \"ping from the integration test\" and wait=false, " +
		"then a2a_get_task with the task id you got. Reply in one short paragraph: your name, the peer names, and the task id and status."
	st := time.Now()
	cmd := exec.Command("smolvm", "machine", "exec", "--name", vm, "--timeout", "180s", "--", "claude", "-p", "--model", "haiku",
		"--mcp-config", "/opt/agentyard/mcp.json", "--strict-mcp-config",
		"--allowedTools", "mcp__agentyard__a2a_list_peers,mcp__agentyard__a2a_send_task,mcp__agentyard__a2a_get_task", "--", prompt)
	out, err := cmd.CombinedOutput()
	t.Logf("claude -p (%s):\n%s", time.Since(st).Round(time.Second), out)
	if err != nil {
		t.Fatalf("claude: %v", err)
	}
	answer := string(out)
	for _, want := range []string{"frontend", "backend", "t-1"} {
		if !strings.Contains(answer, want) {
			t.Errorf("answer lacks %q", want)
		}
	}
	var kinds []string
	toolUse := ""
	for _, e := range rec.entries() {
		k := e.Kind
		if ev, ok := e.Detail["event"].(string); ok {
			k += ":" + ev
		}
		kinds = append(kinds, k)
		if e.Kind == "task_created" {
			toolUse, _ = e.Detail["tool_use_id"].(string)
		}
	}
	t.Logf("audit: %v", kinds)
	if !strings.HasPrefix(toolUse, "toolu_") {
		t.Errorf("task_created tool_use_id = %q, want Claude's claudecode/toolUseId", toolUse)
	}
	if !strings.Contains(strings.Join(kinds, " "), "hook:SessionStart") {
		t.Error("no SessionStart hook reached the broker")
	}
}
