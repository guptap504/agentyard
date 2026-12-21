package codex_test

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }

// itRex is a throwaway Rex server.
type itRex struct{ addr string }

func startITRex(t *testing.T) itRex {
	t.Helper()
	dir, err := os.MkdirTemp("", "smtr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	addr := "unix://" + filepath.Join(dir, "rx.sock")
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { srv.Process.Signal(syscall.SIGTERM); srv.Wait() }) })
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, _ := exec.Command("rex", "-S", addr, "--autostart=false", "api", "call", "server.status").CombinedOutput()
		if strings.Contains(string(out), "instance_id") {
			return itRex{addr: addr}
		}
		if time.Now().After(deadline) {
			t.Fatalf("rex server didn't start: %s", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// plain strips escape sequences from a VT capture, for logs.
func plain(vt string) string {
	var b strings.Builder
	sc := bufio.NewScanner(strings.NewReader(vt))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		rs := []rune(sc.Text())
		var out []rune
		for i := 0; i < len(rs); i++ {
			if rs[i] == 0x1b {
				j := i + 1
				if j < len(rs) && rs[j] == '[' {
					for j++; j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e); j++ {
					}
				} else if j < len(rs) && rs[j] == ']' {
					for ; j < len(rs) && rs[j] != 0x07; j++ {
					}
				}
				i = j
				continue
			}
			out = append(out, rs[i])
		}
		b.WriteString(strings.TrimRight(string(out), " ") + "\n")
	}
	return b.String()
}
