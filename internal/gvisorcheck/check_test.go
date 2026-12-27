package gvisorcheck

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Without a template there's nothing to try with: that's no failure.
func TestHold(t *testing.T) {
	dir := t.TempDir()
	if why := Hold("", dir); !strings.Contains(why, "sandbox has been built") {
		t.Errorf("no template: %q", why)
	}
}

// Run fails no version when the one in use can't do it either.
func TestNotTriedIsNoFailure(t *testing.T) {
	dir := t.TempDir()
	none := filepath.Join(dir, "none")
	if res, err := Run(t.Context(), Options{New: none, Working: none, Rootfs: dir, Dir: filepath.Join(dir, "h"), Log: func(s string) { t.Log(s) }}); err == nil || res.Failed != "" {
		t.Errorf("%+v %v", res, err)
	}
	End(t.Context(), filepath.Join(dir, "h")) // nothing to end
}

// TestITRun runs the check: AGENTYARD_IT_RUNSC is the one in use,
// AGENTYARD_IT_RUNSC_NEW the new one and AGENTYARD_IT_ROOTFS a template.
// With AGENTYARD_IT_FAILS, that check has to fail.
func TestITRun(t *testing.T) {
	working, rootfs := os.Getenv("AGENTYARD_IT_RUNSC"), os.Getenv("AGENTYARD_IT_ROOTFS")
	if runtime.GOOS != "linux" || working == "" || rootfs == "" {
		t.Skip("needs Linux, AGENTYARD_IT_RUNSC and AGENTYARD_IT_ROOTFS")
	}
	o := Options{New: os.Getenv("AGENTYARD_IT_RUNSC_NEW"), Working: working, Rootfs: rootfs, Dir: t.TempDir(), Log: func(s string) { t.Log(s) }}
	if o.New == "" {
		o.New = working
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	res, err := Run(ctx, o)
	if err != nil || res.Failed != os.Getenv("AGENTYARD_IT_FAILS") {
		t.Errorf("%+v %v", res, err)
	}
}
