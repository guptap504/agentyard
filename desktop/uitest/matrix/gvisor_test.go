package matrix

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// TestGVisor makes an agent of every harness in a gVisor sandbox, by clicks:
// the sandbox of a Linux machine without a hypervisor. AGENTYARD_MATRIX_DIR
// must be under /home, where Ubuntu's AppArmor lets agentyard's runsc run.
func TestGVisor(t *testing.T) {
	if goos != "linux" {
		t.Skip("gVisor runs only on Linux")
	}
	cells := []cell{{Login: "reuse"}, {Login: "api_key"}, {Login: "login"}, {Login: "api_key", NoLogin: true}}
	w := newWorld(t, append([]string{mate}, names("g", len(harness.Names()))...))
	w.open()
	if err := w.start(cell{Name: mate, Harness: harness.DefaultName(), Isolation: "none", Login: "api_key"}); err != nil {
		t.Fatal(err)
	}
	if why := w.cantIsolate("gvisor"); why != "" {
		t.Skip("this machine can't run it: ", why)
	}
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	var rows []row
	for i, h := range harness.Names() {
		c := cells[i%len(cells)]
		c.Name, c.Harness, c.Isolation, c.Peers, c.Model = names("g", i+1)[i], h, "gvisor", []string{mate}, w.about[h].Model
		if len(only) > 0 && !slices.Contains(only, h) && !slices.Contains(only, h+"/"+c.kind()) {
			continue
		}
		if why := w.cantIsolateFor(h, "gvisor"); why != "" { // it says which harness doesn't run there
			rows = append(rows, row{cell: c, Did: []did{{What: "add", Skip: true, Note: why}}})
			continue
		}
		rows = append(rows, w.try(c))
	}
	t.Log("\n" + table(rows))
}

// boxed says that a cell's agent runs in a system of its own.
func (c cell) boxed() bool { return c.Isolation == "vm" || c.Isolation == "gvisor" }

// inBox runs a sh script as root in an agent's VM or sandbox.
func (w *world) inBox(c cell, script string) (string, error) {
	if c.Isolation == "gvisor" {
		return w.inSandbox(c, script)
	}
	return w.inVM(c, script)
}

// cantIsolate is why the add form offers an isolation to nobody on this
// computer, "" if it does.
func (w *world) cantIsolate(id string) string { return w.cantIsolateFor("", id) }

func (w *world) cantIsolateFor(h, id string) string {
	defer w.clear()
	if err := w.click(cell{}.addButton()); err != nil {
		return err.Error()
	}
	if h != "" {
		if err := w.choose(want{Role: "popUpButton", Label: "Agent", In: dialog}, harnessLabel(h)); err != nil {
			return err.Error()
		}
	}
	if err := w.click(want{Role: "tab", Label: "Isolation & login", In: dialog}); err != nil {
		return err.Error()
	}
	it := want{Role: "radio", Label: isolations[id], In: "Isolation"}
	if _, err := w.find(it, 20*time.Second); err != nil {
		return err.Error()
	}
	nodes, err := w.c.Tree()
	if err != nil {
		return err.Error()
	}
	if n, ok := see(nodes, it); ok && n.Is("disabled") {
		if why := w.near(nodes, n, "Unavailable: "); why != "" {
			return why
		}
		return "it's disabled, and says: " + strings.TrimSpace(n.Description)
	}
	return ""
}

// inSandbox runs a sh script as root in an agent's gVisor sandbox.
func (w *world) inSandbox(c cell, script string) (string, error) {
	root := w.in("m", "runtime", "gvisor")
	bins, _ := filepath.Glob(filepath.Join(root, "*", "runsc"))
	boxes, _ := filepath.Glob(filepath.Join(root, "sandboxes", "*-"+c.Name+"-*"))
	if len(bins) != 1 || len(boxes) != 1 {
		return "", fmt.Errorf("%d runsc and %d sandboxes of %s in %s", len(bins), len(boxes), c.Name, root)
	}
	x := w.command(bins[0], "--root", filepath.Join(root, "state"), "--rootless", "--network=none", "exec", filepath.Base(boxes[0]), "/bin/sh", "-c", script)
	x.WaitDelay = time.Second
	stop := time.AfterFunc(time.Minute, func() { _ = x.Process.Kill() })
	defer stop.Stop()
	var out, bad strings.Builder
	x.Stdout, x.Stderr = &out, &bad
	if err := x.Run(); err != nil {
		return out.String(), fmt.Errorf("runsc exec: %w: %s", err, tail(bad.String(), 400))
	}
	return out.String(), nil
}

// sandboxRuns checks that the harness runs in gVisor's kernel, with no
// network but the relay, and not on this computer itself.
func (w *world) sandboxRuns(c cell) (string, error) {
	out, err := w.inSandbox(c, `dmesg 2>/dev/null | head -1; ls /sys/class/net 2>/dev/null; cat /proc/net/dev; for d in /proc/[0-9]*; do tr '\0' ' ' < $d/cmdline 2>/dev/null; echo; done`)
	if err != nil {
		return "", err
	}
	if !strings.Contains(out, "gVisor") {
		return "", errors.New("it isn't gVisor's kernel: " + tail(out, 300))
	}
	if strings.Contains(out, "eth0") {
		return "", errors.New("it has a network of its own: " + tail(out, 300))
	}
	if !strings.Contains(strings.ToLower(out), c.Harness) {
		return "", fmt.Errorf("no %s in its sandbox: %s", c.Harness, tail(out, 600))
	}
	return "in gVisor, no network of its own", nil
}
