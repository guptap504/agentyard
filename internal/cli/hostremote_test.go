//go:build !windows

package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The copy of agentyard to another machine, run by a shell here: a
// connection that's cut leaves the agentyard that's there alone, and a copy
// that still hangs there has no part in the next one.
func TestCopyThatIsCut(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".agentyard", "bin", "agentyard")
	whole := strings.Repeat("the whole program\n", 1000)
	s := sha256.Sum256([]byte(whole))
	want := hex.EncodeToString(s[:])
	copying := func() (io.WriteCloser, *exec.Cmd) {
		c := exec.Command("/bin/sh", "-c", unixRemote{dir: ownDir}.write(remoteBin, want))
		c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		in, err := c.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		return in, c
	}
	is := func(what, text string) {
		t.Helper()
		if b, err := os.ReadFile(bin); err != nil || string(b) != text {
			t.Fatalf("%s: %d bytes there, not %d: %v", what, len(b), len(text), err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("the one before"), 0o755); err != nil {
		t.Fatal(err)
	}

	in, c := copying()
	io.WriteString(in, whole[:5000])
	in.Close() // as sshd does when the connection goes
	if c.Wait() == nil {
		t.Error("half a program is a copy that worked")
	}
	is("after half a copy", "the one before")

	hung, first := copying()
	io.WriteString(hung, whole[:5000])
	time.Sleep(300 * time.Millisecond) // it's writing
	in, c = copying()
	io.WriteString(in, whole)
	in.Close()
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	is("the next copy", whole)
	io.WriteString(hung, "more")
	time.Sleep(300 * time.Millisecond)
	is("with the first one still writing", whole)
	hung.Close()
	_ = first.Wait()
	is("once the first one ended", whole)
	if left, _ := filepath.Glob(bin + "?*"); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}
