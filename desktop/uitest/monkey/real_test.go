package monkey

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The monkey against the real app and daemon, over the automation socket of
// an end-to-end build (go build -tags e2e) that runs with
// AGENTYARD_E2E_DESKTOP=fake, a home of its own, and stand-ins for whatever
// it mustn't reach: security, launchctl, ssh, claude, and the network (an
// orchestrator needs a VM, and the app fetches smolvm for it). AGENTYARD_E2E_ANSWER is
// the file it answers the app's questions with (desktop/e2e.go).
//
//	AGENTYARD_MONKEY_APP=/path/a.sock AGENTYARD_MONKEY=5m go test ./uitest/monkey -run Real -v
//
// It can't shrink what it finds, as an app and a daemon don't start over: it
// says the last steps.

var realAvoid = flag.String("avoid", `(?i)quit|stop agentyard|orchestrator|install|download|set it up|set up|update|log ?in|sign(ing)? ?in|permission|system settings|screen recording|accessibility`, "what the real app's monkey leaves alone: regular expression of labels")

// A shell and its terminal take about 50 MB on Windows, and nobody closes
// what the monkey opens.
var realShells = flag.Int("shells", 12, "how many shells the real app's monkey may open")

type node struct {
	ID, Parent string
	Role       string
	Label      string
	Value      string
	States     []string
	Actions    []string
	Bounds     struct{ X, Y, Width, Height float64 }
}

func (n node) is(state string) bool { return slices.Contains(n.States, state) }

type client struct {
	c    net.Conn
	r    *bufio.Reader
	slow time.Duration // the longest answer
}

// call asks the app, which answers on its main thread: no answer is a hang.
func (c *client) call(method string, params, out any) error {
	b, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	start := time.Now()
	_ = c.c.SetDeadline(start.Add(30 * time.Second))
	if _, err := c.c.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("the app is gone: %w", err)
	}
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("the app is gone, or hangs, at %s after %v: %w", method, time.Since(start), err)
	}
	if method != "idle" {
		c.slow = max(c.slow, time.Since(start))
	}
	var a struct {
		Result json.RawMessage
		Error  *struct{ Code, Message string }
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return err
	}
	if a.Error != nil {
		return refused(a.Error.Code + ": " + a.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(a.Result, out)
	}
	return nil
}

// refused is an answer that says no: what was pressed went away, mostly.
type refused string

func (r refused) Error() string { return string(r) }

func (c *client) tree() ([]node, error) {
	var t struct{ Nodes []node }
	err := c.call("tree", map[string]any{"window": 0}, &t)
	return t.Nodes, err
}

func (c *client) input(evs ...map[string]any) error {
	return c.call("input", map[string]any{"window": 0, "events": evs}, nil)
}

func TestReal(t *testing.T) {
	socket := os.Getenv("AGENTYARD_MONKEY_APP")
	if socket == "" {
		t.Skip("no AGENTYARD_MONKEY_APP")
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := &client{c: conn, r: bufio.NewReaderSize(conn, 1<<20)}
	long, _ := time.ParseDuration(os.Getenv("AGENTYARD_MONKEY"))
	if long == 0 {
		long = time.Minute
	}
	seed := *baseFlag
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	r := rand.New(rand.NewPCG(seed, 9))
	avoid := regexp.MustCompile(*realAvoid)
	opens := regexp.MustCompile(`(?i)new shell`)
	shells := 0
	var log []string
	reached := map[string]int{}
	fail := func(err error) {
		t.Fatalf("seed %d, step %d: %v\nthe last steps:\n    %s", seed, len(log), err, strings.Join(log[max(0, len(log)-40):], "\n    "))
	}
	// must ends the run unless the app only said no.
	must := func(err error) {
		if no := refused(""); err != nil && !errors.As(err, &no) {
			fail(err)
		}
	}
	key := func(k string) error { return c.input(map[string]any{"type": "key", "key": k}) }
	for end := time.Now().Add(long); time.Now().Before(end); {
		nodes, err := c.tree()
		must(err)
		var can []node
		for _, n := range nodes {
			b := n.Bounds
			if !n.is("offscreen") && !n.is("disabled") && b.Width > 0 && b.Height > 0 && len(n.Actions) > 0 && !avoid.MatchString(n.Label) && (shells < *realShells || !opens.MatchString(n.Label)) {
				can = append(can, n)
			}
		}
		step := ""
		do := func(what string, err error) { step = what; log = append(log, what); must(err) }
		at := func(n node) (x, y float64) { return n.Bounds.X + n.Bounds.Width/2, n.Bounds.Y + n.Bounds.Height/2 }
		pick := node{}
		if len(can) > 0 {
			pick = can[r.IntN(len(can))]
			reached[pick.Role+" "+general(pick.Label)]++
			if opens.MatchString(pick.Label) {
				shells++
			}
		}
		x, y := at(pick)
		text := words[r.IntN(len(words))]
		if r.IntN(3) == 0 {
			text = hostile[r.IntN(len(hostile))]
		}
		if len(text) > 4000 || text == "" {
			text = "x"
		}
		name := fmt.Sprintf("%s %q", pick.Role, clip(pick.Label))
		switch n := r.IntN(100); {
		case pick.ID == "" || n < 8:
			k := []string{"Tab", "Enter", "Escape", "Up", "Down", "Space", "Shift+Tab", "PageDown", "End", "Backspace"}[r.IntN(10)]
			do("key "+k, key(k))
		case n < 14:
			k := []string{"CmdOrCtrl+K", "CmdOrCtrl+L", "CmdOrCtrl+J", "CmdOrCtrl+T", "CmdOrCtrl+F", "CmdOrCtrl+/", "CmdOrCtrl+,", "CmdOrCtrl+1", "CmdOrCtrl+2", "CmdOrCtrl+W", "CmdOrCtrl+Down", "CmdOrCtrl+Up", "CmdOrCtrl+S", "CmdOrCtrl+Z", "CmdOrCtrl+A", "CmdOrCtrl+C", "CmdOrCtrl+V"}[r.IntN(17)]
			if k == "CmdOrCtrl+T" {
				if shells >= *realShells {
					break
				}
				shells++
			}
			if runtime.GOOS != "darwin" && r.IntN(3) > 0 { // the app's own there; Ctrl alone is the terminal's and the fields'
				k = strings.Replace(k, "CmdOrCtrl", "Ctrl+Shift", 1)
			}
			do("key "+k, key(k))
		case slices.Contains(pick.Actions, "setValue") && n < 60:
			do(fmt.Sprintf("fill %s %q", name, clip(text)), c.call("act", map[string]any{"window": 0, "id": pick.ID, "action": "setValue", "text": text}, nil))
		case n < 50:
			do("press "+name, c.call("act", map[string]any{"window": 0, "id": pick.ID, "action": pick.Actions[r.IntN(len(pick.Actions))], "text": text}, nil))
		case n < 85:
			clicks := 1 + r.IntN(8)/7
			do(fmt.Sprintf("click %s ×%d", name, clicks), c.input(map[string]any{"type": "click", "x": x, "y": y, "clicks": clicks}))
		case n < 92:
			do("wheel "+name, c.input(map[string]any{"type": "wheel", "x": x, "y": y, "dy": float64(r.IntN(9)-4) * 200}))
		case n < 95:
			do("drag "+name, c.input(map[string]any{"type": "pointerDown", "x": x, "y": y}, map[string]any{"type": "pointerMove", "x": x + 40, "y": y + 9}, map[string]any{"type": "pointerUp", "x": x + float64(r.IntN(400)-200), "y": y}))
		default:
			do(fmt.Sprintf("type %q", clip(text)), c.input(map[string]any{"type": "text", "text": text}))
		}
		if step == "" {
			continue
		}
		if r.IntN(3) == 0 { // else the next step comes while this one goes on
			_ = c.call("idle", map[string]any{"window": 0, "timeout": 300}, nil)
		}
		if c.slow > 5*time.Second {
			fail(fmt.Errorf("the app took %v to answer, at %s", c.slow, step))
		}
		if len(log)%200 != 0 {
			continue
		}
		// Nothing keeps the user: a few Escapes, and no dialog is left. What
		// wasn't saved may go.
		for range 8 {
			if file := os.Getenv("AGENTYARD_E2E_ANSWER"); file != "" {
				_ = os.WriteFile(file, []byte("0"), 0o600)
				time.Sleep(60 * time.Millisecond)
			}
			must(key("Escape"))
			_ = c.call("idle", map[string]any{"window": 0, "timeout": 1500}, nil)
		}
		nodes, err = c.tree()
		must(err)
		for _, n := range nodes {
			if strings.Contains(n.Label, "hit a bug") {
				picture(c, fmt.Sprintf("real-%d", len(log)))
				fail(errors.New(n.Label))
			}
			if (n.Role == "dialog" || n.Role == "alertDialog") && !n.is("offscreen") {
				picture(c, fmt.Sprintf("real-%d", len(log)))
				fail(fmt.Errorf("Escape doesn't close %q", n.Label))
			}
		}
	}
	picture(c, "real-end")
	t.Logf("seed %d: %d steps, %d different things, the longest answer took %v", seed, len(log), len(reached), c.slow)
}

func picture(c *client, name string) {
	var p struct{ PNG string }
	if dir := os.Getenv("AGENTYARD_SHOTS"); dir != "" && c.call("capture", map[string]any{"window": 0}, &p) == nil {
		b, _ := base64.StdEncoding.DecodeString(p.PNG)
		_ = os.WriteFile(filepath.Join(dir, name+".png"), b, 0o600)
	}
}
