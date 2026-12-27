package smolvmcheck

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

// TestITCheck tries the smolvm at AGENTYARD_IT_SMOLVM_NEW beside the one on
// the PATH: go test -run IT -v ./internal/smolvmcheck, with AGENTYARD_IT=1.
// Its machines are in a folder of its own, never in smolvm's own.
func TestITCheck(t *testing.T) {
	testkit.RequireIT(t)
	bin, working := os.Getenv("AGENTYARD_IT_SMOLVM_NEW"), os.Getenv("AGENTYARD_IT_SMOLVM")
	if bin == "" || working == "" {
		t.Skip("AGENTYARD_IT_SMOLVM_NEW and AGENTYARD_IT_SMOLVM name no smolvm to try, and to go back to")
	}
	have, _ := filepath.Glob(filepath.Join(testkit.ITHome(t), "templates", "*.smolmachine"))
	if len(have) == 0 {
		t.Skip("no template in the IT home: go test -run IT ./internal/template")
	}
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp" // sockets' paths are short
	}
	dir, err := os.MkdirTemp(base, "ayck-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	if why := Hold(have[0], dir); why != "" {
		t.Skip(why)
	}
	res, err := Run(context.Background(), Options{New: bin, Working: working, Template: have[0], Dir: dir, Log: func(s string) { t.Log(s) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", res)
	if want := os.Getenv("AGENTYARD_IT_FAILS"); (res.Failed != "") != (want != "") {
		t.Fatalf("it found %+v", res)
	}
}
