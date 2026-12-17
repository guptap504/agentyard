package audit

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRecordQuery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for i, e := range []Entry{
		{Kind: "task_created", Agent: "frontend", Task: "t-1", Trace: "tr-1", Detail: map[string]any{"to": "backend", "tool_use_id": "toolu_1"}},
		{Kind: "delivered", Agent: "backend", Task: "t-1", Trace: "tr-1"},
		{Kind: "task_created", Agent: "lead", Task: "t-2", Trace: "tr-2"},
	} {
		e.At = t0.Add(time.Duration(i) * time.Second)
		if err := l.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	got, err := l.Query(ctx, Filter{Trace: "tr-1"})
	if err != nil || len(got) != 2 || got[0].Kind != "task_created" || got[0].Detail["tool_use_id"] != "toolu_1" || !got[1].At.Equal(t0.Add(time.Second)) {
		t.Fatalf("trace query = %+v, %v", got, err)
	}
	if got, _ := l.Query(ctx, Filter{Kind: "task_created", After: got[0].ID}); len(got) != 1 || got[0].Task != "t-2" {
		t.Errorf("kind+after = %+v", got)
	}
	if got, _ := l.Query(ctx, Filter{Limit: 1}); len(got) != 1 {
		t.Errorf("limit = %d", len(got))
	}
	l.Close()

	// Reopening keeps the entries; concurrent writers don't fail.
	l, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := l.Record(Entry{Kind: "ping"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if all, _ := l.Query(ctx, Filter{}); len(all) != 23 {
		t.Errorf("after reopen: %d entries", len(all))
	}
}
