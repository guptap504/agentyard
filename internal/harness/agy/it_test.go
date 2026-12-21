package agy_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness/agy"
	"github.com/guptap504/agentyard/internal/ittest"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/wire"
)

// TestITAgy is one real agy agent end to end, with no Google call and no
// quota: agy's model is P9's fakegemini, run inside the VM
// (GOOGLE_GEMINI_BASE_URL), and its API key a fake one bound with
// --secret-file/--credential as in api_key mode.
//
//   - template: the plan's agy layer (agy.LayerScript: the pinned
//     tarball, sha-checked) on the shared IT template, closed and packed
//     as the plan's template;
//   - the broker on the real smolvm and a throwaway Rex server, with the
//     agy renderer;
//   - a task sent to the stopped agent spawns it with the envelope as -i:
//     SessionStart (the brief and instructions injected) → the prompt
//     (PreInvocation 0 confirms delivery) → the a2a_reply tool round trip
//     through the guest MCP server → Stop → idle;
//   - a second task is typed into the idle pane (agy's input box parse)
//     and confirmed the same way.
//
// It cleans up its VMs, the pack and the storage seed smolvm made from it.
// AGENTYARD_IT_AGY_TAR_DIR may hold the tarball already (else it's
// downloaded, 116 MB).
func TestITAgy(t *testing.T) {
	ittest.Require(t)
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	const name, lead = "smtest-agy-1", "smtest-agy-l"
	home, err := os.MkdirTemp("", "smta-") // short: socket paths must fit in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
	guestDir := filepath.Join(home, "guest")
	buildGuest(t, guestDir)

	t.Setenv("AGENTYARD_IT_AGY_KEY", "fake-gemini-key-for-the-it")
	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: agy, model: gemini-3.1-pro, description: "agy under test", instructions: "AGENTYARD-IT-INSTRUCTIONS: answer tersely.", auth: { agy: { api_key: "env:AGENTYARD_IT_AGY_KEY" } } }
  %s: { path: %s }
peers:
  %s: [%s]
  %s: [%s]
`, name, ws, lead, ws2, name, lead, lead, name)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(mesh, name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.PlanSpawn(s, spec.Env{Dir: home, TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if p.AuthMode != spec.AuthAPIKey {
		t.Fatalf("auth mode %s", p.AuthMode)
	}
	itAgyTemplate(t, p.Template, agyTarDir(t))

	rx := startITRex(t)
	vm := smolvm.New(home)
	// lead gets spawned too: the replies are typed into its pane.
	t.Cleanup(func() { vm.Delete(context.Background(), name+"-agent"); vm.Delete(context.Background(), lead+"-agent") })
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx.addr))
	r := &render.Renderer{VM: vm, Home: home, Creds: &creds.Projector{Home: home, Getenv: os.Getenv}}
	b, err := broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", VM: vm, Rex: rd, Templates: &template.Builder{VM: vm}, Harness: r,
		Audit: aud, LaunchArgv: withFakeGemini, Checkpoints: noCheckpoints{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}

	live := func() registry {
		l, _ := b.Live(ctx)
		return registry{st: l[name].State, why: string(l[name].StateReason)}
	}
	capture := func() (driver.Capture, string, error) {
		id, ok, err := rd.FindSession(ctx, name)
		if err != nil || !ok {
			return driver.Capture{}, "", fmt.Errorf("no session (%v)", err)
		}
		wins, err := rd.Layout(ctx, id)
		if err != nil {
			return driver.Capture{}, "", err
		}
		for _, w := range wins {
			for _, blk := range w.Blocks {
				if c, err := rd.Capture(ctx, blk); err == nil {
					return c, blk, nil
				}
			}
		}
		return driver.Capture{}, "", errors.New("no block")
	}
	screenVT := func() string {
		c, _, err := capture()
		if err != nil {
			return err.Error()
		}
		return c.VT
	}
	call := func(method string, params any) wire.Task {
		t.Helper()
		raw, _ := json.Marshal(params)
		res, err := b.Call(ctx, lead, method, raw, nil)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		out, _ := json.Marshal(res)
		var task wire.Task
		json.Unmarshal(out, &task)
		return task
	}
	waitTask := func(id string, d time.Duration) wire.Task {
		t.Helper()
		deadline := time.Now().Add(d)
		for {
			tk := call(wire.MethodGetTask, wire.TaskIDParams{TaskID: id})
			if tk.Status == wire.TaskCompleted || tk.Status == wire.TaskFailed {
				return tk
			}
			if time.Now().After(deadline) || live().st == state.Error {
				diag, _ := vm.Output(ctx, name+"-agent", smolvm.ExecOpts{User: "root"}, []string{"sh", "-c",
					`ps -eo pid,user,args | grep -v ']$'; ls -la /opt/agentyard /state; tail -c 3000 /state/fakegemini.jsonl; for p in $(pgrep -f antigravity); do tr '\0' '\n' < /proc/$p/environ | grep -E 'GEMINI|HOME'; done; cat /state/fakegemini.out`})
				t.Fatalf("task %s still %s (agent %+v); screen:\n%s\nguest:\n%s", id, tk.Status, live(), plain(screenVT()), diag)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	no := false
	reply := func(task, summary string) string {
		return fmt.Sprintf(`CALL:a2a_reply:{"toolSummary":"reply","task_id":%q,"summary":%q}`, task, summary)
	}

	// 1. A task for the stopped agent spawns it, the envelope as -i.
	t0 := time.Now()
	t1 := call(wire.MethodSendTask, wire.SendTaskParams{Peer: name, Message: reply("t-1", "done from agy"), Wait: &no})
	if t1.TaskID != "t-1" {
		t.Fatalf("send_task = %+v", t1)
	}
	got := waitTask("t-1", 4*time.Minute)
	t.Logf("t-1 %s in %s: %q", got.Status, time.Since(t0).Round(time.Millisecond), got.Summary)
	if got.Status != wire.TaskCompleted || !strings.Contains(got.Summary, "done from agy") {
		t.Fatalf("t-1 = %+v", got)
	}
	itWait(t, 30*time.Second, func() bool { return live().st == state.Idle })
	// agy's input box, empty and with text in it: what delivery reads.
	c, blk, err := capture()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("idle: rows %d cursor %d,%d; screen:\n%s", c.Rows, c.CursorRow, c.CursorCol, plain(c.VT))
	saveVT(t, "agy-idle", c)
	if res := screen.ClassifyWith(screen.NewPrompt(agy.Adapter{}.Status().Prompt.Mark, agy.Adapter{}.Status().Prompt.CursorCol), c.VT, c.Rows, c.CursorRow, c.CursorCol); res.Box != state.BoxEmpty {
		t.Errorf("idle box = %+v", res)
	}
	if err := rd.Write(ctx, blk, "hello agy"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	c, _, _ = capture()
	t.Logf("typed: rows %d cursor %d,%d", c.Rows, c.CursorRow, c.CursorCol)
	saveVT(t, "agy-typed", c)
	if res := screen.ClassifyWith(screen.NewPrompt(agy.Adapter{}.Status().Prompt.Mark, agy.Adapter{}.Status().Prompt.CursorCol), c.VT, c.Rows, c.CursorRow, c.CursorCol); res.Box != state.BoxText || res.Text != "hello agy" {
		t.Errorf("typed box = %+v", res)
	}
	rd.Write(ctx, blk, strings.Repeat("\x7f", len("hello agy")))
	time.Sleep(time.Second)
	c, _, _ = capture()
	if res := screen.ClassifyWith(screen.NewPrompt(agy.Adapter{}.Status().Prompt.Mark, agy.Adapter{}.Status().Prompt.CursorCol), c.VT, c.Rows, c.CursorRow, c.CursorCol); res.Box != state.BoxEmpty {
		t.Errorf("cleared box = %+v (cursor %d,%d)", res, c.CursorRow, c.CursorCol)
	}

	// 2. A second task is typed into the idle pane.
	t2 := call(wire.MethodSendTask, wire.SendTaskParams{Peer: name, Message: reply("t-2", "typed and done"), Wait: &no})
	got = waitTask(t2.TaskID, 2*time.Minute)
	if got.Status != wire.TaskCompleted || !strings.Contains(got.Summary, "typed and done") {
		t.Fatalf("t-2 = %+v", got)
	}
	itWait(t, 30*time.Second, func() bool { return live().st == state.Idle })

	// What the model saw, and what the broker heard.
	log, _ := os.ReadFile(filepath.Join(s.StateDir(home), "fakegemini.jsonl"))
	for _, want := range []string{"agentyard brief", "mcp_agentyard_a2a_reply", "AGENTYARD-IT-INSTRUCTIONS", "\"api_key_header\":true"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("fakegemini's requests lack %q", want)
		}
	}
	entries, err := aud.Query(ctx, audit.Filter{Agent: name})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range entries {
		k := e.Kind
		if ev, ok := e.Detail["event"].(string); ok {
			k += ":" + ev
		}
		kinds = append(kinds, k)
	}
	t.Logf("audit (%s): %v", name, kinds)
	for _, want := range []string{"spawned", "hook:SessionStart", "delivered", "typed"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("audit lacks %s", want)
		}
	}

	// The key never reaches the guest: only the placeholder.
	out, err := vm.Output(ctx, name+"-agent", smolvm.ExecOpts{User: "root"}, []string{"sh", "-c",
		`grep -rlas fake-gemini-key-for-the-it /state /home /etc /tmp /run 2>/dev/null | wc -l; for f in /proc/[0-9]*/environ; do tr '\0' '\n' < "$f"; done 2>/dev/null | grep -c '^GEMINI_API_KEY=SMOL_PLACEHOLDER_'`})
	t.Logf("key in guest files / placeholder envs: %s", strings.Fields(string(out)))
	if f := strings.Fields(string(out)); err != nil || len(f) != 2 || f[0] != "0" || f[1] == "0" {
		t.Errorf("guest scan = %q (%v)", out, err)
	}
	if err := b.Stop(name); err != nil {
		t.Error(err)
	}
}

type registry struct {
	st  state.State
	why string
}

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }

// withFakeGemini starts fakegemini in the VM before agy and points agy at
// it: the agy command after the exec's "--" runs under a small sh.
func withFakeGemini(argv []string) []string {
	i := slices.Index(argv, "agy")
	if i < 0 {
		return argv
	}
	// A second start (a restart) can't bind the port and exits.
	sh := `(nohup /opt/agentyard/fakegemini -log /state/fakegemini.jsonl >>/state/fakegemini.out 2>&1 &); sleep 0.3; GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:8089 exec "$0" "$@"`
	return append(append(slices.Clone(argv[:i]), "sh", "-c", sh), argv[i:]...)
}

// buildGuest builds the linux/arm64 agentyard binary and P9's fakegemini
// into dir (the guest dir every VM mounts at /opt/agentyard).
func buildGuest(t *testing.T, dir string) {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(here), "..", "..", "..")
	fg := fakeGeminiSrc(t, filepath.Join(repo, "internal", "harness", "agy", "testdata", "fakegemini", "main.go"))
	for _, b := range []struct{ dir, pkg, out string }{
		{repo, "./cmd/agentyard", "agentyard"},
		{fg, ".", "fakegemini"},
	} {
		cmd := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(dir, b.out), b.pkg)
		cmd.Dir = b.dir
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=arm64")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", b.pkg, err, out)
		}
	}
}

// fakeGeminiSrc copies P9's fakegemini (testdata keeps it as P9 wrote it) into a
// module of its own, with one change: a CALL's JSON args end where the
// first JSON value does, since agentyard's envelope follows the message
// (P9's took everything up to the last "}" of the turn).
func fakeGeminiSrc(t *testing.T, src string) string {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	const old = `			if e := strings.LastIndex(js, "}"); e >= 0 {
				js = js[:e+1]
			}
			var args map[string]any
			if err := json.Unmarshal([]byte(js), &args); err != nil {`
	const repl = `			var args map[string]any
			if err := json.NewDecoder(strings.NewReader(js)).Decode(&args); err != nil {`
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s: the CALL parse changed; update fakeGeminiSrc", src)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte(strings.Replace(string(b), old, repl, 1)), 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fakegemini\n\ngo 1.24\n"), 0o644)
	return dir
}

// agyTarDir is a host dir holding the pinned tarball, checked.
func agyTarDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("AGENTYARD_IT_AGY_TAR_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	arch := runtime.GOARCH // smolvm's guest is the host's architecture
	path := filepath.Join(dir, agy.TarballName(arch))
	if _, err := os.Stat(path); err != nil {
		t.Logf("downloading agy %s (116 MB)", agy.Version)
		resp, err := http.Get(agy.TarballURL(agy.Version, arch))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(f, resp.Body); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	sum, err := fileSHA256(path)
	if err != nil || sum != agy.Tarball(agy.Version, arch) {
		t.Fatalf("%s: sha256 %s (%v)", path, sum, err)
	}
	return dir
}

// itAgyTemplate layers agy (agy.LayerScript, the tarball from tarDir)
// onto the shared IT template, closes it to the network and packs it as
// the plan's template: the template build's agy step, minus the base.
func itAgyTemplate(t *testing.T, p spec.TemplatePlan, tarDir string) {
	t.Helper()
	have, _ := filepath.Glob(filepath.Join(ittest.Home(t), "templates", "*.smolmachine"))
	if len(have) == 0 {
		t.Skip("no template in the IT home: run another IT test first (go test -run IT ./internal/template)")
	}
	script, err := agy.LayerScript(agy.Version)
	if err != nil {
		t.Fatal(err)
	}
	seedsBefore := seeds()
	const build = "smtest-agy-tb"
	sm := func(args ...string) {
		t.Helper()
		start := time.Now()
		out, err := exec.Command("smolvm", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("smolvm %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		t.Logf("smolvm %s (%s)", strings.Join(args[:min(len(args), 2)], " "), time.Since(start).Round(time.Millisecond))
	}
	exec.Command("smolvm", "machine", "delete", "--name", build, "-f").Run()
	t.Cleanup(func() {
		exec.Command("smolvm", "machine", "delete", "--name", build, "-f").Run()
		// The pack and the storage seeds smolvm made for this test (the
		// base's, if it had none, and the pack's); never one that was
		// there before.
		os.Remove(p.Path)
		for _, d := range seeds() {
			if !slices.Contains(seedsBefore, d) {
				os.RemoveAll(d)
				os.Remove(d + ".lock")
			}
		}
	})
	sm("machine", "create", "--name", build, "--from", have[0], "-u", "root", "-v", tarDir+":"+agy.TarMount+":ro")
	sm("machine", "start", "--name", build)
	sm("machine", "exec", "--name", build, "-u", "root", "--", "sh", "-euc", script)
	sm("machine", "stop", "--name", build)
	sm("machine", "update", "--name", build, "--outbound-localhost-only")
	os.MkdirAll(filepath.Dir(p.Path), 0o700)
	sm("pack", "create", "--from-vm", build, "-o", strings.TrimSuffix(p.Path, ".smolmachine"))
	sm("machine", "delete", "--name", build, "-f")
}

func seeds() []string {
	m, _ := filepath.Glob(filepath.Join(smolvm.SeedsDir(smolvm.CacheDir()), "v*-auto"))
	return m
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// itRex is a throwaway Rex server.
type itRex struct{ addr string }

func startITRex(t *testing.T) itRex {
	t.Helper()
	dir, err := os.MkdirTemp("", "smtr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	addr := "unix://" + filepath.Join(dir, "rx.sock")
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { srv.Process.Signal(syscall.SIGTERM); srv.Wait() }) })
	itWait(t, 10*time.Second, func() bool {
		out, _ := exec.Command("rex", "-S", addr, "--autostart=false", "api", "call", "server.status").CombinedOutput()
		return strings.Contains(string(out), "instance_id")
	})
	return itRex{addr: addr}
}

func itWait(t *testing.T, d time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s", d)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// saveVT keeps a capture for screen fixtures, in the test's temp dir
// unless AGENTYARD_IT_AGY_SCREENS names one.
func saveVT(t *testing.T, name string, c driver.Capture) {
	dir := os.Getenv("AGENTYARD_IT_AGY_SCREENS")
	if dir == "" {
		return
	}
	vt := c.VT
	if c.CursorRow != 0 {
		vt += fmt.Sprintf("\x1b[%d;%dH", c.CursorRow, c.CursorCol)
	}
	os.WriteFile(filepath.Join(dir, name+".vt"), []byte(vt), 0o600)
	os.WriteFile(filepath.Join(dir, name+".meta"), []byte(fmt.Sprintf("rows=%d cursor=%d,%d\n", c.Rows, c.CursorRow, c.CursorCol)), 0o600)
}

// plain strips escape sequences from a VT capture, for logs.
func plain(vt string) string {
	var b strings.Builder
	sc := bufio.NewScanner(strings.NewReader(vt))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		var out []rune
		rs := []rune(line)
		for i := 0; i < len(rs); i++ {
			if rs[i] == 0x1b {
				j := i + 1
				if j < len(rs) && rs[j] == '[' {
					for j++; j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e); j++ {
					}
				} else if j < len(rs) && rs[j] == ']' {
					for ; j < len(rs) && rs[j] != 0x07; j++ {
					}
				}
				i = j
				continue
			}
			out = append(out, rs[i])
		}
		b.WriteString(strings.TrimRight(string(out), " ") + "\n")
	}
	return b.String()
}
