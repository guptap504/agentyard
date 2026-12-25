package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/setup"
)

// What's true outside the app: agentyard's own commands, its files, the
// terminals and the processes.

func harnessLabel(id string) string {
	for _, a := range harness.All() {
		if i := a.Info(); i.Name == id {
			return i.Label
		}
	}
	return id
}

// status is `agentyard status --json`.
func (w *world) status() (control.Status, error) {
	var s control.Status
	out, err := w.ay("status", "--json")
	if err == nil {
		err = json.Unmarshal([]byte(out), &s)
	}
	return s, err
}

// card is the agent's line of `agentyard list --json`.
func (w *world) card(name string) (registry.Card, error) {
	out, err := w.ay("list", "--json")
	if err != nil {
		return registry.Card{}, err
	}
	return findCard(out, name)
}

// agents are the names of all.
func (w *world) agents() (out []string) {
	list, _ := w.ay("list", "--json")
	for d := json.NewDecoder(strings.NewReader(list)); ; {
		var c registry.Card
		if d.Decode(&c) != nil {
			return out
		}
		out = append(out, c.Name)
	}
}

func findCard(list, name string) (registry.Card, error) {
	for d := json.NewDecoder(strings.NewReader(list)); ; { // one after another
		var c registry.Card
		if err := d.Decode(&c); err == io.EOF {
			break
		} else if err != nil {
			return registry.Card{}, fmt.Errorf("%w: %s", err, list)
		}
		if c.Address == name {
			return c, nil
		}
	}
	return registry.Card{}, errNoAgent
}

var errNoAgent = errors.New("no such agent")

// becomes waits for an agent's state.
func (w *world) becomes(name string, long time.Duration, states ...string) error {
	return w.until(long, name+" "+strings.Join(states, " or "), func() (bool, string) {
		s, err := w.status()
		if err != nil {
			return false, err.Error()
		}
		l := s.Live[name]
		for _, x := range states {
			if string(l.State) == x {
				return true, ""
			}
		}
		return false, fmt.Sprintf("it's %s (%s) %s", l.State, l.StateReason, l.StartError)
	})
}

// mesh reads the mesh.yaml.
func (w *world) mesh() (*config.Mesh, error) {
	return config.LoadMesh(w.in("m", "mesh.yaml"), w.in("h"))
}

func (w *world) rex() *rex.Driver { return rexAt(w.in("m")) }

// rexAt is the Rex server of the agentyard whose home is at.
func rexAt(at string) *rex.Driver {
	o := []rex.Option{rex.WithServer(rexhome.Addr(at)), rex.WithAutostart(false)}
	if m, _ := setup.Load(at); m.Rex != nil && exists(m.Rex.Path) { // agentyard's, on a computer that had none; also when setup is to run again
		o = append(o, rex.WithBinary(m.Rex.Path))
	}
	return rex.New(o...)
}

// screen is what's in an agent's first terminal, read from Rex.
func (w *world) screen(session string) (string, error) { return screenAt(w.in("m"), session) }

func screenAt(at, session string) (string, error) {
	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	r := rexAt(at)
	id, ok, err := r.FindSession(ctx, session)
	if err != nil || !ok {
		return "", errors.Join(err, errors.New("no Rex session "+session))
	}
	wins, err := r.Layout(ctx, id)
	if err != nil || len(wins) == 0 || len(wins[0].Blocks) == 0 {
		return "", errors.Join(err, errors.New("no window in its Rex session"))
	}
	lines, _, err := r.Text(ctx, id, wins[0].Blocks[0], 200)
	return strings.Join(lines, "\n"), err
}

// raw is the folders under dir that have a fake key in a file, but for
// agentyard's own secrets, which no agent reads.
func (w *world) raw(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() && d.Name() == "secrets" {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if i, err := d.Info(); err != nil || i.Size() > 64<<20 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if k := w.hasKey(string(b)); k != "" {
			out = append(out, p+" ("+k+")")
		}
		return nil
	})
	return out
}

// hasKey names the key that text holds, "" for none.
func (w *world) hasKey(text string) string {
	for h, a := range w.about {
		if strings.Contains(text, a.Key) {
			return h + "'s login"
		}
		if strings.Contains(text, a.API) {
			return h + "'s API key"
		}
	}
	return ""
}

// front log's lines since a point in it.
func (w *world) log(from int) string {
	b, _ := os.ReadFile(w.in("p", "log"))
	return string(b[min(from, len(b)):])
}

func (w *world) logAt() int {
	i, err := os.Stat(w.in("p", "log"))
	if err != nil {
		return 0
	}
	return int(i.Size())
}

func exists(at string) bool {
	_, err := os.Stat(at)
	return err == nil
}
