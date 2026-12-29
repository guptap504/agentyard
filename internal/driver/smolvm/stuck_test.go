package smolvm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
)

func TestTriesOn(t *testing.T) {
	if n := len(triesOn("darwin", 1, 2)); n != 1 {
		t.Errorf("darwin: %d tries", n)
	}
	if ts := triesOn("windows", 1, 2); len(ts) != 3 || ts[0] != 1 || ts[2] != 2 {
		t.Errorf("windows: %v", ts)
	}
}

// hangs is a runner whose first n calls of verb never end.
func hangs(n int, verb string, ran *[]string) Runner {
	return func(ctx context.Context, args []string, _ []byte) ([]byte, []byte, int, error) {
		*ran = append(*ran, args[1])
		if args[1] == verb && n > 0 {
			n--
			<-ctx.Done()
			return nil, []byte("waiting\n"), -1, ctx.Err()
		}
		return nil, nil, 0, nil
	}
}

func TestStartAgain(t *testing.T) {
	defer func(was tries) { startTries = was }(startTries)
	ms := 30 * time.Millisecond
	startTries = tries{ms, ms, ms}
	var ran []string
	c := &CLI{Run: hangs(2, "start", &ran)}
	if err := c.Start(context.Background(), "x"); err != nil || strings.Join(ran, " ") != "start stop start stop start" {
		t.Errorf("%v, ran %q", err, ran)
	}
	ran = nil
	c.Run = hangs(3, "start", &ran)
	if err := c.Start(context.Background(), "x"); !errors.Is(err, driver.ErrStuck) || strings.Join(ran, " ") != "start stop start stop start stop" {
		t.Errorf("%v, ran %q", err, ran)
	}
}

func TestPackAgain(t *testing.T) {
	defer func(was tries) { packTries = was }(packTries)
	ms := 30 * time.Millisecond
	packTries = tries{ms, ms}
	var ran, said []string
	c := &CLI{Run: hangs(1, "create", &ran)}
	argv := []string{"smolvm", "pack", "create", "--from-vm", "x", "-o", "y"}
	if _, err := c.Command(context.WithValue(context.Background(), linesKey{}, func(s string) { said = append(said, s) }), argv); err != nil || len(ran) != 2 {
		t.Errorf("%v, ran %q", err, ran)
	}
	if len(said) != 1 || !strings.Contains(said[0], "trying again (2 of 2)") {
		t.Errorf("said %q", said)
	}
}

// A template's start is stuck only when smolvm says so: its init may take long.
func TestStartTemplate(t *testing.T) {
	defer func(was tries) { startTries = was }(startTries)
	ms := 20 * time.Millisecond
	startTries = tries{ms, ms, ms}
	say := ""
	c := &CLI{Run: func(ctx context.Context, _ []string, _ []byte) ([]byte, []byte, int, error) {
		linesFrom(ctx)(say)
		select {
		case <-ctx.Done():
			return nil, nil, -1, ctx.Err()
		case <-time.After(5 * ms):
			return nil, nil, 0, nil
		}
	}}
	argv := []string{"smolvm", "machine", "start", "--name", "b"}
	for line, stuck := range map[string]bool{
		"  preparing the workload (a first start unpacks the machine image)... 60s": false,
		"  preparing the workload (a first start unpacks the machine image)... 90s": true,
		"init: 90s": false,
	} {
		say = line
		if _, err := c.Command(context.Background(), argv); errors.Is(err, driver.ErrStuck) != stuck || !stuck && err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}
	say = "  preparing the workload... 90s"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Command(ctx, argv); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// Only the killed pack's helper goes: not another's, and no machine.
func TestDropScratch(t *testing.T) {
	cache := t.TempDir()
	dir := func(name, mark string) string {
		d := filepath.Join(cache, "vms", name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(d, "storage.raw"), []byte("x"), 0o644)
		if mark != "" {
			os.WriteFile(filepath.Join(d, scratch), []byte(mark), 0o644)
		}
		return d
	}
	mine, longer, machine := dir("a", "pack-fromvm-12-99"), dir("b", "pack-fromvm-123-99"), dir("c", "")
	dropScratch(cache, 12)
	if _, err := os.Stat(mine); !os.IsNotExist(err) {
		t.Errorf("it's still there: %v", err)
	}
	for _, d := range []string{longer, machine} {
		if _, err := os.Stat(d); err != nil {
			t.Error(err)
		}
	}
}

func TestPackEnv(t *testing.T) {
	const helper = "SMOLVM_EXPORT_HELPER_MEMORY_MIB="
	for _, c := range []struct {
		goos string
		env  []string
		want string
	}{
		{"windows", []string{"A=1"}, "A=1 " + helper + "1024"},
		{"windows", []string{helper + "512"}, helper + "512"}, // the user's
		{"darwin", []string{"A=1"}, "A=1"},
	} {
		if got := strings.Join(packEnv(c.goos, c.env), " "); got != c.want {
			t.Errorf("%s %q: %q", c.goos, c.env, got)
		}
	}
}

func TestTriesOfACheck(t *testing.T) {
	c := &CLI{Try: time.Minute}
	if got := c.tries(triesOn("windows", 5*time.Minute, 30*time.Minute)); !slices.Equal(got, tries{time.Minute, time.Minute, time.Minute}) {
		t.Errorf("windows: %v", got)
	}
	if got := c.tries(triesOn("linux", 5*time.Minute, 30*time.Minute)); !slices.Equal(got, tries{30 * time.Minute}) {
		t.Errorf("linux: %v", got)
	}
	if got := (&CLI{}).tries(triesOn("windows", 1, 2)); !slices.Equal(got, tries{1, 1, 2}) {
		t.Errorf("no check: %v", got)
	}
}
