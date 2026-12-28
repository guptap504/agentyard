package broker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// TestITCheck runs the checks for real: agents on this machine (a shell in
// place of the harness), a throwaway Rex server, git and the account's login
// shell. It needs AGENTYARD_IT_EXE and rex.
func TestITCheck(t *testing.T) {
	itLauncher(t)
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	home := testkit.ShortDir(t)
	for _, p := range []string{"api", "web"} {
		gitRepo(t, filepath.Join(home, p))
	}
	// The web app's check needs what the api's project says.
	api, web := "grep -q v1 route.txt && echo \"it's fine\"", "read r <../api/route.txt; echo \"wants v2, got $r\"; [ \"$r\" = v2 ]"
	if runtime.GOOS == "windows" {
		api, web = `findstr v1 route.txt && echo "it's fine"`, `type ..\api\route.txt && findstr v2 ..\api\route.txt`
	}
	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(
		"defaults: { isolation: none }\nprojects:\n  api: { path: %q, check: %q }\n  web: { path: %q, check: %q }\npeers: { web: [api] }\n",
		filepath.Join(home, "api"), api, filepath.Join(home, "web"), web)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	b, err := New(Config{Dir: home, Mesh: mesh, TZ: "UTC", VM: fake.NewVM(), Rex: rex.New(rex.WithServer(rx.addr)), Templates: fake.NewTemplates(), Harness: &fake.Harness{}, HostHarness: &fake.Harness{},
		HostExe: os.Getenv("AGENTYARD_IT_EXE"), Audit: aud, LaunchArgv: func(argv []string) []string {
			if i := slices.Index(argv, "claude"); i > 0 {
				return append(slices.Clone(argv[:i]), "/bin/sh", "-c", "cat")
			}
			return argv
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	hook := func(a, event, input string) {
		b.Hook(a, wire.HookParams{Event: event, Input: []byte(input)}, time.Now())
	}
	for _, a := range []string{"api", "web"} {
		if err := b.Up(a); err != nil {
			t.Fatal(err)
		}
		itWait(t, time.Minute, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.agents[a].block.ID != "" })
		hook(a, "SessionStart", `{"source":"startup"}`)
	}
	task := func(id string) wire.Task { v, _ := b.TaskDetail(id); return v }
	// works has a take the task it's sent, with the api's route set to r.
	works := func(a, id, r string) {
		t.Helper()
		itWait(t, 20*time.Second, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.agents[a].inflight != nil })
		hook(a, "UserPromptSubmit", fmt.Sprintf(`{"prompt":%q}`, "[a2a · from "+task(id).From+" · task "+id+"]"))
		os.WriteFile(filepath.Join(home, "api", "route.txt"), []byte(r+"\n"), 0o600)
		if _, err := b.Call(context.Background(), a, wire.MethodReply, []byte(fmt.Sprintf(`{"task_id":%q,"summary":"Did it."}`, id)), nil); err != nil {
			t.Fatal(err)
		}
		hook(a, "Stop", `{}`)
	}
	sent, err := b.Call(context.Background(), "web", wire.MethodSendTask, []byte(`{"peer":"api","message":"add a route","wait":false}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	id := sent.(wire.Task).TaskID
	works("api", id, "v1")
	itWait(t, 20*time.Second, func() bool { // the reply, typed in
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.agents["web"].inflight != nil || b.tasks[id].seen
	})
	hook("web", "UserPromptSubmit", fmt.Sprintf(`{"prompt":%q}`, "[a2a reply · from api · task "+id+"]"))
	hook("web", "Stop", `{}`)
	itWait(t, time.Minute, func() bool { return task(id).Check == wire.CheckFixing })
	t.Log(task(id).CheckNote)
	fix := ""
	for _, x := range b.Tasks() {
		if x.From == CheckSender {
			fix = x.TaskID
		}
	}
	msg := task(fix).Message
	t.Log(msg)
	if !strings.Contains(msg, "api: "+api+" passed") || !strings.Contains(msg, "web: "+web+" failed (exit 1)") || runtime.GOOS != "windows" && !strings.Contains(msg, "wants v2, got v1") {
		t.Errorf("told %q", msg)
	}
	works("web", fix, "v2") // in the api's folder, not its own: with no sandbox it can
	itWait(t, time.Minute, func() bool { return task(id).Check == wire.CheckFixing && len(b.Tasks()) == 3 })
	if n := task(id).CheckNote; !strings.Contains(n, "api: "+api+" failed (exit 1)\nweb: "+web+" passed") {
		t.Errorf("note %q", n)
	}
}
