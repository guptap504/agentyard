package container

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/guptap504/agentyard/internal/spec"
)

// Only untagged images of this home are asked for, and one the engine keeps,
// as a container was made from it, is no reason to stop.
func TestDropOld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake engine is a shell script")
	}
	home := t.TempDir()
	engine, calls := filepath.Join(home, "engine"), filepath.Join(home, "calls")
	script := `#!/bin/sh
echo "$*" >> ` + calls + `
case "$*" in
images*) echo sha256:a; echo sha256:b ;;
"rmi sha256:a") echo "image is being used by stopped container" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(engine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &CLI{Home: home, Engine: engine}
	if held, err := c.DropOld(t.Context(), spec.TemplatePlan{}); held || err != nil {
		t.Fatal(held, err)
	}
	b, _ := os.ReadFile(calls)
	want := "images -q --no-trunc --filter dangling=true --filter label=" + spec.LabelHome + "=" + spec.HomeID(home) + "\nrmi sha256:a\nrmi sha256:b\n"
	if string(b) != want {
		t.Fatalf("%s", b)
	}
}
