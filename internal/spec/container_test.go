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

func containerPlan(t *testing.T, mesh string, c *ContainerEnv) (*Spec, *Plan, error) {
	t.Helper()
	m, _ := setup(t, mesh, map[string]string{"a": "", "b": ""})
	s := mustResolve(t, m, "a")
	env := Env{Dir: t.TempDir(), TZ: "UTC", Container: c}
	p, err := PlanSpawn(s, env)
	return s, p, err
}

var docker = &ContainerEnv{Engine: "/usr/bin/docker", Linux: true, UID: 1000, GID: 1000}

func TestContainerPlanWritesADevcontainerFromTheSpec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	mesh := "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, egress: [registry.npmjs.org], ports: [5173], cpus: 2, memory: 2048, reads: [b] }\n  b: { path: $ROOT/b }\n"
	s, p, err := containerPlan(t, mesh, docker)
	if err != nil {
		t.Fatal(err)
	}
	if p.Isolation != IsolationContainer || p.Container == nil || p.Template.Image != ContainerImage(p.Template.Hash) {
		t.Fatalf("not a dev container plan: %+v", p)
	}
	dc, err := p.ContainerConfig()
	if err != nil {
		t.Fatal(err)
	}
	if dc["image"] != ContainerImage(s.TemplateHash()) || dc["remoteUser"] != "agent" || dc["workspaceFolder"] != "/workspace" {
		t.Errorf("devcontainer.json: %v", dc)
	}
	if dc["workspaceMount"] != "source="+s.Path+",target=/workspace,type=bind" {
		t.Errorf("workspaceMount = %v", dc["workspaceMount"])
	}
	if dc["updateRemoteUserUID"] != true {
		t.Error("rootful Docker on Linux: agent should take this user's uid")
	}
	run := strings.Join(toStrings(dc["runArgs"]), " ")
	for _, want := range []string{"--network=none", "--cap-drop=ALL", "--cpus 2", "--memory 2048m", "--label agentyard.agent=a", "--label agentyard.create=" + p.Instance.Labels[LabelCreate]} {
		if !strings.Contains(run, want) {
			t.Errorf("runArgs lack %q: %s", want, run)
		}
	}
	mounts := strings.Join(toStrings(dc["mounts"]), "\n")
	for _, want := range []string{"target=/state,type=bind", "target=/opt/agentyard,type=bind,readonly", "target=/peers/b,type=bind,readonly", "target=" + ContainerTrust + ",type=bind,readonly"} {
		if !strings.Contains(mounts, want) {
			t.Errorf("mounts lack %q:\n%s", want, mounts)
		}
	}
	env := dc["containerEnv"].(map[string]any)
	if env["HTTPS_PROXY"] != "http://127.0.0.1:47391" || env["CLAUDE_CONFIG_DIR"] != "/state/claude" || env["SSL_CERT_FILE"] != ContainerTrust+"/bundle.pem" {
		t.Errorf("containerEnv: %v", env)
	}
	r := p.Container.Relay
	if !slices.Equal(r.Allow, []string{"api.anthropic.com", "registry.npmjs.org"}) || len(r.Ports) != 1 || r.Ports[0].Guest != 5173 || r.Socket != s.SocketPath(p.Container.Dir[:strings.Index(filepath.ToSlash(p.Container.Dir), "/containers/")]) {
		t.Errorf("relay: %+v", r)
	}
	// The harness runs in the container, after the placeholders file.
	argv := p.Rex.NewSession.Argv
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "/usr/bin/docker exec -it -u agent") || !strings.Contains(joined, ContainerEnvFile) || argv[len(argv)-1] != EnvelopeArg ||
		!strings.Contains(joined, "--replace /state/"+HarnessPIDFile) { // a restart ends the harness the last exec left
		t.Errorf("launch: %s", joined)
	}
	// The credential is the daemon's to swap: the container holds a placeholder.
	if len(p.Credentials) != 1 || p.Credentials[0].Prefix != "sk-ant-oat01-" {
		t.Errorf("credentials: %+v", p.Credentials)
	}
	// The create runs the devcontainer CLI on the written config.
	create := p.Instance.Recreate[1].Argv
	if create[0] != "devcontainer" || create[1] != "up" || !slices.Contains(create, p.Container.Files[0].Path) {
		t.Errorf("create: %v", create)
	}
}

func TestContainerPlanChangesRecreate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	base := "projects:\n  a: { path: $ROOT/a, isolation: devcontainer%s }\n  b: { path: $ROOT/b }\n"
	_, p1, err := containerPlan(t, strings.Replace(base, "%s", "", 1), docker)
	if err != nil {
		t.Fatal(err)
	}
	_, p2, err := containerPlan(t, strings.Replace(base, "%s", ", egress: [pypi.org]", 1), docker)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Instance.Labels[LabelCreate] == p2.Instance.Labels[LabelCreate] {
		t.Error("a new egress host must recreate the container (it's in relay.json)")
	}
}

func TestContainerPlanRefusesWhatDoesntMap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	for _, tc := range []struct{ entry, want string }{
		{"rex: vm", "rex: vm"},
		{"lifecycle: ephemeral", "ephemeral workers"},
	} {
		_, _, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, "+tc.entry+" }\n  b: { path: $ROOT/b }\n", docker)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.entry, err, tc.want)
		}
	}
	_, _, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer }\n  b: { path: $ROOT/b }\n", nil)
	if !errors.Is(err, ErrNoContainers) {
		t.Errorf("no engine: err = %v", err)
	}
}

func TestContainerPlanRootlessPodmanKeepsTheUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	_, p, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, layers: [go@1.25.5] }\n  b: { path: $ROOT/b }\n",
		&ContainerEnv{Engine: "podman", Podman: true, Rootless: true, Linux: true})
	if err != nil {
		t.Fatal(err)
	}
	dc, _ := p.ContainerConfig()
	if dc["updateRemoteUserUID"] != false || !slices.Contains(toStrings(dc["runArgs"]), "--userns=keep-id:uid=1000,gid=1000") {
		t.Errorf("rootless podman: %v", dc)
	}
	// Layers fill in a container of the template image, owned by this user
	// already (rootless): no chown.
	i := slices.IndexFunc(p.Template.Layers, func(l LayerPlan) bool { return l.Name == "go" })
	if i < 0 {
		t.Fatalf("no go layer: %+v", p.Template.Layers)
	}
	fill := strings.Join(p.Template.Layers[i].Cmds[0].Argv, " ")
	if !strings.HasPrefix(fill, "podman run --rm --name agentyard-fill-go-") || strings.Contains(fill, "chown -R") {
		t.Errorf("fill: %s", fill)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "smolvm") {
		t.Errorf("a dev container plan runs no smolvm: %s", b)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// Rootless Docker: the agent stays uid 1000 inside (a subordinate uid
// here), and the plan says which folders to share with it.
func TestContainerPlanRootlessDockerSharesTheFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	_, p, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, layers: [go@1.25.5] }\n  b: { path: $ROOT/b }\n",
		&ContainerEnv{Engine: "docker", Rootless: true, Linux: true, Shared: true, AgentUID: 100999})
	if err != nil {
		t.Fatal(err)
	}
	dc, _ := p.ContainerConfig()
	if dc["updateRemoteUserUID"] != false || dc["remoteUser"] != "agent" || slices.ContainsFunc(toStrings(dc["runArgs"]), func(a string) bool { return strings.HasPrefix(a, "--userns") || a == "-u" }) {
		t.Errorf("rootless docker: %v", dc)
	}
	env, _ := dc["containerEnv"].(map[string]any)
	if env["GIT_CONFIG_KEY_0"] != "safe.directory" || env["GIT_CONFIG_VALUE_0"] != "*" {
		t.Errorf("git: %v", env)
	}
	sh := p.Container.Shared
	if sh == nil || sh.UID != 100999 || len(sh.Dirs) < 3 || !sh.Dirs[0].Write || !sh.Dirs[1].Write || !strings.HasSuffix(filepath.ToSlash(sh.Dirs[1].Path), "/state/a") {
		t.Fatalf("shared: %+v", sh)
	}
	for _, d := range sh.Dirs[2:] {
		if d.Write {
			t.Errorf("a read-only mount shared for writing: %+v", d)
		}
	}
	if !strings.Contains(p.Container.Note, "uid 100999") {
		t.Errorf("note: %q", p.Container.Note)
	}
	if !slices.ContainsFunc(p.Container.Files, func(f RenderedFile) bool { return strings.HasSuffix(filepath.ToSlash(f.Path), "/share.json") }) {
		t.Error("no share.json")
	}
}

// In a dev container the node layer added for an npx server comes after
// the image's own folders, so the image's node (/usr/local/bin) wins.
func TestContainerNodeLayerAfterTheImage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	mesh := "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, mcp: { pw: { command: [npx, \"@playwright/mcp\"] } } }\n  b: { path: $ROOT/b }\n"
	_, p, err := containerPlan(t, mesh, docker)
	if err != nil {
		t.Fatal(err)
	}
	dc, err := p.ContainerConfig()
	if err != nil {
		t.Fatal(err)
	}
	env := dc["containerEnv"].(map[string]any)
	path, _ := env["PATH"].(string)
	after, _ := env["AGENTYARD_PATH_AFTER"].(string)
	front, _ := env["AGENTYARD_PATH"].(string)
	if after == "" || !strings.HasSuffix(path, ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:"+after) || strings.Contains(front, "/node-") {
		t.Errorf("containerEnv PATH %q, AGENTYARD_PATH %v, AGENTYARD_PATH_AFTER %q", path, env["AGENTYARD_PATH"], after)
	}
}
