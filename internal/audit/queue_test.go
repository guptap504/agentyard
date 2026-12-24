package audit

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// What's written while another program has the database is in it after.
func TestQueueWhileLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.db.Exec("PRAGMA busy_timeout=10")
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	q := NewQueue(l)
	var said []bool
	q.OnError(func(err error) { said = append(said, err != nil) })
	for i := range 50 {
		q.Record(Entry{Kind: fmt.Sprintf("k%d", i)})
		q.Put("task/t-1", fmt.Appendf(nil, "%d", i))
	}
	q.Flush()
	if _, err := other.db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	got, err := q.Load("task/")
	if err != nil || string(got["task/t-1"]) != "49" {
		t.Errorf("state %q, %v", got, err)
	}
	es, _ := l.Query(context.Background(), Filter{})
	if len(es) != 50 || es[0].Kind != "k0" || es[49].Kind != "k49" {
		t.Errorf("%d entries", len(es))
	}
	q.Close()
	if !slices.Equal(said, []bool{true, false}) {
		t.Errorf("said %v", said)
	}
}

func TestDamagedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	l, _ := Open(path)
	for i := range 2000 {
		l.Put(fmt.Sprint(i), make([]byte, 500))
	}
	l.Close()
	whole, _ := os.ReadFile(path)
	half := slices.Clone(whole)
	for i := 8192; i < len(half); i++ {
		half[i] = 0xa5
	}
	for name, data := range map[string][]byte{"garbage": []byte(strings.Repeat("not a database ", 1000)), "pages": half, "cut": whole[:len(whole)/2]} {
		os.WriteFile(path, data, 0o600)
		l, aside, err := OpenOrSetAside(path)
		if err != nil || aside == "" {
			t.Errorf("%s: %q, %v", name, aside, err)
			continue
		}
		if err := l.Put("k", []byte("v")); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		l.Close()
		if b, _ := os.ReadFile(aside); !bytes.Equal(b, data) {
			t.Errorf("%s: what's set aside isn't what it was", name)
		}
		os.Remove(aside)
	}
	if l, aside, err := OpenOrSetAside(path); err != nil || aside != "" {
		t.Errorf("a good one: %q, %v", aside, err)
	} else {
		l.Close()
	}
}
