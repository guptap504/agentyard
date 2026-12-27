package config

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// secretMesh has a secret in every place that takes any text. Each has
// "S3CR3T" in it, which no copy may.
const secretMesh = `# the old key was sk-S3CR3T0123456789abcdef
version: 1
hosts:
  devbox: { url: "ssh://me:S3CR3Tpw@devbox", ssh_args: [-i, HOME/.ssh/box, -oIdentityFile=HOME/.ssh/other, -iHOME/.ssh/third, -F, HOME/.ssh/conf] }
defaults:
  auth:
    claude: { api_key: "file:HOME/.keys/claude" }
projects:
  web:
    path: HOME/code/web # password: S3CR3T99
    mounts: [{ path: HOME/data, at: /data }]
    init:
      - 'curl -H "Authorization: Bearer S3CR3Tabcdef12" https://x.example'
      - NPM_TOKEN=S3CR3Tvalue npm ci
      - tool login --password S3CR3Tvalue
      - git clone https://S3CR3T0123456789abcdefgh@git.example/x
      - echo $NPM_TOKEN
    instructions: |
      Use ghp_S3CR3T0123456789abcdef for the API.
      The API key: ask Bob. Tokens: be brief.
    mcp:
      db:
        command: [npx, -y, "@scope/server-db", --api-key, S3CR3Targ, --mode, fast, "--token=S3CR3Targ"]
        env: { DATABASE_URL: "postgres://u:S3CR3T@db/x", PIN: S3CR3T, PORT: 8080, DEBUG: "true", token: S3CR3Ttoken, api_key: S3CR3Tkey }
      hook:
        url: https://mcp.example/s/S3CR3T01234567890123456789/mcp?key=S3CR3T&x=1
  api@devbox: { path: HOME/there, auth: { claude: { api_key: "file:HOME/.keys/api" } } }
orchestrator:
  lead: { coordinates: [web], mounts: [{ path: HOME/notes, at: /notes }], description: "token=S3CR3Tdesc" }
a2a:
  listen: 127.0.0.1:7841
  token: file:HOME/.keys/a2a
  clients:
    tool: { peers: [web], token: "keychain:a2a-tool" }
`

func carried(t *testing.T, home string) (text string, left []LeftOut) {
	t.Helper()
	b, left, err := CarryOut("mesh.yaml", []byte(strings.ReplaceAll(secretMesh, "HOME", filepath.ToSlash(home))), home)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), left
}

func TestCarryOutHasNoSecrets(t *testing.T) {
	home := t.TempDir()
	text, left := carried(t, home)
	if strings.Contains(text, "S3CR3T") {
		t.Errorf("a secret is in the copy:\n%s", text)
	}
	if runtime.GOOS != "windows" && strings.Contains(text, home) && strings.Count(text, home) != 1 { // api@devbox's own folder, on another machine
		t.Errorf("the home folder is in the copy:\n%s", text)
	}
	m, err := ParseMesh("copy", []byte(text), "/new/home")
	if runtime.GOOS == "windows" {
		m, err = ParseMesh("copy", []byte(text), `C:\new`)
	}
	if err != nil {
		t.Fatalf("the copy isn't valid: %v\n%s", err, text)
	}
	web := m.ProjectAt(Address{Name: "web"}).Overrides
	db := web.MCP.V["db"]
	if db.Env["PORT"] != "8080" || db.Env["DEBUG"] != "true" || db.Env["DATABASE_URL"] != "" || !slices.Contains(db.Command, "fast") || !slices.Contains(db.Command, "@scope/server-db") {
		t.Errorf("db is %+v", db)
	}
	if web.Init.V[4] != "echo $NPM_TOKEN" || !strings.Contains(web.Instructions.V, "ask Bob. Tokens: be brief.") {
		t.Errorf("what's no secret is gone: %q, %q", web.Init.V, web.Instructions.V)
	}
	if ref := web.Auth; ref.Set {
		t.Errorf("web has auth %+v", ref)
	}
	if got := m.Defaults.Auth.V["claude"].APIKey.String(); got != "file:~/.keys/claude" {
		t.Errorf("the key's place is %s", got)
	}
	if got := m.Host("devbox").SSHArgs; !slices.Equal(got, []string{"-i", "~/.ssh/box", "-oIdentityFile=~/.ssh/other", "-i~/.ssh/third", "-F", "~/.ssh/conf"}) {
		t.Errorf("ssh_args are %q", got)
	}
	var where []string
	for _, l := range left {
		where = append(where, l.String())
	}
	for _, w := range []string{"hosts.devbox.url", "web: mcp.db.env.DATABASE_URL", "web: mcp.db.env.token", "web: mcp.db.command.4", "web: mcp.hook.url", "web: init.0", "web: instructions", "lead: description"} {
		if !slices.Contains(where, w) {
			t.Errorf("%s isn't said to be left out, only %q", w, where)
		}
	}
}

// A mesh.yaml with nothing to change is carried byte for byte.
func TestCarryOutLeavesTheRest(t *testing.T) {
	text := "# mine\nversion: 1\nprojects:\n    web:   { path: ~/web }   # here\n"
	got, left, err := CarryOut("mesh.yaml", []byte(text), t.TempDir())
	if err != nil || string(got) != text || len(left) > 0 {
		t.Errorf("got %q, %v, %v", got, left, err)
	}
	if _, _, err := CarryOut("mesh.yaml", []byte("projects: { web: { path: ~/web, auth: { claude: { api_key: sk-ant-0123456789abcdef } } } }"), t.TempDir()); err == nil || strings.Contains(err.Error(), "0123456789") {
		t.Errorf("a key in mesh.yaml: %v", err)
	}
}

// Imported where it was made, what was left out is there again; on another
// computer it's said to be missing, and paths are the new home's.
func TestCarryIn(t *testing.T) {
	home := t.TempDir()
	orig := strings.ReplaceAll(secretMesh, "HOME", filepath.ToSlash(home))
	text, left := carried(t, home)
	back, still, moved, err := CarryIn("backup", []byte(text), []byte(orig), left, home, false)
	if err != nil || len(still) > 0 || len(moved) > 0 {
		t.Fatalf("still %v, moved %v, %v", still, moved, err)
	}
	was, err := ParseMesh("a", []byte(orig), home)
	if err != nil {
		t.Fatal(err)
	}
	is, err := ParseMesh("b", back, home)
	if err != nil {
		t.Fatal(err)
	}
	a, b := was.ProjectAt(Address{Name: "web"}), is.ProjectAt(Address{Name: "web"})
	if a.Path != b.Path || a.Overrides.MCP.V["db"].Env["PIN"] != b.Overrides.MCP.V["db"].Env["PIN"] || !slices.Equal(a.Overrides.Init.V, b.Overrides.Init.V) || a.Overrides.Instructions != b.Overrides.Instructions {
		t.Errorf("web was %+v\nis %+v", a, b)
	}
	if !slices.Equal(was.Host("devbox").SSHArgs, is.Host("devbox").SSHArgs) && runtime.GOOS != "windows" {
		t.Errorf("ssh_args were %q, are %q", was.Host("devbox").SSHArgs, is.Host("devbox").SSHArgs)
	}

	other := t.TempDir()
	// Another value in the same place, that isn't what was left out.
	now := "projects: { web: { path: ~/x, init: [make], mcp: { db: { command: [x], env: { PORT: 1 } } } } }"
	out, still, _, err := CarryIn("backup", []byte(text), []byte(now), left, other, false)
	if err != nil || len(still) != len(left) {
		t.Fatalf("%d of %d are still left out, %v", len(still), len(left), err)
	}
	m, err := ParseMesh("c", out, other)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.ProjectAt(Address{Name: "web"}).Path; got != filepath.Join(other, "code", "web") {
		t.Errorf("web is in %s", got)
	}
}

// A folder of another system can't be one here, and doesn't keep the rest
// from coming in.
func TestCarryInFromAnotherSystem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Unix path is one on the system drive there")
	}
	home := t.TempDir()
	out, _, moved, err := CarryIn("backup", []byte(`projects: { api: { path: 'D:\work\api', mounts: [{ path: 'D:\data', at: /data }] }, "web@box": { path: 'C:\web' } }
hosts: { box: { url: ssh://me@box, home: 'C:\Users\me\.agentyard-abc123' } }`), nil, nil, home, false)
	if err != nil || len(moved) != 2 {
		t.Fatalf("moved %v, %v", moved, err)
	}
	m, err := ParseMesh("x", out, home)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.ProjectAt(Address{Name: "api"}).Path; got != filepath.Join(home, "api") {
		t.Errorf("api is in %s", got)
	}
	if got := m.ProjectAt(Address{Name: "web", Host: "box"}).Path; got != `C:\web` {
		t.Errorf("web@box is in %s", got)
	}
}

// The names that machines have for the first computer aren't the second's.
func TestCarryInOnASecondComputer(t *testing.T) {
	text := "self: mac\nhosts:\n  box: { url: ssh://me@box, home: ~/.agentyard-abc123, as: mac-2 }\n"
	for _, c := range []struct{ now, self string }{{"", ""}, {"self: laptop", "laptop"}, {"self: box", ""}, {": broken", ""}} {
		out, _, _, err := CarryIn("backup", []byte(text), []byte(c.now), nil, t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		m, err := ParseMesh("x", out, "/h")
		if err != nil {
			t.Fatal(err)
		}
		if h := m.Host("box"); m.Self != c.self || h.As != "" || h.Home != "~/.agentyard-abc123" {
			t.Errorf("here %q: self is %q, the host %+v", c.now, m.Self, h)
		}
	}
}

func TestCarryInRefusesNonsense(t *testing.T) {
	for _, text := range []string{"[a, b]", "just text", "a: [", "\x00\x01", "a: &a [*a]", "projects: &p { x: *p }"} {
		out, _, _, err := CarryIn("backup", []byte(text), nil, []LeftOut{{"a"}, {}, {"projects", "x", "0"}}, t.TempDir(), true)
		if err == nil {
			_, err = ParseMesh("x", out, "/h")
		}
		if err == nil {
			t.Errorf("%q was taken", text)
		}
	}
}
