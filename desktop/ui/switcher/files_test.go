package switcher

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestFindFiles(t *testing.T) {
	f := NewFiles([]string{"README.md", "cmd/shop/main.go", "cmd/shop/main_test.go", "internal/domain/x.go", "main/other.go", "web/Main.tsx", "docs/été.md"})
	for _, c := range []struct {
		q    string
		want []string // the first ones
	}{
		{"", []string{"README.md"}},
		{"main", []string{"web/Main.tsx", "cmd/shop/main.go", "cmd/shop/main_test.go", "main/other.go", "internal/domain/x.go"}},
		{"main.go", []string{"cmd/shop/main.go", "cmd/shop/main_test.go"}},
		{"shop test", []string{"cmd/shop/main_test.go"}},
		{`shop\main`, []string{"cmd/shop/main.go"}},
		{"mtg", []string{"cmd/shop/main_test.go"}}, // its letters, in order
		{"ÉTÉ", []string{"docs/été.md"}},
		{"nothing like it", []string{}},
	} {
		got := f.Find(c.q, 5)
		if len(got) < len(c.want) || !slices.Equal(got[:len(c.want)], c.want) || len(c.want) == 0 && len(got) > 0 {
			t.Errorf("%q: %q, want %q", c.q, got, c.want)
		}
	}
	if got := f.Find("", 3); len(got) != 3 {
		t.Errorf("%q", got)
	}
	for q, want := range map[string]int{"main.go": 0, "main.go:12": 12, "main.go:12:3": 12, "main.go:": 0, "a:b": 0, "a:-4": 0} {
		if _, n := Line(q); n != want {
			t.Errorf("%q: line %d", q, n)
		}
	}
}

func TestFindManyFiles(t *testing.T) {
	var names []string
	for i := range 100_000 {
		names = append(names, fmt.Sprintf("pkg%d/module%d/src/file_%d.go", i%20, i%1000, i))
	}
	f := NewFiles(names)
	for _, q := range []string{"", "f", "file_99999", "mod src 77", "pfg9", "zzz"} {
		began := time.Now()
		got := f.Find(q, 100)
		took := time.Since(began)
		t.Logf("%q: %d in %v", q, len(got), took)
		if took > time.Second {
			t.Errorf("%q took %v", q, took)
		}
	}
	if got := f.Find("file_99999", 100); got[0] != "pkg19/module999/src/file_99999.go" {
		t.Errorf("%q", got[0])
	}
}
