package guest

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// What a harness does its own way with a call is told to its own agents, and
// to no other's.
func TestToolsNameNoOtherHarness(t *testing.T) {
	text := func(defs []toolDef) string {
		var b strings.Builder
		for _, td := range defs {
			schema, _ := json.Marshal(td.tool.InputSchema)
			b.WriteString(td.tool.Description + string(schema) + "\n")
		}
		return b.String()
	}
	texts := map[string]string{"": instructions + text(tools())}
	for _, a := range harness.All() {
		defs := tools()
		if f := a.Context().Tools; f != nil {
			defs = adaptTools(f, defs)
		}
		texts[a.Info().Name] = a.Context().MCPInstructions + text(defs)
	}
	for of, s := range texts {
		for _, a := range harness.All() {
			in := a.Info()
			if in.Name == of {
				continue
			}
			if at := regexp.MustCompile(`\b(` + regexp.QuoteMeta(in.Label) + `|` + regexp.QuoteMeta(in.Short) + `)\b`).FindStringIndex(s); at != nil {
				t.Errorf("the tools of %q name %s: …%s…", of, in.Label, s[max(0, at[0]-60):min(len(s), at[1]+60)])
			}
		}
	}
	if !strings.Contains(texts["claude"], "Claude Code moves the call to the background") || !strings.Contains(texts["claude"], "Never Claude Code's background task id.") {
		t.Errorf("Claude's tools don't say what it does with a long call")
	}
	if !strings.Contains(texts["agy"], "as an agy background task until the peer replies") {
		t.Errorf("agy's tools don't say what it does with a long call")
	}
}

// An agent whose environment names no harness has the default one.
func TestNoHarnessIsTheDefault(t *testing.T) {
	for _, of := range []string{"", harness.DefaultName()} {
		b := &bridge{harness: of}
		NewMCPServer(b, "dev")
		if len(b.tools) == 0 || b.adapter() != harness.Default() {
			t.Errorf("%q: %v", of, b.adapter())
		}
	}
	if (&bridge{harness: "another"}).adapter() != nil {
		t.Error("a harness there's no adapter of has one")
	}
}
