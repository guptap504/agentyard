package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/ui"
)

// Another Python chosen in Settings brings no toolchain, and no host, that
// the agent has put a marker file in the folder for.
func TestPythonChangeBringsNothingElse(t *testing.T) {
	home, user := t.TempDir(), t.TempDir()
	repo := filepath.Join(user, "app")
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, "pyproject.toml"), []byte("[project]\nname = \"app\"\nrequires-python = \">=3.12\"\n"), 0o644)
	b := newUIBackend(testEnv(t, home, user, func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }))
	plan, err := b.PlanAdd(t.Context(), ui.AddRequest{Path: repo, Detect: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Add(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module x\n\ngo 1.24\n"), 0o644)
	st, err := b.Settings("app")
	if err != nil || !slices.Equal(st.Toolchains, []string{"python"}) {
		t.Fatalf("%+v, %v", st, err)
	}
	st.Python = "pyenv"
	if err := b.SaveSettings("app", st); err != nil {
		t.Fatal(err)
	}
	if st, err = b.Settings("app"); err != nil || st.Python != "pyenv" || !slices.Equal(st.Toolchains, []string{"python"}) || slices.Contains(st.Egress, "proxy.golang.org") {
		t.Errorf("after it: %+v, %v", st, err)
	}
}
