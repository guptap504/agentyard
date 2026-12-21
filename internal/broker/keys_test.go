package broker

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
)

// writeRec records what's written into a tab.
type writeRec struct {
	driver.Rex
	got []string
}

func (w *writeRec) Write(_ context.Context, _, data string) error {
	w.got = append(w.got, data)
	return nil
}

// TestTypeIntoNeverSendsHazardousKeys: no write into an agent's own tab
// carries a key its adapter says never to send it (Ctrl-C quits an idle
// Codex or OpenCode at the first press), while an envelope goes as is.
func TestTypeIntoNeverSendsHazardousKeys(t *testing.T) {
	if len(hn.All()) < 2 {
		t.Fatal("no adapters registered")
	}
	for _, a := range hn.All() {
		name := a.Info().Name
		s := &spec.Spec{Harness: name}
		never := a.Context().NeverKeys
		if len(never) == 0 {
			t.Errorf("%s declares no NeverKeys (Ctrl-C ends every harness's session, at once or on a second press)", name)
		}
		for _, k := range never {
			w := &writeRec{}
			if err := typeInto(context.Background(), w, "b1", s, "x"+k+"y"); err == nil || len(w.got) != 0 {
				t.Errorf("%s: %q was typed (err %v)", name, k, err)
			}
		}
		w := &writeRec{}
		env := paste(clean("[a2a cancel · from lead · task t-3] stop\x03 now"))
		if err := typeInto(context.Background(), w, "b1", s, env); err != nil || len(w.got) != 1 {
			t.Errorf("%s: a cleaned envelope wasn't typed: %v", name, err)
		}
		if a.Context().Interrupt == "" {
			t.Errorf("%s declares no Interrupt", name)
		}
	}
}

// TestOnlyTypeIntoWrites: the broker writes into a tab only through
// typeInto, so every key it sends is checked.
func TestOnlyTypeIntoWrites(t *testing.T) {
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	write := regexp.MustCompile(`\.Write\((b\.)?ctx`)
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if write.MatchString(line) && !strings.Contains(line, "return rex.Write(ctx, block, data)") {
				t.Errorf("%s:%d writes into a tab without typeInto: %s", n, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// A cancel of a working task says which key stops the turn now, in the
// target's harness's terms; agentyard never sends it.
func TestCancelSaysTheInterruptKey(t *testing.T) {
	for _, c := range []struct{ seq, want string }{{"\x1b", "Esc"}, {"\x1b\x1b", "Esc twice"}, {"", ""}} {
		if got := (hn.Context{Interrupt: c.seq}).InterruptName(); got != c.want {
			t.Errorf("%q: %q", c.seq, got)
		}
	}
}
