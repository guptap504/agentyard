package audit

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestQueueOrderAndFlush(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	q := NewQueue(l)
	for i := range 200 {
		q.Record(Entry{Kind: fmt.Sprintf("k%d", i)})
		q.Put("task/t-1", fmt.Appendf(nil, `{"n":%d}`, i))
	}
	q.Put("task/t-2", []byte("x"))
	q.Put("other", []byte("y"))
	got, err := q.Load("task/")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got["task/t-1"]) != `{"n":199}` || string(got["task/t-2"]) != "x" {
		t.Errorf("load = %q", got)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	q.Record(Entry{Kind: "after close"}) // dropped, never panics
	es, err := l.Query(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 200 || es[0].Kind != "k0" || es[199].Kind != "k199" {
		t.Errorf("%d entries, first %v", len(es), es[0].Kind)
	}
}
