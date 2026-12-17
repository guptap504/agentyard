package smolvm

import (
	"context"
	"slices"
	"testing"
)

func TestCommandLines(t *testing.T) {
	c, _ := newFake(map[string]reply{"pack create": {out: "packing\n\x1b[32m412 MB\x1b[0m\r\n", err: "warn: slow\npartial"}})
	var lines []string
	out, err := c.CommandLines(context.Background(), []string{"smolvm", "pack", "create", "-o", "x"}, func(l string) { lines = append(lines, l) })
	if err != nil || string(out) != "packing\n\x1b[32m412 MB\x1b[0m\r\n" {
		t.Fatalf("out %q, %v", out, err)
	}
	if want := []string{"packing", "412 MB", "warn: slow", "partial"}; !slices.Equal(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
}

func TestLineWriter(t *testing.T) {
	var got []string
	w := &lineWriter{fn: func(s string) { got = append(got, s) }}
	w.Write([]byte("a\nb"))
	w.Write([]byte("c\n\n  \nd"))
	w.flush()
	if want := []string{"a", "bc", "d"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
