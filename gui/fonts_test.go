package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPickNerdFont(t *testing.T) {
	user, sys := t.TempDir(), t.TempDir()
	touch := func(dir, name string) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got := pickNerdFont([]string{user, sys}); got != "" {
		t.Fatalf("no fonts: got %q", got)
	}
	touch(user, "Menlo-Regular.ttf")
	touch(user, "SauceCodeProNerdFont-Bold.ttf")
	if got := pickNerdFont([]string{user, sys}); got != "" {
		t.Fatalf("only a bold patched face: got %q", got)
	}
	patched := touch(user, "SauceCodeProNerdFont-Regular.ttf")
	if got := pickNerdFont([]string{user, sys}); got != patched {
		t.Fatalf("got %q, want the patched regular face", got)
	}
	mono := touch(sys, "nested/JetBrainsMonoNerdFontMono-Regular.otf")
	if got := pickNerdFont([]string{user, sys}); got != mono {
		t.Fatalf("got %q, want the Mono face", got)
	}
	symbols := touch(sys, "SymbolsNerdFontMono-Regular.ttf")
	if got := pickNerdFont([]string{user, sys}); got != symbols {
		t.Fatalf("got %q, want the symbols-only font", got)
	}
}
