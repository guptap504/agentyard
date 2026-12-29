package smolvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/testkit"
)

// TestITMachineLifecycle drives a real VM: create with labels, start, exec,
// stop, delete, and the errors in between.
func TestITMachineLifecycle(t *testing.T) {
	testkit.RequireIT(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := New(testkit.ITHome(t))
	name := fmt.Sprintf("smtest-a-drv-%d", os.Getpid())
	t.Cleanup(func() { c.Delete(context.Background(), name) })

	if m, err := c.Machine(ctx, name); err != nil || m.Exists {
		t.Fatalf("before create: %+v %v", m, err)
	}
	argv := []string{"smolvm", "machine", "create", "--name", name, "-I", "debian:trixie-slim", "--mem", "512", "--label", "agentyard.agent=drv", "--label", "agentyard.create=a=b"}
	if err := c.Create(ctx, argv); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, argv); !errors.Is(err, ErrConflict) {
		t.Errorf("second create: %v, want ErrConflict", err)
	}
	m, err := c.Machine(ctx, name)
	if err != nil || !m.Exists || m.Running || m.Labels["agentyard.agent"] != "drv" || m.Labels["agentyard.create"] != "a=b" {
		t.Fatalf("created: %+v %v", m, err)
	}
	ms, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range ms {
		found = found || (m.Name == name && m.Labels["agentyard.agent"] == "drv")
	}
	if !found {
		t.Errorf("%s not in ls with its labels", name)
	}

	if err := c.Start(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(ctx, name); err != nil {
		t.Errorf("start when running: %v", err)
	}
	if m, _ := c.Machine(ctx, name); !m.Running {
		t.Errorf("not running after start: %+v", m)
	}
	out, err := c.Output(ctx, name, ExecOpts{User: "root", Env: []string{"X=hello"}}, []string{"sh", "-c", `echo "$X $(id -un)"`})
	if err != nil || strings.TrimSpace(string(out)) != "hello root" {
		t.Errorf("exec: %q %v", out, err)
	}
	_, err = c.Output(ctx, name, ExecOpts{}, []string{"sh", "-c", "echo bad >&2; exit 3"})
	var ee *ExitError
	if !errors.As(err, &ee) || ee.ExitCode != 3 || !strings.Contains(ee.Stderr, "bad") {
		t.Errorf("failing exec: %v", err)
	}
	if runtime.GOOS != "windows" { // smolvm waits forever there, and agentyard never does this
		out, err = c.Output(ctx, name, ExecOpts{Stdin: []byte("piped\n")}, []string{"cat"})
		if err != nil || string(out) != "piped\n" {
			t.Errorf("stdin exec: %q %v", out, err)
		}
	}

	if err := c.Stop(ctx, name); err != nil {
		t.Fatal(err)
	}
	if m, _ := c.Machine(ctx, name); m.Running {
		t.Errorf("running after stop: %+v", m)
	}
	if _, err := c.Output(ctx, name, ExecOpts{}, []string{"true"}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("exec on a stopped VM: %v, want ErrNotRunning", err)
	}
	if err := c.Delete(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, name); err != nil {
		t.Errorf("second delete: %v", err)
	}
	if m, _ := c.Machine(ctx, name); m.Exists {
		t.Errorf("exists after delete: %+v", m)
	}
	if err := c.Start(ctx, name); !errors.Is(err, ErrNotFound) {
		t.Errorf("start of a deleted VM: %v, want ErrNotFound", err)
	}
}

// TestITAgainAndAgain does what an agent's sandbox does, $AGENTYARD_IT_ROUNDS
// times: smolvm on Windows gets stuck now and then, and that has to pass
// unnoticed, with nothing of the killed ones left.
func TestITAgainAndAgain(t *testing.T) {
	testkit.RequireIT(t)
	rounds, _ := strconv.Atoi(os.Getenv("AGENTYARD_IT_ROUNDS"))
	if rounds == 0 {
		t.Skip("AGENTYARD_IT_ROUNDS says how often")
	}
	c := New(testkit.ITHome(t))
	stuck := 0
	ctx := context.WithValue(t.Context(), linesKey{}, func(s string) {
		if strings.Contains(s, "trying again") {
			stuck++
			t.Log(s)
		}
	})
	for i := range rounds {
		name := fmt.Sprintf("smtest-a-again-%d-%d", os.Getpid(), i)
		out := filepath.Join(t.TempDir(), "pack")
		start := time.Now()
		err := func() error {
			defer c.Delete(context.Background(), name)
			if err := c.Create(ctx, []string{"smolvm", "machine", "create", "--name", name, "-I", "debian:trixie-slim", "--mem", "512"}); err != nil {
				return err
			}
			if err := c.Start(ctx, name); err != nil {
				return err
			}
			if _, err := c.Output(ctx, name, ExecOpts{User: "root"}, []string{"sh", "-c", "echo kept > /root/kept"}); err != nil {
				return err
			}
			if err := c.Stop(ctx, name); err != nil {
				return err
			}
			if err := c.Start(ctx, name); err != nil {
				return err
			}
			if b, err := c.Output(ctx, name, ExecOpts{User: "root"}, []string{"cat", "/root/kept"}); err != nil || string(b) != "kept\n" {
				return fmt.Errorf("a file after a restart: %q, %w", b, err)
			}
			if err := c.Stop(ctx, name); err != nil {
				return err
			}
			_, err := c.Command(ctx, []string{"smolvm", "pack", "create", "--from-vm", name, "-o", out})
			return err
		}()
		packed, _ := filepath.Glob(out + "*")
		if err != nil || len(packed) == 0 {
			t.Errorf("round %d: %v, packed %q", i+1, err, packed)
		}
		for _, p := range packed {
			os.Remove(p)
		}
		t.Logf("round %d took %s", i+1, time.Since(start).Round(time.Second))
	}
	if left, _ := filepath.Glob(filepath.Join(c.cache(), "vms", "*", scratch)); len(left) > 0 {
		t.Errorf("left of the packs: %q", left)
	}
	t.Logf("%d rounds, stuck %d times", rounds, stuck)
}
