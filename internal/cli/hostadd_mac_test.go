//go:build darwin

package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/setup"
)

// Another Mac gets the Linux build its agents' VMs run beside agentyard:
// without it, its daemon doesn't start. The commands run as sshd would.
func TestHostAddMac(t *testing.T) {
	linuxBuild(t)
	there, home := t.TempDir(), t.TempDir()
	old := sshRun
	t.Cleanup(func() { sshRun = old })
	sshRun = func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		line := args[len(args)-1]
		if strings.HasPrefix(line, remoteBin+" host allow") {
			io.WriteString(out, `{"as":"mac"}`+"\n")
			return nil
		}
		if strings.HasPrefix(line, remoteBin) {
			os.MkdirAll(filepath.Join(there, ".agentyard/runtime"), 0o755)
			return os.WriteFile(filepath.Join(there, ".agentyard/runtime/manifest.json"), []byte(`{"sandbox":"none"}`), 0o600)
		}
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", line)
		cmd.Env = []string{"HOME=" + there, "PATH=/usr/bin:/bin"}
		cmd.Stdin, cmd.Stdout = in, out
		return cmd.Run()
	}
	env := Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: home, Stdout: io.Discard, Stderr: io.Discard}
	res, err := addHost(context.Background(), env, hostAddRequest{Name: "mini", Target: "me@mini", Space: ownAgentyard}, nil)
	if err != nil || res.OS != "darwin" || res.Manifest.Sandbox != setup.SandboxNone {
		t.Fatalf("%+v, %v", res, err)
	}
	b, _ := os.ReadFile(filepath.Join(there, ".agentyard/bin/linux-"+runtime.GOARCH+"/agentyard"))
	if string(b) != "linux build" {
		t.Errorf("the Linux build there: %q", b)
	}
}
