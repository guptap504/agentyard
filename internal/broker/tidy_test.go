package broker

import (
	"testing"

	"github.com/guptap504/agentyard/internal/wire"
)

func TestTidyArtifactsDropsPlaceholders(t *testing.T) {
	a := tidyArtifacts(&wire.Artifacts{Commit: "none", Branch: "main", Tests: "N/A.", Deviations: " None. ", Breaking: "the body is now an object", Files: []string{"main.go"}})
	if a.Commit != "" || a.Tests != "" || a.Deviations != "" {
		t.Errorf("placeholders kept: %+v", a)
	}
	if a.Branch != "main" || a.Breaking != "the body is now an object" || len(a.Files) != 1 {
		t.Errorf("real values lost: %+v", a)
	}
	if tidyArtifacts(nil) != nil {
		t.Error("nil should stay nil")
	}
}
