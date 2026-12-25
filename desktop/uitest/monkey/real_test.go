package monkey

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/uitest/auto"
)

// The monkey against the real app and daemon, over the automation socket of
// an end-to-end build (go build -tags e2e) that runs with
// AGENTYARD_E2E_DESKTOP=fake, a home of its own, and stand-ins for whatever
// it mustn't reach: security, launchctl, ssh, claude, and the network (an
// orchestrator needs a VM, and the app fetches smolvm for it). AGENTYARD_E2E_ANSWER is
// the file it answers the app's questions with (desktop/e2e.go).
//
// What it types adds up to lines that nobody chose, so it starts only where
// the app's terminals run nothing: the clicks matrix's TestHold makes such a
// world, proves it, and says so in the file held beside the socket.
//
//	AGENTYARD_MATRIX_HOLD=agents … go test ./uitest/matrix -run Hold -v -timeout 0
//	AGENTYARD_MONKEY_APP=<its dir>/a.sock AGENTYARD_MONKEY=5m go test ./uitest/monkey -run Real -v
//
// It can't shrink what it finds, as an app and a daemon don't start over: it
// says the last steps.

var realAvoid = flag.String("avoid", `(?i)quit|stop agentyard|orchestrator|install|download|set it up|set up|update|log ?in|sign(ing)? ?in|permission|system settings|screen recording|accessibility`, "what the real app's monkey leaves alone: regular expression of labels")

// A shell and its terminal take about 50 MB on Windows, and nobody closes
// what the monkey opens.
var realShells = flag.Int("shells", 12, "how many shells the real app's monkey may open")

// onlyEcho says whether the app at the socket is in the clicks matrix's world
// where every terminal is a stand-in that shows a line again and runs nothing.
func onlyEcho(socket string) error {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(socket), "held"))
	if err != nil || strings.TrimSpace(string(b)) != "its terminals only echo" {
		return errors.New("this app's terminals may run what's typed into them, as this account: start it with the clicks matrix's TestHold and AGENTYARD_MATRIX_HOLD=agents")
	}
	return nil
}

func TestRealNeedsTheStandIn(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "a.sock")
	held := filepath.Join(filepath.Dir(socket), "held")
	if onlyEcho(socket) == nil {
		t.Error("let in with no word of it")
	}
	os.WriteFile(held, nil, 0o600) // held for somebody to look at
	if onlyEcho(socket) == nil {
		t.Error("let in where shells are real")
	}
	os.WriteFile(held, []byte("its terminals only echo\n"), 0o600)
	if err := onlyEcho(socket); err != nil {
		t.Error(err)
	}
}

func TestReal(t *testing.T) {
	socket := os.Getenv("AGENTYARD_MONKEY_APP")
	if socket == "" {
		t.Skip("no AGENTYARD_MONKEY_APP")
	}
	if err := onlyEcho(socket); err != nil {
		t.Fatal(err)
	}
	c, err := auto.Dial(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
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
		if no := auto.Refused(""); err != nil && !errors.As(err, &no) {
			fail(err)
		}
	}
	key := func(k string) error { return c.Input(map[string]any{"type": "key", "key": k}) }
	for end := time.Now().Add(long); time.Now().Before(end); {
		if err := onlyEcho(socket); err != nil {
			fail(err)
		}
		nodes, err := c.Tree()
		must(err)
		if slices.ContainsFunc(nodes, func(n auto.Node) bool { return n.Label == "Resize the inspector" }) {
			// Ctrl+Shift+C opens MyGo's, which no release has. It keeps the keyboard.
			log = append(log, "close the inspector")
			must(key("F12"))
			continue
		}
		var can []auto.Node
		for _, n := range nodes {
			b := n.Bounds
			if !n.Is("offscreen") && !n.Is("disabled") && b.Width > 0 && b.Height > 0 && len(n.Actions) > 0 && !avoid.MatchString(n.Label) && (shells < *realShells || !opens.MatchString(n.Label)) {
				can = append(can, n)
			}
		}
		step := ""
		do := func(what string, err error) { step = what; log = append(log, what); must(err) }
		at := func(n auto.Node) (x, y float64) { return n.Bounds.X + n.Bounds.Width/2, n.Bounds.Y + n.Bounds.Height/2 }
		pick := auto.Node{}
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
			do(fmt.Sprintf("fill %s %q", name, clip(text)), c.Call("act", map[string]any{"window": 0, "id": pick.ID, "action": "setValue", "text": text}, nil))
		case n < 50:
			do("press "+name, c.Call("act", map[string]any{"window": 0, "id": pick.ID, "action": pick.Actions[r.IntN(len(pick.Actions))], "text": text}, nil))
		case n < 85:
			clicks := 1 + r.IntN(8)/7
			do(fmt.Sprintf("click %s ×%d", name, clicks), c.Input(map[string]any{"type": "click", "x": x, "y": y, "clicks": clicks}))
		case n < 92:
			do("wheel "+name, c.Input(map[string]any{"type": "wheel", "x": x, "y": y, "dy": float64(r.IntN(9)-4) * 200}))
		case n < 95:
			do("drag "+name, c.Input(map[string]any{"type": "pointerDown", "x": x, "y": y}, map[string]any{"type": "pointerMove", "x": x + 40, "y": y + 9}, map[string]any{"type": "pointerUp", "x": x + float64(r.IntN(400)-200), "y": y}))
		default:
			do(fmt.Sprintf("type %q", clip(text)), c.Input(map[string]any{"type": "text", "text": text}))
		}
		if step == "" {
			continue
		}
		if r.IntN(3) == 0 { // else the next step comes while this one goes on
			_ = c.Call("idle", map[string]any{"window": 0, "timeout": 300}, nil)
		}
		if c.Slow > 5*time.Second {
			fail(fmt.Errorf("the app took %v to answer, at %s", c.Slow, step))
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
			_ = c.Call("idle", map[string]any{"window": 0, "timeout": 1500}, nil)
		}
		nodes, err = c.Tree()
		must(err)
		for _, n := range nodes {
			if strings.Contains(n.Label, "hit a bug") {
				picture(c, fmt.Sprintf("real-%d", len(log)))
				fail(errors.New(n.Label))
			}
			// The editor's box to go to a line keeps nobody: Escape closes it
			// from there and from the text, as a find bar.
			if (n.Role == "dialog" || n.Role == "alertDialog") && !n.Is("offscreen") && n.Label != "Go to line" {
				picture(c, fmt.Sprintf("real-%d", len(log)))
				fail(fmt.Errorf("Escape doesn't close %q", n.Label))
			}
		}
	}
	picture(c, "real-end")
	t.Logf("seed %d: %d steps, %d different things, the longest answer took %v", seed, len(log), len(reached), c.Slow)
}

func picture(c *auto.Client, name string) {
	if dir := os.Getenv("AGENTYARD_SHOTS"); dir != "" {
		_ = c.Picture(filepath.Join(dir, name+".png"))
	}
}
