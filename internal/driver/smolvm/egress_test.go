package smolvm

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Each destination a VM's egress policy refused is logged once, new ones
// only, and a guest's odd names don't break a line.
func TestWatchDenials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script plays smolvm")
	}
	now := time.Now().UTC()
	ev := func(at time.Time, op, dest string) string {
		return `{"timestamp":"` + at.Format(time.RFC3339) + `","operation":"` + op + `","dest":"` + dest + `"}`
	}
	bin := filepath.Join(t.TempDir(), "smolvm")
	os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" >\""+bin+".args\"\ncat <<'X'\n["+strings.Join([]string{
		ev(now.Add(-time.Hour), "resolve", "old.example"),
		ev(now.Add(time.Second), "resolve", "api.github.com"), ev(now.Add(time.Second), "resolve", "api.github.com"),
		ev(now.Add(time.Second), "connect", "93.184.215.14:443"), ev(now.Add(time.Second), "resolve", `a\nlevel=ERROR b`),
	}, ",")+"]\nX\n"), 0o755)
	var log strings.Builder
	p := &Ports{CLI: &CLI{Bin: bin}, Log: slog.New(slog.NewTextHandler(&log, nil))}
	done := make(chan struct{})
	close(done) // its relay ended: one last look
	p.watchDenials(context.Background(), "vm-1", done)
	out := log.String()
	if strings.Count(out, "host=api.github.com") != 1 || !strings.Contains(out, "vm=vm-1 operation=resolve") || !strings.Contains(out, "operation=connect host=93.184.215.14:443") ||
		strings.Contains(out, "old.example") || !strings.Contains(out, "a?level=ERROR?b") || strings.Count(out, "\n") != 3 {
		t.Errorf("log:\n%s", out)
	}
	if args, _ := os.ReadFile(bin + ".args"); !strings.Contains(string(args), "machine egress-events") || !strings.Contains(string(args), "--name vm-1 --json") {
		t.Errorf("smolvm %s", args)
	}
}
