package copilot_test

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/driver/gvisor"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness/copilot"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/relay"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/wire"
)

// itScript is the mock model's script in every Copilot IT.
func itScript(lead string) mockmodel.Script {
	return mockmodel.Script{
		Turns: []mockmodel.Turn{
			mockmodel.Say("pong one").On("ping-one"),
			mockmodel.Call("a2a_list_peers", map[string]any{}).On("peers-please"),
			mockmodel.Say("peers listed").On("peers-please"),
			mockmodel.Call("a2a_send_task", map[string]any{"peer": lead, "message": "hello lead", "wait": true}).On("long-please"),
		},
		Default: mockmodel.Say("mock reply"),
		Models:  []string{"claude-sonnet-4.6"},
	}
}

// mockLine is one model request as the in-sandbox mock logs it.
type mockLine struct {
	Time    time.Time
	Turn    int
	User    string
	Results string
	Tools   []string
	Briefed bool
	// Cancelled: the body carries a cancelled task's result (whatever
	// the mock made of the rest of it).
	Cancelled bool
}

func lineOf(r mockmodel.Request) mockLine {
	return mockLine{Time: r.Time, Turn: r.Turn, User: r.UserText, Results: fmt.Sprintf("%+v", r.ToolResults), Tools: r.Tools,
		Briefed:   strings.Contains(string(r.Body), "agentyard brief") && strings.Contains(string(r.Body), "agentyard-a2a_send_task"),
		Cancelled: strings.Contains(string(r.Body), "cancelled by ")}
}

// TestITMockServe is the mock model run inside a VM (this test binary,
// copied into the guest dir): it serves itScript on
// AGENTYARD_IT_MOCK_SERVE and logs every request to AGENTYARD_IT_MOCK_LOG.
func TestITMockServe(t *testing.T) {
	addr := os.Getenv("AGENTYARD_IT_MOCK_SERVE")
	if addr == "" {
		t.Skip("only inside a Copilot IT sandbox")
	}
	mm, err := mockmodel.Listen("127.0.0.1:0", itScript(os.Getenv("AGENTYARD_IT_MOCK_LEAD")))
	if err != nil {
		t.Fatal(err)
	}
	go http.ListenAndServe(addr, copilotAPI(mm.URL()))
	f, err := os.OpenFile(os.Getenv("AGENTYARD_IT_MOCK_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	seen := 0
	for {
		rs := mm.Requests()
		for _, r := range rs[seen:] {
			if r.API == mockmodel.APIChat {
				enc.Encode(lineOf(r))
			}
		}
		seen = len(rs)
		time.Sleep(100 * time.Millisecond)
	}
}

// TestITCopilotSandbox runs the real pinned Copilot CLI in a sandbox,
// AGENTYARD_IT_COPILOT_ISO: vm (smolvm) or devcontainer (docker), built
// from the agent's own template (the adapter's install, from GitHub):
//
//   - devcontainer: the whole subscription path, as TestITCopilotHost,
//     through the container's relay and a real swap proxy to a local front;
//   - vm: the same sign-in, through the VM's relay to the daemon's answers
//     and a fake GitHub here; the Copilot API is the mock running in the
//     VM, since a VM's egress goes to the real one.
//
// Each checks start → ready, a typed prompt → working → idle with the
// brief in the model's request, an a2a call, and a held a2a_send_task.
// AGENTYARD_IT=1, AGENTYARD_IT_EXE (agentyard for this machine), rex,
// smolvm (on macOS too: AGENTYARD_IT_GUEST_EXE and AGENTYARD_IT_GUEST_MOCK
// are then agentyard and this test binary for Linux) or docker with the devcontainer CLI (AGENTYARD_IT_NODE and
// AGENTYARD_IT_DEVCONTAINER) are needed. It removes what it made.
func TestITCopilotSandbox(t *testing.T) {
	iso := os.Getenv("AGENTYARD_IT_COPILOT_ISO")
	exe := os.Getenv("AGENTYARD_IT_EXE")
	if os.Getenv("AGENTYARD_IT") != "1" || iso == "" || exe == "" || runtime.GOOS != "linux" && (iso != spec.IsolationVM || os.Getenv("AGENTYARD_IT_GUEST_EXE") == "") {
		t.Skip("AGENTYARD_IT=1, AGENTYARD_IT_COPILOT_ISO (vm, devcontainer or gvisor) and AGENTYARD_IT_EXE run it, on Linux")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	name, lead := "smtest-copv", "smtest-copv-l"
	switch iso {
	case spec.IsolationContainer:
		name, lead = "smtest-copd", "smtest-copd-l"
	case spec.IsolationGVisor:
		name, lead = "smtest-copg", "smtest-copg-l"
	}
	home, err := os.MkdirTemp("", "smtd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
	guest := filepath.Join(home, "guest")
	os.MkdirAll(guest, 0o755)
	self, _ := os.Executable()
	copyFile(t, cmp.Or(os.Getenv("AGENTYARD_IT_GUEST_EXE"), exe), filepath.Join(guest, "agentyard"))
	copyFile(t, cmp.Or(os.Getenv("AGENTYARD_IT_GUEST_MOCK"), self), filepath.Join(guest, "copilot-mock"))

	fr := newFront(t, "http://127.0.0.1:9") // the swap proxy's isolations: replaced below
	var mm *mockmodel.Server
	if iso != spec.IsolationVM {
		mm = mockmodel.New(itScript(lead))
		t.Cleanup(mm.Close)
		fr = newFront(t, mm.URL())
	}
	login := filepath.Join(home, "host-login")
	os.WriteFile(login, []byte(fakeReal+"\n"), 0o600)
	t.Setenv(copilot.EnvLoginFile, login)
	oldLookup := copilot.LookupClient
	copilot.LookupClient = fr.client
	t.Cleanup(func() { copilot.LookupClient = oldLookup })
	px, err := swapproxy.Start(t.Context(), swapproxy.Options{Dir: filepath.Join(home, "runtime", "swap"), Hosts: spec.SwapHosts(), RootCAs: fr.pool,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, fr.addr)
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.ServeAnswers(px, home, fr.client); err != nil {
		t.Fatal(err)
	}

	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: copilot, isolation: %s, memory: 2048, permissions: skip, model: claude-sonnet-4.6, auth: { copilot: { mode: reuse } } }
  %s: { path: %s, isolation: none, approval_required: true }
peers:
  %s: [%s]
  %s: [%s]
`, name, ws, iso, lead, ws2, name, lead, lead, name)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(mesh, name)
	if err != nil {
		t.Fatal(err)
	}
	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })
	rd := rex.New(rex.WithServer(rx.addr))
	a := copilot.Adapter{}
	proj := &creds.Projector{Home: home, Getenv: os.Getenv,
		Sources: map[string]creds.Source{copilot.Name: creds.Own(a.Auth().Host, os.Getenv, creds.HostRunner, runtime.GOOS, home)}}
	hh := hostdrv.Harness{Creds: proj, Swap: func(context.Context) (hostdrv.Swapper, error) { return px, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cfg := broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: rd, Audit: aud, Checkpoints: noCheckpoints{},
		HostExe: exe, UserHome: home, HostUser: os.Getenv("USER"), HostHarness: hh,
		Progress: progress.SinkFunc(func(e progress.Event) {
			if e.Status != progress.Start {
				t.Logf("progress %s %s %s: %s", e.Agent, e.Step, e.Status, e.Msg)
			}
		}),
	}
	var b *broker.Broker
	var sandboxSh func(script string) ([]byte, error) // a script in the sandbox, as its root
	switch iso {
	case spec.IsolationVM:
		vm := smolvm.New(home)
		t.Cleanup(func() { vm.Delete(context.Background(), s.VMName()) })
		answers := daemon.NewGuestAnswers(ctx, slog.New(slog.NewTextHandler(t.Output(), nil)), fr.client, func(vm string) (string, string, bool) { return b.AnsweredCredential(vm) })
		cfg.VM, cfg.Templates = &smolvm.Ports{CLI: vm, Ctx: ctx, Answers: answers}, &template.Builder{VM: vm}
		cfg.Harness = &render.Renderer{VM: vm, Home: home, Creds: proj}
		cfg.LaunchArgv = withMock(lead)
	case spec.IsolationContainer:
		ctr := &container.CLI{Home: home, Engine: "/usr/bin/docker", Node: os.Getenv("AGENTYARD_IT_NODE"), Script: os.Getenv("AGENTYARD_IT_DEVCONTAINER"),
			Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Ctx: ctx,
			Egress: func(context.Context) (container.Egress, error) { return px, nil }}
		t.Cleanup(func() {
			ctr.Delete(context.Background(), s.VMName())
			// The template and the devcontainer CLI's image on it: this home's.
			out, _ := exec.Command("docker", "images", "-q", "--filter", "label="+spec.LabelHome+"="+spec.HomeID(home)).Output()
			for _, id := range strings.Fields(string(out)) {
				exec.Command("docker", "rmi", "-f", id).Run()
			}
		})
		cfg.VM, cfg.Templates, cfg.Harness = hostdrv.VM{}, hostdrv.Templates{}, hh // the broker's default, unused
		cfg.Container, cfg.ContainerTemplates = ctr, &template.Builder{VM: ctr}
		cfg.ContainerHarness = container.Harness{Home: home, Config: &render.Renderer{Home: home, Creds: proj},
			Swap: func(context.Context) (container.Swapper, error) { return px, nil }}
		cfg.ContainerEnv = &spec.ContainerEnv{Engine: "/usr/bin/docker", Linux: true, UID: os.Getuid(), GID: os.Getgid()}
		sandboxSh = func(script string) ([]byte, error) {
			return exec.Command("docker", "exec", s.VMName(), "sh", "-c", script).Output()
		}
	case spec.IsolationGVisor:
		// The machine's own runsc (an AppArmor profile may allow only it),
		// with a root of this test's.
		ge := &spec.GVisorEnv{Runsc: os.Getenv("AGENTYARD_IT_RUNSC"), Root: filepath.Join(home, "runsc"), Arch: runtime.GOARCH}
		gv := &gvisor.CLI{Home: home, Env: ge, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Ctx: ctx,
			Egress: func(context.Context) (relay.Egress, error) { return px, nil }}
		t.Cleanup(func() { gv.Delete(context.Background(), s.VMName()) })
		cfg.VM, cfg.Templates, cfg.Harness = hostdrv.VM{}, hostdrv.Templates{}, hh // the broker's default, unused
		cfg.GVisor, cfg.GVisorTemplates, cfg.GVisorEnv = gv, &template.Builder{VM: gv}, ge
		cfg.ContainerHarness = container.Harness{Home: home, Config: &render.Renderer{Home: home, Creds: proj},
			Swap: func(context.Context) (container.Swapper, error) { return px, nil }}
		sandboxSh = func(script string) ([]byte, error) {
			return exec.Command(ge.Runsc, append(spec.RunscGlobal(ge)[1:], "exec", s.VMName(), "sh", "-c", script)...).Output()
		}
	default:
		t.Fatalf("AGENTYARD_IT_COPILOT_ISO=%s: vm, devcontainer or gvisor", iso)
	}
	b, err = broker.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	if err := b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Stop(name) })

	requests := func() []mockLine {
		if mm != nil {
			var out []mockLine
			for _, r := range mm.Requests() {
				if r.API == mockmodel.APIChat {
					out = append(out, lineOf(r))
				}
			}
			return out
		}
		f, err := os.Open(filepath.Join(s.StateDir(home), "mock.jsonl"))
		if err != nil {
			return nil
		}
		defer f.Close()
		var out []mockLine
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var l mockLine
			if json.Unmarshal(sc.Bytes(), &l) == nil {
				out = append(out, l)
			}
		}
		return out
	}
	scenario(t, b, rd, name, lead, 20*time.Second, requests, func() string { return fr.log() })

	if iso != spec.IsolationVM {
		if !fr.saw(copilot.GitHubAPI, "/copilot_internal/user") {
			t.Errorf("no sign-in reached GitHub:\n%s", fr.log())
		}
		// Nothing in the sandbox holds the token: only the placeholder.
		out, err := sandboxSh(`grep -rlas ` + fakeReal + ` /state /home /etc /tmp /run 2>/dev/null | wc -l; for f in /proc/[0-9]*/environ; do tr '\0' '\n' < "$f"; done 2>/dev/null | grep -c '^` + copilot.TokenEnv + `=gho_smph'`)
		t.Logf("token in sandbox files / placeholder envs: %s", strings.Fields(string(out)))
		if f := strings.Fields(string(out)); err != nil || len(f) != 2 || f[0] != "0" || f[1] == "0" {
			t.Errorf("sandbox scan = %q (%v)", out, err)
		}
	}
	if sandboxSh != nil {
		// A restart (the sandbox kept) ends the old Copilot: one harness
		// runs in the sandbox after it, not the old beside the new (a
		// dev container's docker exec left it running).
		harnesses := func() string {
			out, _ := sandboxSh(`for f in /proc/[0-9]*/cmdline; do tr '\0' ' ' < "$f"; echo; done 2>/dev/null | grep -c '^[^ ]*copilot --no-auto-update'`)
			return strings.TrimSpace(string(out))
		}
		procs := func() string {
			out, _ := sandboxSh(`for d in /proc/[0-9]*; do s=$(sed 's/.*) //' $d/stat 2>/dev/null) || continue; set -- $s; printf '%s ppid=%s sid=%s %s: ' "${d#/proc/}" "$2" "$4" "$1"; tr '\0' ' ' < $d/cmdline | cut -c1-150; echo; done`)
			return string(out)
		}
		before := harnesses()
		restarted := time.Now()
		if err := b.Restart(name); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Minute)
		for {
			l, _ := b.Live(ctx)
			if l[name].State == state.Idle {
				break
			}
			if time.Now().After(deadline) || l[name].State == state.Stopped && time.Since(restarted) > 10*time.Second {
				shot := "(no screen)"
				if id, ok, _ := rd.FindSession(ctx, name); ok {
					wins, _ := rd.Layout(ctx, id)
					for _, w := range wins {
						for _, blk := range w.Blocks {
							if c, err := rd.Capture(ctx, blk); err == nil {
								shot = plain(c.VT)
							}
						}
					}
				}
				t.Fatalf("not idle after the restart: %s; screen:\n%s\nprocesses:\n%s", l[name].State, shot, procs())
			}
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(3 * time.Second)
		after := harnesses()
		t.Logf("Copilot processes in the sandbox: %s before the restart, %s after", before, after)
		if before != "1" || after != "1" {
			t.Errorf("after a restart %s Copilot processes run in the sandbox (%s before):\n%s", after, before, procs())
		}
	}
	if iso == spec.IsolationVM {
		// It signed in with GitHub (the fake one), through the daemon.
		if !fr.saw(copilot.GitHubAPI, "/copilot_internal/user") {
			t.Errorf("no sign-in reached GitHub:\n%s", fr.log())
		}
		vm := cfg.VM.(*smolvm.Ports)
		ds, err := vm.Denials(ctx, s.VMName())
		if err != nil {
			t.Error(err)
		}
		for _, d := range ds {
			t.Logf("refused by the VM's egress policy: %s %s", d.Operation, d.Dest)
			if strings.HasPrefix(d.Dest, copilot.GitHubAPI) {
				t.Errorf("Copilot asked %s itself", d.Dest)
			}
		}
		out, err := vm.CLI.Output(ctx, s.VMName(), smolvm.ExecOpts{User: "root"}, []string{"sh", "-c",
			`grep -rlas ` + fakeReal + ` /state /home /etc /tmp /run 2>/dev/null | wc -l; for f in /proc/[0-9]*/environ; do tr '\0' '\n' < "$f"; done 2>/dev/null | grep -c '^` + copilot.TokenEnv + `=` + copilot.VMToken + `'`})
		t.Logf("token in guest files / fake token envs: %s", strings.Fields(string(out)))
		if f := strings.Fields(string(out)); err != nil || len(f) != 2 || f[0] != "0" || f[1] == "0" {
			t.Errorf("guest scan = %q (%v)", out, err)
		}
	}
}

// withMock starts the mock Copilot API in the VM before Copilot, and points
// Copilot at it as its account's endpoint. Its sign-in is untouched.
func withMock(lead string) func([]string) []string {
	return func(argv []string) []string {
		i := slices.Index(argv, "copilot")
		if i < 0 {
			return argv
		}
		sh := `(AGENTYARD_IT_MOCK_SERVE=127.0.0.1:18089 AGENTYARD_IT_MOCK_LOG=/state/mock.jsonl AGENTYARD_IT_MOCK_LEAD=` + lead +
			` nohup /opt/agentyard/copilot-mock -test.run '^TestITMockServe$' -test.timeout 0 >>/state/mock.out 2>&1 &); sleep 0.5; ` +
			`sed -i 's#"copilotUrl": *"[^"]*"#"copilotUrl": "http://127.0.0.1:18089"#' /state/copilot/settings.json; exec "$0" "$@"`
		return append(append(slices.Clone(argv[:i]), "sh", "-c", sh), argv[i:]...)
	}
}

// scenario is the Copilot IT's run once the agent is configured: ready,
// a prompt with the brief, an a2a call, a held a2a_send_task.
func scenario(t *testing.T, b *broker.Broker, rd *rex.Driver, name, lead string, waitFor time.Duration, requests func() []mockLine, front func() string) {
	t.Helper()
	ctx := t.Context()
	var seen []state.State
	live := func() state.State {
		l, _ := b.Live(ctx)
		st := l[name].State
		if len(seen) == 0 || seen[len(seen)-1] != st {
			seen = append(seen, st)
		}
		return st
	}
	block := func() string {
		id, ok, err := rd.FindSession(ctx, name)
		if err != nil || !ok {
			return ""
		}
		wins, _ := rd.Layout(ctx, id)
		for _, w := range wins {
			for _, blk := range w.Blocks {
				return blk
			}
		}
		return ""
	}
	screen := func() string {
		c, err := rd.Capture(ctx, block())
		if err != nil {
			return "(no capture)"
		}
		return plain(c.VT)
	}
	waitState := func(want state.State, d time.Duration) {
		t.Helper()
		deadline := time.Now().Add(d)
		for live() != want {
			if time.Now().After(deadline) {
				t.Fatalf("not %s after %s (states %v); screen:\n%s\nfront:\n%s", want, d, seen, screen(), front())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	waitReq := func(what string, d time.Duration, ok func(mockLine) bool) mockLine {
		t.Helper()
		deadline := time.Now().Add(d)
		for {
			for _, r := range requests() {
				if ok(r) {
					return r
				}
			}
			if time.Now().After(deadline) {
				for _, r := range requests() {
					t.Logf("request turn %d user %.80q results %.200s", r.Turn, r.User, r.Results)
				}
				t.Fatalf("%s never reached the model (states %v); screen:\n%s", what, seen, screen())
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	typeIn := func(text string) {
		t.Helper()
		blk := block()
		if err := rd.Write(ctx, blk, "\x1b[200~"+text+"\x1b[201~"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
		if err := rd.Write(ctx, blk, "\r"); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Now()
	if err := b.Up(name); err != nil {
		t.Fatal(err)
	}
	waitState(state.Idle, 25*time.Minute) // a first start builds the template
	t.Logf("ready in %s (states %v)", time.Since(t0).Round(time.Millisecond), seen)
	time.Sleep(5 * time.Second) // Copilot loads its models after its first status

	seen = nil
	typeIn("ping-one")
	waitState(state.Working, 60*time.Second)
	waitState(state.Idle, 90*time.Second)
	waitReq("ping-one", 30*time.Second, func(r mockLine) bool { return strings.Contains(r.User, "ping-one") })
	t.Logf("typed prompt: states %v", seen)
	if !slices.ContainsFunc(requests(), func(r mockLine) bool { return r.Briefed }) {
		t.Error("no model request carries the brief (in Copilot's tool names)")
	}

	typeIn("peers-please")
	r := waitReq("a2a_list_peers' result", 90*time.Second, func(r mockLine) bool { return r.Turn == 2 })
	if !strings.Contains(r.Results, lead) {
		t.Errorf("a2a_list_peers result %s doesn't name %s", r.Results, lead)
	}
	waitState(state.Idle, 60*time.Second)

	seen = nil
	typeIn("long-please")
	deadline := time.Now().Add(90 * time.Second)
	for {
		raw, _ := json.Marshal(wire.TaskIDParams{})
		res, err := b.Call(ctx, name, wire.MethodGetTask, raw, nil)
		if err == nil && strings.Contains(fmt.Sprint(res), "t-") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no task from Copilot (states %v); screen:\n%s", seen, screen())
		}
		live()
		time.Sleep(200 * time.Millisecond)
	}
	waitState(state.Working, 60*time.Second) // in its turn while the call is open
	end := time.Now().Add(waitFor)
	for time.Now().Before(end) {
		if st := live(); st != state.Working {
			t.Fatalf("while the call is open: %s (states %v); screen:\n%s", st, seen, screen())
		}
		time.Sleep(time.Second)
	}
	raw, _ := json.Marshal(wire.TaskIDParams{TaskID: "t-1"})
	if _, err := b.Call(ctx, name, wire.MethodCancelTask, raw, nil); err != nil {
		t.Fatalf("cancel t-1: %v", err)
	}
	// (By the body, not the time: a VM's clock isn't the host's.)
	r = waitReq("the long call's result", 90*time.Second, func(r mockLine) bool { return r.Cancelled })
	t.Logf("long call's result: turn %d results %.300s", r.Turn, r.Results)
	if strings.Contains(r.Results, "timed out") {
		t.Errorf("the call timed out in Copilot: %s", r.Results)
	}
	t.Logf("long call (%s): %.300s", waitFor, r.Results)
	waitState(state.Idle, 60*time.Second)
	if !slices.ContainsFunc(requests(), func(r mockLine) bool {
		return slices.ContainsFunc(r.Tools, func(s string) bool { return strings.Contains(s, "a2a_send_task") })
	}) {
		t.Error("the model never saw agentyard's tools")
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o755); err != nil {
		t.Fatal(err)
	}
}
