package rexcheck

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestLive tries $AGENTYARD_REX_NEW against $AGENTYARD_REX_WORKING, on
// servers of its own. $AGENTYARD_REX_FAILS, when set, is the check it has to
// fail.
func TestLive(t *testing.T) {
	o := Options{New: os.Getenv("AGENTYARD_REX_NEW"), Working: os.Getenv("AGENTYARD_REX_WORKING"), Server: os.Getenv("AGENTYARD_REX_SERVER_BIN"), Log: func(s string) { t.Log(s) }}
	if o.New == "" || o.Working == "" {
		t.Skip("integration test: set AGENTYARD_REX_NEW and AGENTYARD_REX_WORKING")
	}
	dir, err := os.MkdirTemp("/tmp", "ayrx-")
	if err != nil {
		t.Fatal(err)
	}
	if o.Dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	defer End(context.Background(), o.Dir)
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", res)
	if res.Failed != os.Getenv("AGENTYARD_REX_FAILS") {
		t.Fatalf("it failed %q: %s", res.Failed, res.Why)
	}
}
