package broker

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/spec"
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
