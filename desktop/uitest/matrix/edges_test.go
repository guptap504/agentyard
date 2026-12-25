package matrix

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestEdges adds projects that need care: folders with odd names, a folder
// that has an agent, a name that's taken, a .agentyard.yaml that asks for
// more, and isolation this computer doesn't have.
func TestEdges(t *testing.T) {
	odd := `it's "my" schöne app 日本 $HOME`
	if isWindows {
		odd = `it's my schöne app 日本 $HOME` // no quotes in a file name there
	}
	w := newWorld(t, []string{mate, "odd", "spec"})
	w.open()
	h := harness.DefaultName()
	if err := w.start(cell{Name: mate, Harness: h, Isolation: "none", Login: "api_key"}); err != nil {
		t.Fatal(err)
	}
	c := cell{Name: "odd", Folder: odd, Harness: h, Isolation: "none", Login: "reuse", Peers: []string{mate}}
	rows := []row{w.try(c)}

	r := &ran{w: w, row: row{cell: cell{Name: "refusals", Harness: h, Isolation: "none"}}}
	dir, _, err := w.project(cell{Name: "free"})
	if err != nil {
		t.Fatal(err)
	}
	refused := func(folder, name string, says ...string) func() (string, error) {
		return func() (string, error) {
			defer w.clear()
			if err := w.click(want{Role: "button", Label: "Add a project…"}); err != nil {
				return "", err
			}
			if err := w.fill(want{Role: "textField", Label: "Folder", In: dialog}, folder); err != nil {
				return "", err
			}
			if name != "" {
				if err := w.fill(want{Role: "textField", Label: "Name", In: dialog}, name); err != nil {
					return "", err
				}
			}
			if err := w.until(10*time.Second, "why not", func() (bool, string) {
				s := w.texts()
				for _, x := range says {
					if !strings.Contains(s, x) {
						return false, "it doesn't say " + x
					}
				}
				return true, ""
			}); err != nil {
				return "", err
			}
			n, err := w.find(want{Role: "button", Label: "Add and start", In: dialog}, time.Second)
			if err == nil && !n.Is("disabled") {
				err = errors.New("it can be added all the same")
			}
			return strings.Join(says, "; "), err
		}
	}
	r.do("the folder has an agent", false, refused(w.in("w", mate), "", "It's "+mate+"'s folder already, and a folder has one agent."))
	r.do("the name is taken", false, refused(dir, mate, mate+" is already an agent"))
	r.do("what this computer hasn't says why", false, func() (string, error) {
		defer w.clear()
		if err := w.click(want{Role: "button", Label: "Add a project…"}); err != nil {
			return "", err
		}
		if err := w.click(want{Role: "tab", Label: "Isolation & login", In: dialog}); err != nil {
			return "", err
		}
		if _, err := w.find(want{Role: "radio", Label: "No isolation", In: "Isolation"}, 20*time.Second); err != nil {
			return "", err
		}
		nodes, err := w.c.Tree()
		if err != nil {
			return "", err
		}
		var said []string
		for id, label := range isolations {
			n, ok := see(nodes, want{Role: "radio", Label: label, In: "Isolation"})
			if !ok {
				return "", errors.New("the form has no " + label)
			}
			if n.Is("disabled") {
				why := w.near(nodes, n, "Unavailable: ")
				if why == "" {
					return "", errors.New(id + " can't be chosen and nothing says why")
				}
				said = append(said, label+": "+why)
			}
		}
		return strings.Join(said, "; "), nil
	})
	rows = append(rows, r.row, w.repoSpec(h))
	t.Log("\n" + table(rows))
}

// repoSpec is a project whose own .agentyard.yaml asks for more: added
// without it, then changed, then allowed at a restart.
func (w *world) repoSpec(h string) row {
	c := cell{Name: "spec", Harness: h, Isolation: "none", Login: "reuse"}
	r := &ran{w: w, row: row{cell: c}}
	w.logins(h)
	dir, _, err := w.project(c)
	if err != nil {
		w.t.Fatal(err)
	}
	ask := func(name string) { // a window that runs something: it matters without a sandbox too
		if err := os.WriteFile(filepath.Join(dir, ".agentyard.yaml"), []byte("windows: { "+name+": [echo, hello] }\n"), 0o644); err != nil {
			w.t.Fatal(err)
		}
	}
	held := func(host string) error {
		return w.until(30*time.Second, "its request held", func() (bool, string) {
			card, err := w.card(c.Name)
			if err != nil {
				return false, err.Error()
			}
			s := strings.Join(card.Held, ", ")
			return strings.Contains(s, host) || host == "" && s == "", "held: " + s
		})
	}
	r.do("a broken project file is said", false, func() (string, error) {
		defer w.clear()
		if err := os.WriteFile(filepath.Join(dir, ".agentyard.yaml"), []byte("nonsense: [1]\n"), 0o644); err != nil {
			return "", err
		}
		if err := w.form(c, dir); err != nil {
			return "", err
		}
		if err := w.click(want{Role: "button", Label: "Add and start", In: dialog}); err != nil {
			return "", err
		}
		return "", w.until(20*time.Second, "what's wrong with it", func() (bool, string) {
			s := w.texts()
			return strings.Contains(s, "won't start until") && strings.Contains(s, "nonsense"), "the review doesn't say"
		})
	})
	ask("first-window")
	r.do("add without what it asks", true, func() (string, error) {
		if err := w.form(c, dir); err != nil {
			return "", err
		}
		if err := w.click(want{Role: "button", Label: "Add and start", In: dialog}); err != nil {
			return "", err
		}
		if err := w.until(20*time.Second, "what it asks for", func() (bool, string) {
			return strings.Contains(w.texts(), "first-window"), "the review doesn't show it"
		}); err != nil {
			return "", err
		}
		if err := w.click(want{Role: "button", Label: "Add without what it asks for", In: dialog}); err != nil {
			return "", err
		}
		if _, err := w.ready(c, 2*time.Minute); err != nil {
			return "", err
		}
		return "", held("first-window")
	})
	r.do("a change is asked about at a restart", false, func() (string, error) {
		ask("second-window")
		if err := w.palette(c.Name, "Restart "+c.Name); err != nil {
			return "", err
		}
		const asks = "What the project asks for"
		if _, err := w.find(want{Role: "dialog", Label: asks}, 20*time.Second); err != nil {
			return "", err
		}
		if !strings.Contains(w.texts(), "second-window") {
			return "", errors.New("it doesn't show what changed")
		}
		if err := w.click(want{Role: "button", Label: "Allow and restart", In: asks}); err != nil {
			return "", err
		}
		if _, err := w.ready(c, 2*time.Minute); err != nil {
			return "", err
		}
		return "", held("")
	})
	r.bad = !w.inList(c.Name)
	r.do("remove", false, func() (string, error) { return "", w.remove(c, dir) })
	return r.row
}
