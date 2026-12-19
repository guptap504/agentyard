package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
)

// fakeRemote plays a Linux machine of this CPU type over ssh.
type fakeRemote struct {
	bin  []byte   // what was copied there
	cmds []string // every remote command
	man  setup.Manifest
	// allowed is the name host allow was run with there.
	allowed   string
	restarted bool // daemon restart --if-older ran there
}

func (f *fakeRemote) run(_ context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	cmd := args[len(args)-1]
	f.cmds = append(f.cmds, cmd)
	sum := func() string { s := sha256.Sum256(f.bin); return hex.EncodeToString(s[:]) + "  " + remoteBin + "\n" }
	switch {
	case cmd == "uname -sm":
		io.WriteString(stdout, "Linux "+map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]+"\n")
	case strings.HasPrefix(cmd, "sha256sum"):
		if f.bin == nil {
			return &exitErr{}
		}
		io.WriteString(stdout, sum())
	case strings.HasPrefix(cmd, "mkdir -p ~/.agentyard/bin && cat >"):
		f.bin, _ = io.ReadAll(stdin)
		io.WriteString(stdout, sum())
	case cmd == remoteBin+" setup --json":
		for _, e := range []progress.Event{{Step: "platform", Status: progress.OK, Msg: "Linux on arm64"}, {Step: "sandbox", Status: progress.Warn, Msg: "agents here run without isolation"}} {
			b, _ := json.Marshal(e)
			stdout.Write(append(b, '\n'))
		}
		io.WriteString(stdout, "\nAgents on this machine run without isolation.\n") // text after the events is skipped
	case strings.HasPrefix(cmd, "cat ~/.agentyard/runtime/manifest.json"):
		json.NewEncoder(stdout).Encode(f.man)
	case strings.HasPrefix(cmd, remoteBin+" host allow "):
		f.allowed = strings.TrimPrefix(cmd, remoteBin+" host allow ")
	case strings.HasPrefix(cmd, "test -f"):
		return &exitErr{}
	case cmd == remoteBin+" daemon restart --if-older":
		f.restarted = true
		io.WriteString(stdout, "restarted the daemon (pid 1 → 2, build x); 0 agent(s) kept running\n")
	}
	return nil
}

type exitErr struct{}

func (*exitErr) Error() string { return "exit status 1" }

func TestHostAdd(t *testing.T) {
	if runtime.GOOS != "linux" {
		// binaryFor needs a linux-<arch> build beside the test binary.
		exe, _ := os.Executable()
		dir := filepath.Join(filepath.Dir(exe), "linux-"+runtime.GOARCH)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agentyard"), []byte("linux build"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	f := &fakeRemote{man: setup.Manifest{Sandbox: setup.SandboxNone, SandboxWhy: "this machine has no /dev/kvm"}}
	old := sshRun
	sshRun = f.run
	t.Cleanup(func() { sshRun = old })
	home := t.TempDir()
	env := Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
	var evs []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), "devbox", progress.OpSetup, nil)
	res, err := addHost(context.Background(), env, hostAddRequest{Name: "devbox", Target: "me@devbox"}, rep)
	if err != nil {
		t.Fatal(err)
	}
	if f.allowed == "" {
		t.Error("host allow didn't run there")
	}
	if !f.restarted {
		t.Error("an older daemon there wasn't restarted")
	}
	if res.Manifest.Sandbox != setup.SandboxNone || res.ClaudeLogin || len(f.bin) == 0 {
		t.Errorf("result %+v, copied %d bytes", res, len(f.bin))
	}
	var steps []string
	for _, e := range evs {
		steps = append(steps, e.Step+" "+string(e.Status))
		if e.Agent != "devbox" {
			t.Errorf("event for %q", e.Agent)
		}
	}
	if got := strings.Join(steps, ", "); got != "ssh start, ssh ok, copy start, copy ok, platform ok, sandbox warn, daemon start, daemon ok, mesh ok" {
		t.Errorf("steps: %s", got)
	}
	m, err := config.LoadMesh(config.MeshFile(home), env.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	if h := m.Host("devbox"); h == nil || h.URL != "ssh://me@devbox" || h.Agentyard != remoteBin {
		t.Errorf("host %+v", h)
	}
	if h := m.Host("devbox"); h != nil && h.ForwardLogin {
		t.Error("forward_login without a yes")
	}
	// Again, with ssh args and a yes to forwarding: the same build isn't
	// copied twice, and the entry is replaced.
	f.cmds = nil
	asked := false
	req := hostAddRequest{Name: "devbox", Target: "me@devbox", SSHArgs: []string{"-i", "~/.ssh/dev box"},
		Forward: func(r hostAddResult) bool { asked = !r.ClaudeLogin; return true }}
	if _, err := addHost(context.Background(), env, req, nil); err != nil {
		t.Fatal(err)
	}
	if !asked {
		t.Error("not asked about forwarding with no login there")
	}
	m, err = config.LoadMesh(config.MeshFile(home), env.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	if h := m.Host("devbox"); h == nil || !h.ForwardLogin || strings.Join(h.SSHArgs, "|") != "-i|~/.ssh/dev box" || h.URL != "ssh://me@devbox" {
		t.Errorf("host after the second add: %+v", h)
	}
	var out bytes.Buffer
	env.Stdout = &out
	if err := runHostForward(env, []string{"devbox", "off"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := config.LoadMesh(config.MeshFile(home), env.UserHome); m.Host("devbox").ForwardLogin || len(m.Host("devbox").SSHArgs) != 2 {
		t.Errorf("after forward off: %+v", m.Host("devbox"))
	}
	for _, c := range f.cmds {
		if strings.Contains(c, "cat >") {
			t.Error("copied again")
		}
	}
	if !bytes.Contains([]byte(strings.Join(f.cmds, "\n")), []byte("setup --json")) {
		t.Error("setup didn't run again")
	}
}
