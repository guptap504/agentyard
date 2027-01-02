package broker

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

func (h *harness) reserve(addr string, paths ...string) (filesResult, error) {
	h.t.Helper()
	res, err := h.call(addr, wire.MethodFilesReserve, map[string]any{"paths": paths, "why": "the link"})
	var r filesResult
	if err == nil {
		err = json.Unmarshal(res, &r)
	}
	return r, err
}

// An agent and its subagents say which files each is changing: nobody gets
// what another has, or what's in it or around it.
func TestReserveFiles(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(teamMesh(1, "")))
	h.up("backend")
	h.up("backend/report")
	h.up("frontend")
	root := h.b.agents["backend"].spec.Path
	if !h.b.unisolated(h.b.agents["backend"].spec) {
		root = "/workspace"
	}
	h.human("backend", "go")
	h.human("backend/report", "go")
	ok := func(r filesResult, err error, want ...string) {
		t.Helper()
		if err != nil || !slices.Equal(pathsOf(r.Yours), want) {
			t.Fatalf("has %v, want %v (%v)", pathsOf(r.Yours), want, err)
		}
	}
	no := func(err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v, want %q", err, want)
		}
	}
	r, err := h.reserve("backend", "internal/link/", root+"/go.mod")
	ok(r, err, "internal/link", "go.mod")
	for _, x := range []string{"internal/link", "internal/link/session.go", "Internal/Link/a.go", "./internal/x/../link", "internal", ".", root, root + "/GO.mod", "internal/link/**"} {
		_, err = h.reserve("backend/report", "docs", x)
		no(err, "nothing is reserved")
		no(err, "backend, working, since just now: the link")
	}
	r, err = h.reserve("backend/report", "internal/linked", "docs/a")
	ok(r, err, "internal/linked", "docs/a")
	if len(r.Others) != 2 || r.Others[0].Agent != "backend" {
		t.Errorf("others: %+v", r.Others)
	}
	// A folder takes the place of what it has in it; again is no news.
	r, err = h.reserve("backend/report", "docs", "docs/a", "docs")
	ok(r, err, "internal/linked", "docs")
	// Another project's agent isn't in this folder.
	r, err = h.reserve("frontend", "internal/link")
	ok(r, err, "internal/link")
	if r.Note == "" {
		t.Error("it's alone and isn't told")
	}
	for x, want := range map[string]string{"": "empty", "src/*.go": "patterns", "a\nb": "no path"} {
		_, err = h.reserve("backend", x)
		no(err, want)
	}
	// Outside the project, by its full path.
	r, err = h.reserve("backend", root+"/../copy/go.mod")
	if err != nil || !strings.HasSuffix(r.Yours[2].Path, "/copy/go.mod") || !strings.HasPrefix(r.Yours[2].Path, "/") {
		t.Errorf("%+v %v", r.Yours, err)
	}

	// They outlast the daemon.
	h.restartBroker()
	_, err = h.reserve("backend/report", "go.mod")
	no(err, "go.mod (backend")

	// Given back: some, then all.
	_, err = h.call("backend", wire.MethodFilesRelease, map[string]any{"paths": []string{"README.md"}})
	no(err, "haven't reserved README.md")
	h.mustCall("backend", wire.MethodFilesRelease, map[string]any{"paths": []string{"internal"}})
	r, err = h.reserve("backend/report", "internal/link")
	ok(r, err, "internal/linked", "docs", "internal/link")
	h.mustCall("backend/report", wire.MethodFilesRelease, nil)
	r, err = h.reserve("backend", ".")
	if err != nil || len(r.Others) != 0 || !slices.Contains(pathsOf(r.Yours), ".") {
		t.Errorf("%+v %v", r, err)
	}
}

// Files come back by themselves from an agent that stopped or does nothing,
// and not from one at work, however long.
func TestReservedFilesLapse(t *testing.T) {
	h := newHarness(t, withStore(), withMesh(teamMesh(1, "")))
	h.up("backend")
	h.up("backend/report")
	h.human("backend", "go")
	if _, err := h.reserve("backend", "a"); err != nil {
		t.Fatal(err)
	}
	has := func() bool { return len(h.b.agents["backend"].reserved) > 0 }
	h.advance(time.Hour)
	if !has() {
		t.Fatal("gone while it works")
	}
	h.stop("backend", 0)
	h.advance(keptIdle - time.Minute)
	if !has() {
		t.Fatal("gone at once")
	}
	h.human("backend", "go on") // a turn begins anew
	h.advance(time.Minute)
	h.stop("backend", 0)
	h.advance(keptIdle - time.Minute)
	if !has() {
		t.Fatal("the first rest counted too")
	}
	h.advance(2 * time.Minute)
	if has() {
		t.Error("idle for long, and still has it")
	}
	if _, err := h.reserve("backend", "a"); err != nil {
		t.Fatal(err)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	if r, err := h.reserve("backend/report", "a"); err != nil || len(r.Yours) != 1 {
		t.Errorf("stopped, and still has it: %+v %v", r, err)
	}
}
