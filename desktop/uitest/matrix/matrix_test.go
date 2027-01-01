package matrix

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestNoIsolation makes an agent of every harness with every login mode, by
// clicks, with no sandbox. AGENTYARD_MATRIX_ONLY picks cells: "claude",
// "claude/reuse" (reuse, api_key, login, none).
func TestNoIsolation(t *testing.T) {
	var cells []cell
	for _, h := range harness.Names() {
		for _, c := range []cell{{Login: "reuse"}, {Login: "api_key"}, {Login: "login"}, {Login: "api_key", NoLogin: true}} {
			c.Name, c.Harness, c.Isolation, c.Peers = fmt.Sprintf("c%02d", len(cells)+1), h, "none", []string{mate}
			cells = append(cells, c)
		}
	}
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	names := []string{mate}
	for _, c := range cells {
		names = append(names, c.Name)
	}
	w := newWorld(t, names)
	w.open()
	// Its own key: the logins on this computer come and go.
	first := cell{Name: mate, Harness: usual, Isolation: "none", Login: "api_key", Model: w.about[usual].Model}
	if err := w.start(first); err != nil {
		w.picture("mate")
		t.Fatal(err)
	}
	var rows []row
	for _, c := range cells {
		if len(only) > 0 && !slices.Contains(only, c.Harness) && !slices.Contains(only, c.Harness+"/"+c.kind()) {
			continue
		}
		a := w.about[c.Harness]
		if c.Login == "reuse" && a.ReuseNotOn != "" && a.ReuseNotOn == goos {
			rows = append(rows, row{cell: c, Did: []did{{What: "add", Skip: true, Note: a.Why}}})
			continue
		}
		if slices.ContainsFunc(a.Asks, func(q ask) bool { return q.Person }) {
			rows = append(rows, row{cell: c, Did: []did{{What: "add", Skip: true, Note: "with no sandbox it asks a person whether the folder is trusted"}}})
			continue
		}
		c.Model = a.Model
		rows = append(rows, w.try(c))
	}
	t.Log("\n" + table(rows))
}

// TestMicroVM is every harness once and every login mode once in a microVM,
// one VM at a time. The first start of each builds its template: about 1 GB
// under the test's folder, deleted after it. A VM's memory is
// $AGENTYARD_MATRIX_VM_MEMORY MiB (2048). AGENTYARD_MATRIX_ONLY="codex/reuse"
// has a harness log in another way than by its turn.
func TestMicroVM(t *testing.T) {
	cells := []cell{{Login: "reuse"}, {Login: "api_key"}, {Login: "login"}, {Login: "api_key", NoLogin: true}}
	w := newWorld(t, append([]string{mate}, names("v", len(harness.Names()))...))
	w.vms = true
	w.open()
	if err := w.start(cell{Name: mate, Harness: usual, Isolation: "none", Login: "api_key", Model: w.about[usual].Model}); err != nil {
		t.Fatal(err)
	}
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	var rows []row
	for i, h := range harness.Names() {
		c := cells[i%len(cells)]
		if n := slices.IndexFunc(cells, func(c cell) bool { return slices.Contains(only, h+"/"+c.kind()) }); n >= 0 {
			c = cells[n]
		}
		c.Name, c.Harness, c.Isolation, c.Memory, c.Peers, c.Model = names("v", i+1)[i], h, "vm", cmp.Or(os.Getenv("AGENTYARD_MATRIX_VM_MEMORY"), "2048"), []string{mate}, w.about[h].Model
		if len(only) > 0 && !slices.Contains(only, h) && !slices.Contains(only, h+"/"+c.kind()) {
			continue
		}
		rows = append(rows, w.try(c))
	}
	t.Log("\n" + table(rows))
}

func names(letter string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("%s%02d", letter, i+1))
	}
	return out
}

func (r row) first() string {
	if len(r.Did) == 0 {
		return ""
	}
	return r.Did[0].What
}

func (c cell) kind() string {
	if c.NoLogin {
		return "none"
	}
	return c.Login
}

// start adds an agent by clicks and waits until it's ready.
func (w *world) start(c cell) error {
	w.logins(c.Harness)
	dir, _, err := w.project(c)
	if err != nil {
		return err
	}
	w.pass.Store(true)
	defer w.pass.Store(false)
	if err := w.form(c, dir); err != nil {
		return err
	}
	if err := w.add(c); err != nil {
		return err
	}
	_, err = w.ready(c, 5*minute)
	return err
}

// table is what passed, a line for each configuration.
func table(rows []row) string {
	// Rows of quite other steps get a table of their own.
	if i := slices.IndexFunc(rows, func(r row) bool { return len(r.Did) > 0 && r.Did[0].What != rows[0].first() }); i > 0 {
		return table(rows[:i]) + "\n" + table(rows[i:])
	}
	var heads []string
	for _, r := range rows {
		for _, d := range r.Did {
			if !slices.Contains(heads, d.What) {
				heads = append(heads, d.What)
			}
		}
	}
	var b, notes strings.Builder
	fmt.Fprintf(&b, "| configuration | %s |\n|---|%s\n", strings.Join(heads, " | "), strings.Repeat("---|", len(heads)))
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s |", r.title())
		for _, h := range heads {
			word := "not reached"
			for _, d := range r.Did {
				if d.What != h {
					continue
				}
				switch {
				case d.Skip:
					word = "skipped"
					fmt.Fprintf(&notes, "%s: %s: skipped: %s\n", r.title(), h, d.Note)
				case d.Err != nil:
					word = "FAILED"
					fmt.Fprintf(&notes, "%s: %s: %s\n", r.title(), h, tail(d.Err.Error(), 400))
				default:
					word = "ok"
				}
			}
			fmt.Fprintf(&b, " %s |", word)
		}
		b.WriteString("\n")
	}
	return b.String() + notes.String()
}
