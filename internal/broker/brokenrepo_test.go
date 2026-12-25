package broker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

const (
	brokenSpec = "agent: [\n"
	asksEvil   = "access: {egress: [evil.example]}\n"
	asksWorse  = "access: {egress: [evil.example, worse.example]}\n"
)

// A .agentyard.yaml that can't be read is neither "nothing asked for" nor a
// yes: what was approved before it stays approved, no more and no less, over
// reloads, tries to start and a new daemon.
func TestBrokenRepoSpecKeepsTheApproval(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.plantSpec("backend", asksEvil)
	h.b.Refresh()
	broken := func() {
		t.Helper()
		h.plantSpec("backend", brokenSpec)
		h.b.Refresh()
		if _, err := h.b.RepoReview("backend"); err == nil {
			t.Error("a broken file is reviewed as if it asked for nothing")
		}
		for _, allow := range []bool{true, false} {
			if _, err := h.b.AnswerRepo("backend", allow, nil); err == nil {
				t.Errorf("answered a broken file (allow %v)", allow)
			}
		}
		_ = h.b.Restart("backend")
		h.advance(5 * time.Second)
		h.restartBroker()
		h.b.Refresh()
	}
	asked := func(s string) []string {
		t.Helper()
		h.plantSpec("backend", s)
		h.b.Refresh()
		var out []string
		for _, c := range h.review("backend").Asks() {
			out = append(out, c.New)
		}
		return out
	}

	broken()
	if a := asked(asksEvil); len(a) != 1 {
		t.Fatalf("never approved, mended: it asks for %q", a)
	}
	if _, err := h.b.AnswerRepo("backend", true, spec.AskIDs(h.review("backend").Changes)); err != nil {
		t.Fatal(err)
	}
	broken()
	if a := asked(asksEvil); len(a) != 0 {
		t.Errorf("the approval was dropped: it asks for %q", a)
	}
	if a := asked(asksWorse); len(a) != 1 {
		t.Errorf("mended with more: it asks for %q", a)
	}
	if _, err := h.b.AnswerRepo("backend", false, spec.AskIDs(h.review("backend").Changes)); err != nil {
		t.Fatal(err)
	}
	broken()
	if a := asked(asksWorse); len(a) != 1 || !h.review("backend").Refused {
		t.Errorf("the no was forgotten: %q", a)
	}
}

// What the user approved as an orchestrator added a project holds for a file
// that was broken just then, for that alone, and never over a later no.
func TestBrokenAsItWasAdded(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.root, "docs")
	gitRepo(t, dir)
	put := func(s string) { os.WriteFile(filepath.Join(dir, ".agentyard.yaml"), []byte(s), 0o644) }
	with := parseMesh(t, h.root, meshWith("  docs: { path: $ROOT/docs }\n", ""))
	put(asksEvil)
	s, err := spec.Resolve(with, "docs")
	if err != nil {
		t.Fatal(err)
	}
	hs, err := h.b.holdTo(with, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := spec.AskIDs(hs.Hold.Changes)
	h.b.preApprove("docs", ids)
	put(brokenSpec)
	h.b.SetMesh(with)
	put(asksWorse)
	h.b.Refresh()
	if r := h.review("docs"); len(r.Asks()) != 2 {
		t.Errorf("more than was approved: %+v", r.Asks())
	}
	put(asksEvil)
	h.b.Refresh()
	if r := h.review("docs"); len(r.Asks()) != 0 {
		t.Errorf("what was approved: %+v", r.Asks())
	}

	h.b.mu.Lock()
	a := h.b.agents["docs"]
	a.okRepo, a.deniedRepo, h.b.preOK["docs"] = nil, &repoNo{Asks: slices.Clone(ids)}, ids
	h.b.mu.Unlock()
	h.b.Refresh()
	if r := h.review("docs"); len(r.Asks()) != 1 || !r.Refused {
		t.Errorf("an older yes won over a no: %+v", r)
	}
}

// A restart with a .agentyard.yaml that can't be read stops nothing: not the
// agent that runs, nor one that starts, and mended it restarts.
func TestRestartWithABrokenRepoSpec(t *testing.T) {
	h := newHarness(t, withStore())
	be := h.up("backend")
	block := be.block
	refused := func(when string) {
		t.Helper()
		err := h.b.Restart("backend")
		if err == nil || !strings.Contains(err.Error(), ".agentyard.yaml") || !strings.Contains(err.Error(), "as it was") {
			t.Errorf("%s: %v", when, err)
		}
	}
	h.plantSpec("backend", brokenSpec)
	refused("running")
	h.advance(5 * time.Second)
	if h.state("backend") != state.Idle || be.block != block || slices.Contains(h.rex.Closes(), block) {
		t.Errorf("the running agent: %s, block %s, was %s", h.state("backend"), be.block, block)
	}
	h.plantSpec("backend", "agent: {}\n")
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(5 * time.Second)
	if h.state("backend") != state.Idle || be.block == block {
		t.Errorf("mended: %s, block %s, was %s", h.state("backend"), be.block, block)
	}

	fe := h.claude("frontend")
	if err := h.b.Up("frontend"); err != nil {
		t.Fatal(err)
	}
	h.advance(100 * time.Millisecond) // it has read its spec
	if h.state("frontend") != state.Starting {
		t.Fatalf("frontend is %s", h.state("frontend"))
	}
	h.plantSpec("frontend", brokenSpec)
	if err := h.b.Restart("frontend"); err == nil {
		t.Error("a starting agent's restart went on")
	}
	h.advance(5 * time.Second)
	if h.state("frontend") != state.Idle || fe.launches != 1 {
		t.Errorf("the starting agent: %s, launched %d times", h.state("frontend"), fe.launches)
	}
}
