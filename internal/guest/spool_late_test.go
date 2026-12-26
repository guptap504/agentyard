package guest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Late hooks are read back in the order they were written, even when the
// clock hasn't moved between two of them (Windows' can stand still for
// milliseconds) or has gone back.
func TestLateHooksKeepTheirOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool.jsonl")
	dir := lateDir(path)
	if got := lateStamp(dir, 1000); got != 1000 {
		t.Errorf("no late hooks yet: stamp %d, want the clock's 1000", got)
	}
	// 300 in a row: far more than fit between two ticks of a coarse clock.
	for i := range 300 {
		if err := spoolLate(path, fmt.Appendf(nil, `{"n":%d}`, i)); err != nil {
			t.Fatal(err)
		}
	}
	ents, err := os.ReadDir(dir) // by name, as takeLate reads them
	if err != nil || len(ents) != 300 {
		t.Fatalf("%d late hooks, %v", len(ents), err)
	}
	for i, e := range ents {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if want := fmt.Sprintf(`{"n":%d}`, i); strings.TrimSpace(string(b)) != want {
			t.Fatalf("late hook %d is %s, want %s (%s)", i, b, want, e.Name())
		}
	}
	// The clock standing still, or behind: the next stamp is still later
	// than the newest one there.
	var newest int64
	fmt.Sscanf(ents[len(ents)-1].Name()[:20], "%d", &newest)
	for _, now := range []int64{newest, newest - 5_000_000, 0} {
		if got := lateStamp(dir, now); got != newest+1 {
			t.Errorf("clock at %d with the newest at %d: stamp %d, want %d", now, newest, got, newest+1)
		}
	}
	if got := lateStamp(dir, newest+7); got != newest+7 {
		t.Errorf("clock ahead: stamp %d, want the clock's", got)
	}
}
