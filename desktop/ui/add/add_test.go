package add_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/uitest"
)

func TestShots(t *testing.T) {
	r := uitest.New(t)
	r.Click("Add a project")
	r.Settle()
	r.Shots("add-1")
	for _, x := range []string{"Isolation & login", "Access", "Tools & MCP", "Advanced"} {
		r.Click(x)
		r.Shots("add-" + x[:3])
	}
}

func TestOrch(t *testing.T) {
	r := uitest.New(t)
	r.App.AddOrchestrator.Set(true)
	r.Settle()
	r.Shots("orch")
}
