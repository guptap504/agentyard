package matrix

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestSSHStaysInItsHome proves, on this computer and with no ssh, that what
// agentyard has run on a machine lands in the throwaway home: the commands
// go through the test's ssh as they would, run here, in a computer whose
// "real" home and agentyard are fakes that must come out untouched.
func TestSSHStaysInItsHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /bin/sh to run the far side's commands")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, bin := filepath.Join(root, "real"), filepath.Join(root, "bin")
	dir := filepath.Join(root, "x", "matrix-home")
	for _, d := range []string{filepath.Join(real, ".agentyard", "bin"), bin, dir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	self, _ := os.Executable()
	if err := os.Symlink(self, filepath.Join(bin, "ssh")); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(real, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(".agentyard/mesh.yaml", "theirs\n")
	put(".agentyard/bin/agentyard", "theirs\n")
	before := tree(real)
	settings := func(s sshSettings) {
		b, _ := json.Marshal(s)
		if err := os.WriteFile(filepath.Join(bin, "ssh.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	settings(sshSettings{Target: "box", Dir: dir, Env: map[string]string{"EXTRA": "it's here"}})
	ssh := func(stdin string, args ...string) (string, error) {
		c := exec.Command(filepath.Join(bin, "ssh"), args...)
		c.Env = []string{"HOME=" + real, "PATH=/usr/bin:/bin", "AGENTYARD_HOME=" + filepath.Join(real, ".agentyard"), "SSH_AUTH_SOCK=/theirs"}
		c.Dir, c.Stdin = real, strings.NewReader(stdin)
		b, err := c.CombinedOutput()
		return string(b), err
	}
	do := func(stdin, command string) string {
		t.Helper()
		out, err := ssh(stdin, "-T", "-o", "BatchMode=yes", "--", "someone@box", command)
		if err != nil {
			t.Fatalf("%s: %v %s", command, err, out)
		}
		return out
	}

	if got := do("", `echo "$HOME|$AGENTYARD_HOME|$SMOLVM_DATA_DIR|$XDG_CONFIG_HOME|$XDG_RUNTIME_DIR|$SSH_AUTH_SOCK|$EXTRA|$(cd ~ && pwd)|$(pwd)"`); got !=
		dir+"|"+dir+"/.agentyard|"+dir+"/.smolvm|"+dir+"/.config|"+dir+"/.run||it's here|"+dir+"|"+dir+"\n" {
		t.Errorf("the environment there: %s", got)
	}
	// As a machine is added: the program piped to the tilde path, then run.
	do("ours\n", `mkdir -p ~/.agentyard/bin && cat > ~/.agentyard/bin/agentyard.new && mv ~/.agentyard/bin/agentyard.new ~/.agentyard/bin/agentyard`)
	do("", `sh -c 'echo "projects: {}" > "$HOME/.agentyard/mesh.yaml"'`)
	do("ours\n", `mkdir -p ~/.agentyard-abc123/bin && cat > ~/.agentyard-abc123/bin/agentyard`)
	do("", `echo x > "$(mktemp)"; echo y > "${XDG_DATA_HOME:-$HOME/.local/share}.txt" 2>/dev/null || mkdir -p ~/.local`)
	do("", `(sleep 0; echo "$HOME" > ~/later) & wait`)
	if out, err := ssh("", "box", "exit 7"); err == nil || err.(*exec.ExitError).ExitCode() != 7 {
		t.Errorf("the far side's exit code: %v %s", err, out)
	}

	for name, args := range map[string][]string{
		"another machine":          {"other", "true"},
		"a login":                  {"-t", "box"},
		"a tunnel to their daemon": {"-N", "-L", "/tmp/x:" + real + "/.agentyard/agentyardd.sock", "--", "box"},
		"a tunnel out of its home": {"-N", "-L", "/tmp/x:" + dir + "/../real/x", "--", "box"},
		"a tunnel back":            {"-N", "-R", "1:127.0.0.1:1", "box"},
	} {
		if out, err := ssh("", args...); err == nil || !strings.Contains(out, "matrix ssh:") {
			t.Errorf("%s isn't refused: %v %s", name, err, out)
		}
	}
	for _, bad := range []string{real, "/", "/root/matrix/..", filepath.Join(real, ".agentyard", "matrix"), filepath.Join(real, ".agentyard-abc123", "matrix"), "matrix", "/home/x/y"} {
		settings(sshSettings{Target: "box", Dir: bad})
		if out, err := ssh("", "box", "touch ~/reached"); err == nil {
			t.Errorf("home %s isn't refused: %s", bad, out)
		}
	}

	if after := tree(real); !slices.Equal(before, after) {
		t.Errorf("the real home changed:\nwas %q\nis  %q", before, after)
	}
	t.Logf("written, all in %s:\n%s", dir, strings.Join(tree(dir), "\n"))
	if _, err := os.Stat(filepath.Join(dir, ".agentyard", "bin", "agentyard")); err != nil {
		t.Error(err)
	}
}

// tree is every file under dir, with its text.
func tree(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out = append(out, rel+": "+strings.TrimSpace(string(b)))
		return nil
	})
	return out
}
