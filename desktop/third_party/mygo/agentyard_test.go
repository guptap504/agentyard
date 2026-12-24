package mygo

import (
	"errors"
	"github.com/egoist/mygo/internal/caught"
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

// A listener that panics ends there where the app hears of panics: the next
// ones run, and a menu's item and a posted function likewise.
func TestPanicsCaught(t *testing.T) {
	var got []any
	caught.Set(func(p caught.Panic) { got = append(got, p.Value) })
	defer caught.Set(nil)
	n := 0
	var l listeners[func()]
	l.add(func() { panic("fire") }, false)
	l.add(func() { n++ }, true)
	fire(&l)
	var l1 listeners[func(int)]
	l1.add(func(int) { panic("fire1") }, false)
	l1.add(func(i int) { n += i }, false)
	fire1(&l1, 10)
	q := mainLoop{queue: []func(){func() { panic("post") }}}
	q.drain()
	it := &MenuItem{Label: "bad", Click: func(*MenuItem, *Window) { panic("menu") }}
	NewMenu([]*MenuItem{it})
	menuItemClicked(it.uid, nil)
	if n != 11 || len(got) != 4 {
		t.Errorf("n is %d, heard %v", n, got)
	}
}
