package spec

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var gvEnv = &GVisorEnv{Runsc: "/h/runtime/gvisor/20261214/runsc", Root: "/h/runtime/gvisor/state", Arch: "amd64"}

func gvisorPlan(t *testing.T, mesh string, g *GVisorEnv, machine string) (*Spec, *Plan, error) {
	t.Helper()
	m, _ := setup(t, mesh, map[string]string{"a": "", "b": ""})
	s := mustResolve(t, m, "a")
	p, err := PlanSpawn(s, Env{Dir: t.TempDir(), TZ: "UTC", GVisor: g, Isolation: machine})
	return s, p, err
}

func TestGVisorPlanWritesABundleFromTheSpec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gVisor runs only on Linux")
	}
	mesh := "projects:\n  a: { path: $ROOT/a, isolation: gvisor, egress: [registry.npmjs.org], ports: [5173], reads: [b] }\n  b: { path: $ROOT/b }\n"
	s, p, err := gvisorPlan(t, mesh, gvEnv, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Isolation != IsolationGVisor || p.Container == nil || p.Template.Image != GVisorRootfs(p.Template.BuildDir[:strings.Index(filepath.ToSlash(p.Template.BuildDir), "/templates/")], p.Template.Hash) {
		t.Fatalf("not a gVisor plan: %+v", p.Template)
	}
	// The template: pull, init in a writable sandbox on the host network,
	// commit; the layers fill in sandboxes of it.
	if got := p.Template.Build; len(got) != 3 || got[0].Argv[1] != "pull" || got[0].Argv[2] != s.Toolchain.Image || got[2].Argv[1] != "commit" {
		t.Fatalf("build: %v", got)
	}
	r, err := ParseGVisorRun(p.Template.Build[1].Argv[2:])
	if err != nil || r.Net != "host" || r.Argv[0] != "sh" || r.Binds[1][1] != "/out" {
		t.Errorf("init step: %+v %v", r, err)
	}
	if len(p.Template.Layers) == 0 || p.Template.Layers[0].Cmds[0].Argv[1] != "run" {
		t.Fatalf("layers: %+v", p.Template.Layers)
	}
	var cfg struct {
		Process struct {
			User struct{ UID int }
			Args []string
			Env  []string
			Cwd  string
		}
		Root   struct{ Path string }
		Mounts []struct {
			Destination, Source string
			Options             []string
		}
		Annotations map[string]string
	}
	if err := json.Unmarshal([]byte(p.Container.Files[0].Content), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Process.User.UID != 0 || cfg.Root.Path != p.Template.Image || cfg.Process.Cwd != "/workspace" {
		t.Errorf("process: %+v root %s", cfg.Process, cfg.Root.Path)
	}
	env := strings.Join(cfg.Process.Env, "\n")
	for _, want := range []string{"IS_SANDBOX=1", "HTTPS_PROXY=http://127.0.0.1:47391", "CLAUDE_CONFIG_DIR=/state/claude", "HOME=/root"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	var ro []string
	for _, m := range cfg.Mounts {
		if slices.Contains(m.Options, "ro") && m.Source != "sysfs" {
			ro = append(ro, m.Destination)
		}
		if m.Destination == "/workspace" && m.Source != s.Path {
			t.Errorf("/workspace from %s", m.Source)
		}
	}
	for _, want := range []string{"/opt/agentyard", "/peers/b", ContainerTrust} {
		if !slices.Contains(ro, want) {
			t.Errorf("not read-only: %s (ro: %v)", want, ro)
		}
	}
	if cfg.Annotations[LabelCreate] != p.Instance.Labels[LabelCreate] || cfg.Annotations[LabelAgent] != "a" || cfg.Annotations[LabelHome] == "" {
		t.Errorf("annotations: %v", cfg.Annotations)
	}
	if !slices.Contains(p.Container.Relay.Allow, "registry.npmjs.org") || p.Container.Relay.Ports[0].Guest != 5173 || p.Container.Note == "" {
		t.Errorf("relay: %+v", p.Container)
	}
	launch := strings.Join(p.Rex.NewSession.Argv, " ")
	if !strings.Contains(launch, gvEnv.Runsc+" --root "+gvEnv.Root+" --rootless exec --cwd /workspace") || !strings.Contains(launch, ContainerEnvFile) {
		t.Errorf("launch: %s", launch)
	}
	if dir, ok := GVisorCreate(p.Instance.Recreate[1].Argv); !ok || dir != p.Container.Dir {
		t.Errorf("recreate: %v", p.Instance.Recreate)
	}

	// Another egress host changes the sandbox's create label.
	_, p2, err := gvisorPlan(t, strings.Replace(mesh, "[registry.npmjs.org]", "[registry.npmjs.org, example.com]", 1), gvEnv, "")
	if err != nil || p2.Instance.Labels[LabelCreate] == p.Instance.Labels[LabelCreate] {
		t.Errorf("an egress change kept the create label (%v)", err)
	}
}

// On a machine whose sandbox is gVisor, an unset isolation gets it, and
// vm is refused.
func TestGVisorIsTheMachineDefault(t *testing.T) {
	_, p, err := gvisorPlan(t, "projects:\n  a: { path: $ROOT/a }\n  b: { path: $ROOT/b }\n", gvEnv, IsolationGVisor)
	if err != nil || p.Isolation != IsolationGVisor {
		t.Fatalf("%v %v", p, err)
	}
	if _, _, err := gvisorPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: vm }\n  b: { path: $ROOT/b }\n", gvEnv, IsolationGVisor); !errors.Is(err, ErrNeedsSandbox) {
		t.Errorf("vm on a gVisor machine: %v", err)
	}
}

func TestGVisorRefusesWhatDoesntMap(t *testing.T) {
	for mesh, want := range map[string]string{
		"projects:\n  a: { path: $ROOT/a, isolation: gvisor, harness: agy }\n  b: { path: $ROOT/b }\n":         "runs only in a microVM",
		"projects:\n  a: { path: $ROOT/a, isolation: gvisor, rex: vm }\n  b: { path: $ROOT/b }\n":              "rex: vm",
		"projects:\n  a: { path: $ROOT/a, isolation: gvisor, lifecycle: ephemeral }\n  b: { path: $ROOT/b }\n": "ephemeral",
	} {
		if _, _, err := gvisorPlan(t, mesh, gvEnv, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", mesh, err)
		}
	}
	if _, _, err := gvisorPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: gvisor }\n  b: { path: $ROOT/b }\n", nil, ""); !errors.Is(err, ErrNoGVisor) {
		t.Errorf("no gVisor: %v", err)
	}
	blocked := &GVisorEnv{Runsc: gvEnv.Runsc, Why: "AppArmor says no"}
	if _, _, err := gvisorPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: gvisor }\n  b: { path: $ROOT/b }\n", blocked, ""); err == nil || !strings.Contains(err.Error(), "AppArmor says no") {
		t.Errorf("blocked: %v", err)
	}
}

func TestParseGVisorRun(t *testing.T) {
	r, err := ParseGVisorRun([]string{"--net", "host", "-v", "/a:/out", "-v", "/l:/opt/layers:ro", "-e", "K=V", "/rootfs", "--", "sh", "-c", "x -- y"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Net != "host" || r.Rootfs != "/rootfs" || len(r.Binds) != 2 || r.Binds[1][2] != "ro" || r.Env["K"] != "V" || strings.Join(r.Argv, " ") != "sh -c x -- y" {
		t.Errorf("%+v", r)
	}
	for _, bad := range [][]string{{"/rootfs"}, {"-v"}, {"-v", "nocolon", "/r", "--", "true"}} {
		if _, err := ParseGVisorRun(bad); err == nil {
			t.Errorf("%v parsed", bad)
		}
	}
}

func TestGVisorSSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gVisor runs only on Linux")
	}
	mesh := "projects:\n  a: { path: $ROOT/a, isolation: gvisor, ssh: { keys: [SHA256:abcdefghijklmnopqrstu], hosts: [github.com] } }\n  b: { path: $ROOT/b }\n"
	s, p, err := gvisorPlan(t, mesh, gvEnv, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Container.Relay.SSHSocket == "" || !strings.HasSuffix(p.Container.Relay.SSHSocket, "a.ssh.sock") || !slices.Contains(p.Container.Relay.Allow, "github.com") {
		t.Errorf("relay: %+v", p.Container.Relay)
	}
	if !strings.Contains(p.Container.Files[0].Content, `"SSH_AUTH_SOCK=`+SSHGuestSocket+`"`) {
		t.Errorf("no SSH_AUTH_SOCK in the bundle")
	}
	_ = s
}
