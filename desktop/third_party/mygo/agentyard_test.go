package mygo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A version that fails before App.Run is judged by JudgeStart, once.
func TestJudgeStart(t *testing.T) {
	defer func(f func()) { updatedStart = f }(updatedStart)
	n := 0
	updatedStart = func() { n++ }
	Updater.JudgeStart()
	Updater.JudgeStart()
	if n != 1 || updatedStart != nil {
		t.Errorf("judged %d times", n)
	}
}

// A program that still runs in the previous version, whose file Windows
// won't delete, is moved to where a later launch deletes it.
func TestClearPrevious(t *testing.T) {
	target := t.TempDir()
	prev := filepath.Join(target, ".mygo-previous")
	if err := os.MkdirAll(prev, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := clearPrevious(filepath.Join(target, "none"), target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prev, "helper.exe"), []byte("runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	defer func(f func(string) error) { removePrevious = f }(removePrevious)
	removePrevious = func(string) error { return errors.New("in use") }
	if err := clearPrevious(prev, target); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(target)
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), ".helper.exe.old-") || !isUpdateLeftover(entries[0].Name(), os.Getpid()) {
		t.Errorf("left: %v", entries)
	}
}
