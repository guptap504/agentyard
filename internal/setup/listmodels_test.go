package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/harness"
)

// ListModels runs the harness's own lister, the user's binary on the PATH,
// and says what it said when it fails; a harness with no lister answers
// with what agentyard knows of it, without its default.
func TestListModels(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake harness is a shell script")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	o := Options{Home: t.TempDir(), User: dir, LookPath: func(name string) (string, error) {
		if name == "opencode" {
			if _, err := os.Stat(bin); err == nil {
				return bin, nil
			}
		}
		return "", errors.New("not found")
	}}
	write := func(body string) { os.WriteFile(bin, []byte("#!/bin/sh\n"+body), 0o755) }

	write(`[ "$1 $2" = "models --standalone" ] || exit 9; echo opencode-go/deepseek-v4-pro; echo opencode/big-pickle`)
	ms, err := ListModels(context.Background(), o, "opencode")
	if err != nil || len(ms) != 2 || ms[0].ID != "opencode-go/deepseek-v4-pro" {
		t.Fatalf("listed: %+v %v", ms, err)
	}

	write(`echo "Fetching available models..."; echo "Error: Please sign in to view available models." >&2; exit 1`)
	if _, err := ListModels(context.Background(), o, "opencode"); err == nil || !strings.Contains(err.Error(), "Please sign in") {
		t.Errorf("a failure says what the harness said: %v", err)
	}

	os.Remove(bin)
	if _, err := ListModels(context.Background(), o, "opencode"); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("no binary: %v", err)
	}

	def := harness.DefaultName()
	ms, err = ListModels(context.Background(), o, def)
	if a, _ := harness.Get(def); a.Info().ListModels == nil && (err != nil || len(ms) == 0 || slices.ContainsFunc(ms, func(m harness.Model) bool { return m.ID == "" })) {
		t.Errorf("%s's known models, without its default: %+v %v", def, ms, err)
	}
}

// A harness that neither lists its models nor has any agentyard knows of
// is an error that says so, not an empty list "from" it.
func TestListModelsNone(t *testing.T) {
	for _, name := range harness.Names() {
		a, _ := harness.Get(name)
		in := a.Info()
		if in.ListModels != nil {
			continue
		}
		ms, err := ListModels(context.Background(), Options{Home: t.TempDir(), User: t.TempDir()}, name)
		if known := slices.ContainsFunc(in.Models, func(m harness.Model) bool { return m.ID != "" }); known != (len(ms) > 0) || known != (err == nil) {
			t.Errorf("%s: %v %v", name, ms, err)
		}
	}
}

// A long last line is cut between characters, not inside one: the cut
// falls in the middle of a 界 here (three bytes, from byte 299).
func TestLastLineCutsWholeCharacters(t *testing.T) {
	got := lastLine("", "one\n"+strings.Repeat("x", 299)+strings.Repeat("界", 20)+"\n")
	if !utf8.ValidString(got) {
		t.Fatalf("cut inside a character: %q", got)
	}
	if want := strings.Repeat("x", 299) + "…"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := lastLine(strings.Repeat("界", 100)); got != strings.Repeat("界", 100) {
		t.Errorf("300 bytes were cut: %q", got)
	}
}
