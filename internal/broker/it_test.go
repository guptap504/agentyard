package broker

// TestITTabs runs the broker on the real drivers (smolvm, a throwaway Rex
// server) with a shell in place of the harness (no Claude): the agent
// window, agentyard shell's VM and host windows, the spec's windows, a plain
// tab replaced by a VM shell, an undone close, and a stop that keeps a
// session with other windows. It needs AGENTYARD_IT=1, smolvm, rex and a
// template in the shared IT home (any other IT test builds one).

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
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// itRex is a throwaway Rex server: its address and a rex CLI on it.
type itRex struct {
	addr string
	run  func(args ...string) (string, error)
}

func startITRex(t *testing.T) itRex {
	t.Helper()
	addr := testkit.StartRex(t)
	return itRex{addr: addr, run: func(args ...string) (string, error) {
		out, err := exec.Command("rex", append([]string{"-S", addr, "--autostart=false"}, args...)...).CombinedOutput()
		return string(out), err
	}}
}

func itWait(t *testing.T, d time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s", d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// itTemplate links a template from the shared IT home as the plan's
// template, so no build is needed (the test is about tabs, not templates).
func itTemplate(t *testing.T, p spec.TemplatePlan) {
	t.Helper()
	have, _ := filepath.Glob(filepath.Join(testkit.ITHome(t), "templates", "*.smolmachine"))
	if len(have) == 0 {
		t.Skip("no template in the IT home: run another IT test first (go test -run IT ./internal/template)")
	}
	os.MkdirAll(filepath.Dir(p.Path), 0o700)
	if err := os.Link(have[0], p.Path); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	os.WriteFile(template.ClosedMark(p.Path), []byte("no-net\n"), 0o644) // else it's built again
	itGuest(t, filepath.Dir(filepath.Dir(p.Path)))
	layers := filepath.Join(filepath.Dir(filepath.Dir(p.Path)), layer.Dir)
	if err := os.Symlink(filepath.Join(testkit.ITHome(t), layer.Dir), layers); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
}

// itGuest puts the guest build in home, where VMs find it.
func itGuest(t *testing.T, home string) {
	t.Helper()
	built, _ := filepath.Abs(filepath.Join("..", "..", "bin", "linux-"+runtime.GOARCH, "agentyard"))
	os.MkdirAll(filepath.Join(home, "guest"), 0o700)
	if b, err := os.ReadFile(built); err != nil {
		t.Skip("no guest build: make guest")
	} else if err := os.WriteFile(filepath.Join(home, "guest", "agentyard"), b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// itLauncher has windows run through the agentyard AGENTYARD_IT_EXE names:
// this test's binary isn't one.
func itLauncher(t *testing.T) {
	t.Helper()
	exe := os.Getenv("AGENTYARD_IT_EXE")
	if exe == "" {
		t.Skip("AGENTYARD_IT_EXE names no agentyard for this machine")
	}
	prev := spec.HostLauncher
	spec.HostLauncher = exe
	t.Cleanup(func() { spec.HostLauncher = prev })
}

// shellForHarness puts bash where the harness would run.
func shellForHarness(argv []string) []string {
	if i := slices.Index(argv, "claude"); i > 0 {
		return append(append([]string(nil), argv[:i]...), "/bin/bash", "-l")
	}
	return argv
}

func TestITTabs(t *testing.T) {
	testkit.RequireIT(t)
	itLauncher(t)
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	const name = "smtest-tabs-b"
	home := testkit.ShortDir(t)
	ws := filepath.Join(home, "ws")
	gitRepo(t, ws)
	os.MkdirAll(filepath.Join(home, "guest"), 0o700)
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(filepath.Join(home, "secrets", "claude-access-token"), []byte("not-a-token\n"), 0o600) // smolvm wants the file; nothing reads it
	mesh, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  "+name+": { path: "+ws+", windows: { logs: [sh, -c, 'uname -s; id -un; pwd; exec sleep 600'], mac: { host: true } } }\n"), os.Getenv("HOME"))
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
	itTemplate(t, p.Template)
	rx := startITRex(t)
	vm := smolvm.New(home)
	t.Cleanup(func() { vm.Delete(context.Background(), name+"-agent") })
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx.addr))
	b, err := New(Config{Dir: home, Mesh: mesh, TZ: "UTC", VM: vm, Rex: rd, Templates: &template.Builder{VM: vm}, Harness: &fake.Harness{}, Audit: aud, LaunchArgv: shellForHarness})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	ctx := context.Background()

	agentBlock := func() driver.Block {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.agents[name].block
	}
	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	itWait(t, 3*time.Minute, func() bool { return agentBlock().ID != "" })
	blk := agentBlock()
	t.Logf("agent window up in %s", time.Since(t0).Round(time.Millisecond))
	b.Hook(name, wire.HookParams{Event: "SessionStart", Input: []byte(`{"source":"startup"}`)}, time.Now())

	screen := func(block string) string {
		c, err := rd.Capture(ctx, block)
		if err != nil {
			return "capture: " + err.Error()
		}
		return c.VT
	}
	run := func(block, cmd string) string {
		t.Helper()
		// Wait for the shell's prompt: input typed before it's up is lost.
		last, stable := "", 0
		itWait(t, 30*time.Second, func() bool {
			cur := strings.TrimSpace(screen(block))
			if cur != "" && cur == last {
				stable++
			} else {
				stable = 0
			}
			last = cur
			return stable >= 10
		})
		mark := fmt.Sprintf("done-%d", time.Now().UnixNano())
		if err := rd.Write(ctx, block, cmd+"; echo "+mark+"\r"); err != nil {
			t.Fatal(err)
		}
		var out string
		deadline := time.Now().Add(20 * time.Second)
		unwrap := func(v string) string { return strings.NewReplacer("\r", "", "\n", "").Replace(v) } // long lines wrap
		for out = unwrap(screen(block)); strings.Count(out, mark) < 2; out = unwrap(screen(block)) {
			if time.Now().After(deadline) {
				t.Fatalf("%q in %s: no answer; screen:\n%s", cmd, shortID(block), out)
			}
			time.Sleep(50 * time.Millisecond)
		}
		return out
	}
	inVM := func(what, block string) {
		t.Helper()
		out := run(block, "echo \"[$(uname -s) $(id -un) $(pwd) TZ=$TZ]\"")
		if !strings.Contains(out, "[Linux agent /workspace TZ=UTC]") {
			t.Errorf("%s isn't a VM shell as agent in /workspace:\n%s", what, out)
		}
	}
	inVM("the agent window (bash in place of claude)", blk.ID)

	// The spec's windows, opened with the agent: logs in the VM, mac on the Mac.
	var wins []driver.Window
	itWait(t, 30*time.Second, func() bool {
		wins, _ = rd.Layout(ctx, blk.SessionID)
		return len(wins) == 3
	})
	for _, w := range wins {
		switch w.Label {
		case "logs":
			itWait(t, 20*time.Second, func() bool { return strings.Contains(screen(w.Blocks[0]), "/workspace") })
			if out := screen(w.Blocks[0]); !strings.Contains(out, "Linux") || !strings.Contains(out, "agent") {
				t.Errorf("logs window:\n%s", out)
			}
		case "mac":
			out := run(w.Blocks[0], "echo \"[$(uname -s) $(pwd)]\"")
			if !strings.Contains(out, "[Darwin "+ws+"]") && !strings.Contains(out, "[Darwin /private"+ws+"]") {
				t.Errorf("mac window:\n%s", out)
			}
		}
	}

	// agentyard shell: a VM login shell; agentyard shell -- cmd.
	sh, err := b.OpenWindow(name, WindowSpec{Focus: true})
	if err != nil {
		t.Fatal(err)
	}
	inVM("agentyard shell", sh.Block.ID)
	if out := run(sh.Block.ID, "echo \"[home=$HOME shell=$SHELL]\""); !strings.Contains(out, "[home=/home/agent shell=/bin/bash]") {
		t.Errorf("shell env:\n%s", out)
	}

	// A plain tab, as Rex.app's new tab opens it (no command: the Mac's
	// login shell), becomes a VM shell before anyone types.
	// replaced waits until the window (by label or ID) holds one block, a
	// VM tab of the daemon's in place of plain.
	replaced := func(label, plain string) (string, time.Duration) {
		t.Helper()
		start := time.Now()
		var nb string
		itWait(t, 15*time.Second, func() bool {
			ws, _ := rd.Layout(ctx, blk.SessionID)
			for _, w := range ws {
				if (w.Label != label && w.ID != label) || len(w.Blocks) != 1 || w.Blocks[0] == plain {
					continue
				}
				b.mu.Lock()
				k := b.agents[name].tabs[w.Blocks[0]]
				b.mu.Unlock()
				if k == tabVM {
					nb = w.Blocks[0]
					return true
				}
			}
			return false
		})
		return nb, time.Since(start)
	}
	replacedAudit := func(plain string) bool {
		es, _ := aud.Query(ctx, audit.Filter{Kind: "tab_replaced"})
		for _, e := range es {
			if e.Detail["replaced"] == plain {
				return true
			}
		}
		return false
	}
	out, err := rx.run("window", "new", "-s", name, "plain", "--json")
	if err != nil {
		t.Fatal(out)
	}
	plain := jsonField(t, out, "block_ids")
	created := time.Now()
	nb, _ := replaced("plain", plain)
	if !replacedAudit(plain) {
		t.Error("no tab_replaced audit for the plain tab")
	}
	t.Logf("plain tab replaced %s after its window new returned", time.Since(created).Round(time.Millisecond))
	inVM("the replaced tab", nb)

	// A tab with a command of its own is left alone.
	out, _ = rx.run("window", "new", "-s", name, "top", "--json", "--", "sleep", "600")
	own := jsonField(t, out, "block_ids")
	time.Sleep(time.Second)
	b.mu.Lock()
	if k := b.agents[name].tabs[own]; k != tabOwn {
		t.Errorf("own command tab = %q", k)
	}
	b.mu.Unlock()

	// Rex.app's undoable close before the replacement, then undo: the tab
	// comes back (only window_created) and is replaced then.
	lua := filepath.Join(home, "undo.lua")
	os.WriteFile(lua, []byte(`local sid = rex.args.sid
rex.call("session.attach", {session_id=sid})
local w = rex.call("session.new_window", {session_id=sid, layout={block={flavor="com.superlogical.terminal.shell"}}})
rex.call("session.close_window", {session_id=sid, window_id=w.window_id, undoable=true})
rex.sleep(1.5)
rex.call("client.undo_close", {})
rex.sleep(0.2)
return w.block_ids[1] .. " " .. w.window_id
`), 0o600)
	out, err = rx.run("do", "-s", blk.SessionID, lua, "sid="+blk.SessionID)
	if err != nil {
		t.Fatalf("rex do: %v %s", err, out)
	}
	undone, undoWin, _ := strings.Cut(strings.Trim(strings.TrimSpace(out), `"`), " ")
	nb2, took := replaced(undoWin, undone)
	if !replacedAudit(undone) {
		t.Error("no tab_replaced audit for the undone tab")
	}
	t.Logf("undone tab %s replaced %s after the undo", shortID(undone), took.Round(time.Millisecond))
	inVM("the tab brought back by undo", nb2)

	// No plain Mac shell is left in the session but the mac window.
	ws2, _ := rd.Layout(ctx, blk.SessionID)
	for _, w := range ws2 {
		for _, id := range w.Blocks {
			pr, err := rd.Process(ctx, blk.SessionID, id)
			if err == nil && pr.Shell && w.Label != "mac" {
				t.Errorf("window %s block %s is a plain shell: %+v", w.Label, shortID(id), pr)
			}
		}
	}

	// Closing and exiting other tabs is never the agent's stop or crash.
	rd.CloseBlock(ctx, blk.SessionID, nb)
	run(sh.Block.ID, "true")
	rd.Write(ctx, sh.Block.ID, "exit\r")
	time.Sleep(2 * time.Second)
	if got := agentBlock(); got.ID != blk.ID {
		t.Fatalf("the agent block changed: %+v", got)
	}
	if m, _ := vm.Machine(ctx, name+"-agent"); !m.Running {
		t.Fatal("closing other tabs stopped the VM")
	}

	// Stop: the agent's window goes, the VM stops, and the session stays
	// (the mac window is still open).
	if err := b.Stop(name); err != nil {
		t.Fatal(err)
	}
	if m, _ := vm.Machine(ctx, name+"-agent"); m.Running {
		t.Error("stop left the VM running")
	}
	if out, _ := rx.run("session", "ls"); !strings.Contains(out, name) {
		t.Errorf("stop removed a session with a mac window:\n%s", out)
	}
	time.Sleep(time.Second)
	left, _ := rd.Layout(ctx, blk.SessionID)
	var labels []string
	for _, w := range left {
		labels = append(labels, w.Label)
	}
	t.Logf("windows left after the stop: %q (VM tabs end with the VM)", labels)
	if es, _ := aud.Query(ctx, audit.Filter{Kind: "tab_replaced"}); len(es) != 2 {
		t.Errorf("tab_replaced audits = %d", len(es))
	}
}

func jsonField(t *testing.T, out, field string) string {
	t.Helper()
	i := strings.Index(out, `"`+field+`"`)
	if i < 0 {
		t.Fatalf("no %s in %s", field, out)
	}
	rest := out[i:]
	j := strings.Index(rest, `"block:`)
	if j < 0 {
		t.Fatalf("no block id in %s", out)
	}
	rest = rest[j+1:]
	return rest[:strings.Index(rest, `"`)]
}

// itRexTemplate layers the Rex server (spec.RexLayerScript, with the .deb
// from $AGENTYARD_IT_REX_DEB_DIR if set) onto the shared IT template, then
// closes it to the network and packs it as the plan's template: the same
// steps as a template build, minus the base layers.
func itRexTemplate(t *testing.T, p spec.TemplatePlan, version string) {
	t.Helper()
	have, _ := filepath.Glob(filepath.Join(testkit.ITHome(t), "templates", "*.smolmachine"))
	if len(have) == 0 {
		t.Skip("no template in the IT home: run another IT test first (go test -run IT ./internal/template)")
	}
	itGuest(t, filepath.Dir(filepath.Dir(p.Path)))
	script, err := spec.RexLayerScript(version)
	if err != nil {
		t.Fatal(err)
	}
	const build = "smtest-tabs-rb"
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
	t.Cleanup(func() { exec.Command("smolvm", "machine", "delete", "--name", build, "-f").Run() })
	create := []string{"machine", "create", "--name", build, "--from", have[0], "-u", "root", "--allow-host", "pkgs.superlogical.com", "--allow-host", "dl.superlogical.com"}
	if d := os.Getenv("AGENTYARD_IT_REX_DEB_DIR"); d != "" {
		create = append(create, "-v", d+":"+spec.RexDebMount+":ro")
	}
	sm(create...)
	sm("machine", "start", "--name", build)
	sm("machine", "exec", "--name", build, "-u", "root", "--", "sh", "-euc", script)
	sm("machine", "stop", "--name", build)
	sm("machine", "update", "--name", build, "--no-net")
	os.MkdirAll(filepath.Dir(p.Path), 0o700)
	sm("pack", "create", "--from-vm", build, "-o", strings.TrimSuffix(p.Path, ".smolmachine"))
	os.WriteFile(template.ClosedMark(p.Path), []byte("no-net\n"), 0o644) // packed closed: a cached template
	sum, err := testkit.FileSHA256(p.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The pack and the storage seed smolvm made from it (registered
		// after the machines made from it are deleted: they're clones).
		os.Remove(p.Path)
		seeds, _ := filepath.Glob(filepath.Join(smolvm.SeedsDir(smolvm.CacheDir()), "v*-"+sum+"-*"))
		for _, d := range seeds {
			os.RemoveAll(d)
		}
	})
}

// TestITRexVM: rex: vm on the real drivers. The session and the agent
// window live on the Rex server in the VM, reached through the exposed
// socket; every tab is Linux, as agent, in /workspace; the agent can't
// reach the server; the closed template plus the agent's allowlist lets
// the allowed host through and nothing else; a VM stopped under the agent
// is noticed (server gone, no child_exited) and the next start comes back
// in the restored session with the cut-off block closed.
func TestITRexVM(t *testing.T) {
	testkit.RequireIT(t)
	itLauncher(t)
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	version := spec.HostRexVersion()
	if _, ok := spec.RexDebs[version]; !ok {
		t.Skipf("no pinned Linux package for the host's Rex %q", version)
	}
	const name = "smtest-tabs-v"
	home := testkit.ShortDir(t)
	ws := filepath.Join(home, "ws")
	gitRepo(t, ws)
	os.MkdirAll(filepath.Join(home, "guest"), 0o700)
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(filepath.Join(home, "secrets", "claude-access-token"), []byte("not-a-token\n"), 0o600)
	mesh, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  "+name+": { path: "+ws+", rex: vm, windows: { sh: {}, mac: { host: true } } }\n"), os.Getenv("HOME"))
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
	itRexTemplate(t, p.Template, version)
	rx := startITRex(t) // the "host" server: nothing of this agent's may land on it
	vm := smolvm.New(home)
	t.Cleanup(func() { vm.Delete(context.Background(), name+"-agent") })
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	var vmRex driver.Rex
	b, err := New(Config{Dir: home, Mesh: mesh, TZ: "UTC", VM: vm, Rex: rex.New(rex.WithServer(rx.addr)),
		VMRex: func(server string) driver.Rex {
			if server != spec.RexServerAddr(home, name) {
				t.Errorf("VM server %s", server)
			}
			vmRex = rex.New(rex.WithServer(server))
			return vmRex
		},
		Templates: &template.Builder{VM: vm}, Harness: &fake.Harness{}, Audit: aud, LaunchArgv: shellForHarness})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	ctx := context.Background()
	agentBlock := func() driver.Block {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.agents[name].block
	}
	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	itWait(t, 3*time.Minute, func() bool { return agentBlock().ID != "" })
	blk := agentBlock()
	t.Logf("agent window up on the VM's server in %s", time.Since(t0).Round(time.Millisecond))
	if out, _ := rx.run("session", "ls"); strings.Contains(out, name) {
		t.Errorf("the session is on the host server:\n%s", out)
	}
	if fi, err := os.Stat(spec.RexSocketPath(home, name)); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("no exposed socket: %v", err)
	}
	vmrx := func(args ...string) (string, error) {
		out, err := exec.Command("rex", append([]string{"-S", spec.RexServerAddr(home, name), "--autostart=false"}, args...)...).CombinedOutput()
		return string(out), err
	}
	screen := func(block string) string {
		c, err := vmRex.Capture(ctx, block)
		if err != nil {
			return "capture: " + err.Error()
		}
		return strings.NewReplacer("\r", "", "\n", "").Replace(c.VT)
	}
	run := func(block, cmd string) string {
		t.Helper()
		last, stable := "", 0
		itWait(t, 30*time.Second, func() bool {
			cur := strings.TrimSpace(screen(block))
			if cur != "" && cur == last {
				stable++
			} else {
				stable = 0
			}
			last = cur
			return stable >= 10
		})
		mark := fmt.Sprintf("done-%d", time.Now().UnixNano())
		vmRex.Write(ctx, block, cmd+"; echo "+mark+"\r")
		deadline := time.Now().Add(30 * time.Second)
		out := screen(block)
		for ; strings.Count(out, mark) < 2; out = screen(block) {
			if time.Now().After(deadline) {
				t.Fatalf("%q: no answer; screen:\n%s", cmd, out)
			}
			time.Sleep(50 * time.Millisecond)
		}
		return out
	}
	who := "echo \"[$(uname -s) $(id -un) $(pwd) TZ=$TZ]\""
	if out := run(blk.ID, who); !strings.Contains(out, "[Linux agent /workspace TZ=UTC]") {
		t.Errorf("agent window:\n%s", out)
	}
	// A plain tab, as Rex.app (attached to the VM's server) would open it.
	out, err := vmrx("window", "new", "-s", name, "plain", "--json")
	if err != nil {
		t.Fatal(out)
	}
	plain := jsonField(t, out, "block_ids")
	if out := run(plain, who); !strings.Contains(out, "[Linux agent /workspace TZ=UTC]") {
		t.Errorf("plain tab:\n%s", out)
	}
	// The agent can't reach the server, or start one of its own.
	if out := run(plain, "test -r "+spec.RexSocket+" && echo REACH-YES || echo REACH-NO; rex ls >/dev/null 2>&1 && echo RLS-YES || echo RLS-NO"); !strings.Contains(out, "REACH-NO") || !strings.Contains(out, "RLS-NO") || strings.Count(out, "REACH-YES") > 1 || strings.Count(out, "RLS-YES") > 1 { // once: the command line
		t.Errorf("the agent reaches the server:\n%s", out)
	} else {
		t.Logf("from a tab: socket not readable, rex ls fails")
	}
	// Closed by default: the allowlisted host answers, others don't.
	if out := run(plain, "curl -s -m 15 -o /dev/null -w 'API=%{http_code} ' https://api.anthropic.com/; curl -s -m 8 -o /dev/null https://example.com/ && echo OTHER-OPEN || echo OTHER-CLOSED"); !strings.Contains(out, "OTHER-CLOSED") || strings.Contains(out, "API=000") || !strings.Contains(out, "API=") {
		t.Errorf("egress:\n%s", out)
	} else {
		i := strings.LastIndex(out, "API=")
		t.Logf("egress from the closed template + allowlist: %s", out[i:min(len(out), i+20)])
	}
	// The spec's windows: sh is a plain tab of the VM server; mac is skipped.
	time.Sleep(time.Second)
	wins, _ := vmRex.Layout(ctx, blk.SessionID)
	var labels []string
	for _, w := range wins {
		labels = append(labels, w.Label)
	}
	if !slices.Contains(labels, "sh") || slices.Contains(labels, "mac") {
		t.Errorf("windows = %q", labels)
	}
	b.mu.Lock()
	for id, k := range b.agents[name].tabs {
		if k == tabVM && id == plain {
			t.Error("the plain tab was replaced under rex: vm")
		}
	}
	b.mu.Unlock()

	// The VM stops under the agent: the server goes away, no child_exited.
	t1 := time.Now()
	if err := vm.Stop(ctx, name+"-agent"); err != nil {
		t.Fatal(err)
	}
	itWait(t, 30*time.Second, func() bool { return agentBlock().ID == "" })
	t.Logf("VM stop noticed in %s", time.Since(t1).Round(time.Millisecond))
	b.mu.Lock()
	cut := b.agents[name].cutOff
	b.mu.Unlock()
	if cut.ID != blk.ID {
		t.Errorf("cut-off block = %+v", cut)
	}
	// Up again: the session comes back with the VM, the old agent block (a
	// plain shell now) is closed, and a new agent window opens in it.
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	itWait(t, time.Minute, func() bool { return agentBlock().ID != "" })
	blk2 := agentBlock()
	if blk2.SessionID != blk.SessionID || blk2.ID == blk.ID {
		t.Errorf("after the restart: %+v (was %+v)", blk2, blk)
	}
	time.Sleep(time.Second)
	wins, _ = vmRex.Layout(ctx, blk2.SessionID)
	for _, w := range wins {
		if slices.Contains(w.Blocks, blk.ID) {
			t.Errorf("the cut-off block is still open: %+v", wins)
		}
	}
	if out := run(blk2.ID, who); !strings.Contains(out, "[Linux agent /workspace TZ=UTC]") {
		t.Errorf("agent window after the restart:\n%s", out)
	}
	t.Logf("windows after the restart: %d", len(wins))
	if err := b.Stop(name); err != nil {
		t.Fatal(err)
	}
}
