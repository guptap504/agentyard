package clean

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/rexhome"
)

// The Rex server state of the server agentyard uses is kept, and so is
// any running server's; a stopped other server's goes, with its log.
func TestCleanRexState(t *testing.T) {
	home := t.TempDir()
	servers := filepath.Join(rexhome.StateDir(home), "servers")
	cur := "unix:///ay/rex/_server.sock"
	mk := func(key string, pid int) string {
		d := filepath.Join(servers, key)
		if err := os.MkdirAll(filepath.Join(d, "snapshot"), 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(d, "snapshot.lock"), []byte(`{"v":1,"pid":`+strconv.Itoa(pid)+`}`), 0o600)
		os.WriteFile(d+".log", []byte("log"), 0o600)
		return d
	}
	own := mk(rexhome.StateKey(cur), 10)              // not running: still kept
	live := mk(rexhome.StateKey("unix:///other"), 20) // running
	gone := mk(rexhome.StateKey("unix:///old"), 30)   // stopped
	alive := map[int]bool{20: true}
	in := Inputs{Home: home, Mesh: &config.Mesh{}, NoSmolvm: true, RexAddr: cur, Alive: func(pid int) bool { return alive[pid] }}
	p, err := Make(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	var removed, kept []string
	for _, it := range p.Remove {
		if it.Kind == KindRexState {
			removed = append(removed, it.Path)
		}
	}
	for _, it := range p.Kept {
		if it.Kind == KindRexState {
			kept = append(kept, it.Path)
		}
	}
	if len(removed) != 1 || removed[0] != gone || len(kept) != 2 {
		t.Fatalf("removed %v, kept %v", removed, kept)
	}
	alive[30] = true // started again since the plan: left alone
	if r := p.Do(context.Background()); len(r.Failed) != 1 {
		t.Fatalf("removed a running server's state: %+v", r)
	}
	delete(alive, 30)
	if r := p.Do(context.Background()); len(r.Failed) != 0 {
		t.Fatalf("%+v", r)
	}
	for _, d := range []string{own, live} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s: %v", d, err)
		}
	}
	if _, err := os.Stat(gone); err == nil {
		t.Error("the stopped server's state stayed")
	}
	if _, err := os.Stat(gone + ".log"); err == nil {
		t.Error("its log stayed")
	}
	// No way to tell a running pid: nothing goes.
	in.Alive = nil
	mk(rexhome.StateKey("unix:///old"), 30)
	if p, _ := Make(context.Background(), in); len(p.Remove) != 0 {
		t.Errorf("removed without knowing: %+v", p.Remove)
	}
}
