package spec

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/testpath"
)

// defaultMemory and agentOwns: this OS's values, before TestMain sets
// the macOS and Linux ones.
var defaultMemory, agentOwns, workerObjectsAt, workerStaged = DefaultMemory, AgentOwns, WorkerObjectsAt, WorkerStaged

func TestMain(m *testing.M) {
	HostRexVersion = func() string { return "1.0.1" } // never run the host's rex in unit tests
	// The tests check the Unix forms of host agents' commands, on every
	// OS; TestHostPlanOnWindows sets windows for the Windows ones.
	hostOS, FilterWindows = "linux", true
	DefaultMemory, AgentOwns, WorkerObjectsAt, WorkerStaged = 0, "", "", false // as on macOS and Linux; TestWindowsVMPlanValues has Windows'
	os.Exit(m.Run())
}

func TestRexAndTabsKeys(t *testing.T) {
	m, _ := setup(t, "defaults: { rex: vm }\nprojects:\n  a: { path: $ROOT/a }\n  b: { path: $ROOT/b, rex: host, tabs: host }\n  c: { path: $ROOT/c }\n", map[string]string{"a": "", "b": "", "c": ""})
	a, b := mustResolve(t, m, "a"), mustResolve(t, m, "b")
	if a.Rex != config.RexVM || a.Sources["rex"] != FromDefaults || a.Tabs != config.TabsVM || a.Sources["tabs"] != FromBuiltin {
		t.Errorf("a: rex %s (%s) tabs %s (%s)", a.Rex, a.Sources["rex"], a.Tabs, a.Sources["tabs"])
	}
	if a.Toolchain.RexVersion != "1.0.1" || a.TemplateInputs().Rex != "1.0.1" {
		t.Errorf("a's template doesn't pin the host's Rex: %+v", a.TemplateInputs())
	}
	if b.Rex != config.RexHost || b.Tabs != config.TabsHost || b.Sources["tabs"] != FromMesh || b.Toolchain.RexVersion != "" {
		t.Errorf("b: %+v", b)
	}
	// rex: host keeps the hash of a template without Rex.
	m2, _ := setup(t, "projects:\n  b: { path: $ROOT/b }\n", map[string]string{"b": ""})
	if mustResolve(t, m2, "b").TemplateHash() != b.TemplateHash() {
		t.Error("rex: host / tabs: host changed the template hash")
	}
	if a.TemplateHash() == b.TemplateHash() {
		t.Error("rex: vm didn't change the template hash")
	}
	// A host Rex version agentyard has no package for: a warning, and no plan.
	old := HostRexVersion
	HostRexVersion = func() string { return "9.9.9" }
	defer func() { HostRexVersion = old }()
	a9 := mustResolve(t, m, "a")
	if a9.Toolchain.RexVersion != "9.9.9" || !strings.Contains(strings.Join(a9.Warnings, "\n"), "no pinned Linux package for this Mac's Rex 9.9.9") {
		t.Errorf("rex 9.9.9: %s %v", a9.Toolchain.RexVersion, a9.Warnings)
	}
	if a9.TemplateHash() == a.TemplateHash() {
		t.Error("the Rex version isn't in the template hash")
	}
	if _, err := PlanSpawn(a9, Env{Dir: testpath.Abs("/sm"), TZ: "UTC"}); err == nil || !strings.Contains(err.Error(), "no pinned Linux package for Rex 9.9.9") {
		t.Errorf("plan with an unknown Rex: %v", err)
	}
}

func TestPlanRexVM(t *testing.T) {
	m, root := setup(t, "projects:\n  web: { path: $ROOT/web, rex: vm }\n", map[string]string{"web": ""})
	s := mustResolve(t, m, "web")
	p, err := PlanSpawn(s, Env{Dir: testpath.Abs("/sm"), TZ: "Asia/Kolkata"})
	if err != nil {
		t.Fatal(err)
	}
	create := p.Instance.Recreate[1].Argv
	cs := testpath.Unix(ShellJoin(create))
	for _, want := range []string{
		"-u root -w /workspace",
		"-v " + root + "/web:/workspace",
		"-e TZ=Asia/Kolkata -e REX_BROWSER=off --expose-socket /root/.local/state/rex/run/server.sock:/sm/rex/web.sock",
		"--allow-host api.anthropic.com",
	} {
		if !strings.Contains(cs, testpath.Unix(want)) {
			t.Errorf("create is missing %q:\n%s", want, cs)
		}
	}
	if !strings.HasSuffix(cs, " -- rex server run --log-format text") {
		t.Errorf("the workload isn't last:\n%s", cs)
	}
	if p.Rex.Server != "unix://"+filepath.Join(testpath.Abs("/sm"), "rex", "web.sock") {
		t.Errorf("rex server = %q", p.Rex.Server)
	}
	if got := p.Rex.NewSession.String(); !strings.HasPrefix(got, "rex new web --window agent --json -- /opt/agentyard/agentyard guest launch --login-env --report /state/login-env.json --keep ") ||
		!strings.HasSuffix(got, " -- claude --permission-mode bypassPermissions '<envelope>'") || !strings.Contains(got, ",TZ,") {
		t.Errorf("rex: vm launches claude as a plain child of the in-VM Rex: %s", got)
	}
	if strings.Contains(p.Rex.NewWindow.String(), "smolvm") {
		t.Errorf("no smolvm exec under rex: vm: %s", p.Rex.NewWindow)
	}
	init := p.Template.Files[1].Content
	for _, want := range []string{
		"/agentyard-rex/rex_1.0.1_arm64.deb",
		"https://pkgs.superlogical.com/rex/apt/pool/main/r/rex/rex_1.0.1_arm64.deb",
		"17e27134ab9568cac696ab0661597b4d7789d606fb035dc684b6e2d9e86f280a  $deb\" | sha256sum -c -",
		"dpkg -i",
		"usermod -s /usr/local/bin/agent-login root",
		"setpriv --reuid=agent --regid=agent --init-groups",
		"REX_AUTOSTART=0",
		"install -d -m 0700 /root/.local /root/.local/state /root/.local/state/rex",
		`echo "rex=$(rex version | head -1)"`,
	} {
		if !strings.Contains(init, want) {
			t.Errorf("init.sh is missing %q", want)
		}
	}
	// The marker is still written last.
	if i, j := strings.Index(init, "usermod -s"), strings.Index(init, "> /etc/agentyard-template"); i < 0 || j < i {
		t.Error("the marker must come after the Rex layer")
	}

	// rex: host: the same create runs as agent, with no socket or workload.
	m2, _ := setup(t, "projects:\n  web: { path: $ROOT/web }\n", map[string]string{"web": ""})
	p2, err := PlanSpawn(mustResolve(t, m2, "web"), Env{Dir: testpath.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	cs2 := p2.Instance.Recreate[1].String()
	if strings.Contains(cs2, "expose-socket") || strings.Contains(cs2, "rex server") || !strings.Contains(cs2, "-u agent") || p2.Rex.Server != "" {
		t.Errorf("rex: host create: %s (server %q)", cs2, p2.Rex.Server)
	}
	if strings.Contains(p2.Template.Files[1].Content, "dpkg") {
		t.Error("rex: host template has the Rex layer")
	}
}

func TestTemplateClosedByDefault(t *testing.T) {
	m, _ := setup(t, "projects:\n  web: { path: $ROOT/web }\n", map[string]string{"web": ""})
	p, err := PlanSpawn(mustResolve(t, m, "web"), Env{Dir: testpath.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, c := range p.Template.Build {
		steps = append(steps, c.Argv[1]+" "+c.Argv[2])
	}
	if got := strings.Join(steps, ", "); got != "machine create, machine start, machine stop, machine update, pack create, machine delete" {
		t.Errorf("build steps = %s", got)
	}
	upd := p.Template.Build[3].String()
	if upd != "smolvm machine update --name agentyard-build-"+p.Template.Hash+" --no-net" {
		t.Errorf("update step = %s", upd)
	}
}

func TestVMExec(t *testing.T) {
	if got := ShellJoin(VMExec("a-agent", "UTC", "/workspace", nil)); got != "agentyard guest window -- smolvm machine exec -it -u agent -w /workspace -e TERM=xterm-256color -e COLORTERM=truecolor -e TERM_PROGRAM=rex -e SNACKS_KITTY=1 -e LANG=C.UTF-8 -e TZ=UTC -e GIT_CONFIG_COUNT=3 -e GIT_CONFIG_KEY_0=safe.directory -e 'GIT_CONFIG_VALUE_0=*' -e GIT_CONFIG_KEY_1=core.checkStat -e GIT_CONFIG_VALUE_1=minimal -e GIT_CONFIG_KEY_2=core.trustctime -e GIT_CONFIG_VALUE_2=false -e "+ShellJoin([]string{ReportDir})+" --name a-agent -- "+ShellJoin(LoginShell) {
		t.Errorf("login shell = %s", got)
	}
	if got := ShellJoin(VMExec("a-agent", "UTC", "/workspace", []string{"nvim", "."})); got != "agentyard guest window -- smolvm machine exec -it -u agent -w /workspace -e TERM=xterm-256color -e COLORTERM=truecolor -e TERM_PROGRAM=rex -e SNACKS_KITTY=1 -e LANG=C.UTF-8 -e TZ=UTC -e GIT_CONFIG_COUNT=3 -e GIT_CONFIG_KEY_0=safe.directory -e 'GIT_CONFIG_VALUE_0=*' -e GIT_CONFIG_KEY_1=core.checkStat -e GIT_CONFIG_VALUE_1=minimal -e GIT_CONFIG_KEY_2=core.trustctime -e GIT_CONFIG_VALUE_2=false --name a-agent -- nvim ." {
		t.Errorf("command = %s", got)
	}
}

func TestParseRexVersion(t *testing.T) {
	if v := ParseRexVersion("rex 1.0.1\ncommit: fd6318a\napi: revision 31\n"); v != "1.0.1" {
		t.Errorf("got %q", v)
	}
	if v := ParseRexVersion("garbage"); v != "" {
		t.Errorf("got %q", v)
	}
}

// On Windows a VM gets 2 GiB unless its spec says, owns the folders it
// writes, and sees a worker's object store at a Linux path (TestMain sets the macOS and Linux values for the others).
func TestWindowsVMPlanValues(t *testing.T) {
	mem := map[string]int{"windows": 2048}[runtime.GOOS]
	owns := map[string]string{"windows": ":uid=1000,gid=1000"}[runtime.GOOS]
	objects := map[string]string{"windows": "/opt/agentyard-objects"}[runtime.GOOS]
	if defaultMemory != mem || agentOwns != owns || workerObjectsAt != objects || workerStaged != (runtime.GOOS == "windows") {
		t.Errorf("DefaultMemory %d, AgentOwns %q, WorkerObjectsAt %q on %s", defaultMemory, agentOwns, workerObjectsAt, runtime.GOOS)
	}
}
