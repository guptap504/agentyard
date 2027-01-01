package matrix

import (
	"encoding/json"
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

// images are where a sandbox's image comes from: the daemon pulls it itself,
// through the test's proxy (smolvm, for a VM's, goes past it).
var images = []string{"index.docker.io", "registry-1.docker.io", "auth.docker.io", "production.cloudflare.docker.com", "production.cloudfront.docker.com", "docker-images-prod.6aa30f8b08e16409b46e0173d6de2f56.r2.cloudflarestorage.com"}

func openImages(t *testing.T) {
	was := downloads
	downloads = append(slices.Clone(was), images...)
	t.Cleanup(func() { downloads = was })
}

// TestGVisor makes an agent of every harness in a gVisor sandbox, by clicks:
// the sandbox of a Linux machine without a hypervisor. AGENTYARD_MATRIX_DIR
// must be under /home, where Ubuntu's AppArmor lets agentyard's runsc run.
func TestGVisor(t *testing.T) {
	if goos != "linux" {
		t.Skip("gVisor runs only on Linux")
	}
	cells := []cell{{Login: "reuse"}, {Login: "api_key"}, {Login: "login"}, {Login: "api_key", NoLogin: true}}
	openImages(t)
	w := newWorld(t, append([]string{mate}, names("g", len(harness.Names()))...))
	w.open()
	if err := w.start(cell{Name: mate, Harness: usual, Isolation: "none", Login: "api_key", Model: w.about[usual].Model}); err != nil {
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
func (c cell) boxed() bool { return c.Isolation != "" && c.Isolation != "none" }

// inBox runs a sh script as root in an agent's VM or sandbox.
func (w *world) inBox(c cell, script string) (string, error) {
	if c.Isolation == "gvisor" {
		return w.inSandbox(c, script)
	}
	if c.Isolation == "devcontainer" {
		return w.inContainer(c, script)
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

// TestGVisorSettings moves one agent by clicks from no isolation into a gVisor
// sandbox with a port of its own, and out again (and into a microVM, with
// AGENTYARD_MATRIX_VM=1): what it ran in before must not run on.
func TestGVisorSettings(t *testing.T) {
	if goos != "linux" {
		t.Skip("gVisor runs only on Linux")
	}
	openImages(t)
	w := newWorld(t, []string{"s1"})
	w.vms = os.Getenv("AGENTYARD_MATRIX_VM") != ""
	w.open()
	own := usual
	c := cell{Name: "s1", Harness: own, Isolation: "none", Login: "api_key", Model: w.about[own].Model}
	if err := w.start(c); err != nil {
		w.picture(c.Name)
		t.Fatal(err)
	}
	if why := w.cantIsolate("gvisor"); why != "" {
		t.Skip("this machine can't run it: ", why)
	}
	dir := w.in("w", c.Name)
	r := &ran{w: w, row: row{cell: c}}
	r.row.Name = "moves"
	move := func(to string, more func(in string) error) error {
		next := c
		next.Isolation, next.Memory = to, ""
		if to == "vm" {
			next.Memory = "2048"
		}
		if err := w.changes(next, func(in string) error {
			if err := w.isolationAndLogin(next, in); err != nil {
				return err
			}
			if more != nil {
				if err := more(in); err != nil {
					return err
				}
			}
			if next.Memory == "" {
				return nil
			}
			if err := w.click(want{Role: "tab", Label: "Advanced", In: in}); err != nil {
				return err
			}
			return w.fill(want{Role: "comboBox", Label: "Memory", In: in}, next.Memory)
		}); err != nil {
			return err
		}
		c = next
		long := 5 * time.Minute
		if c.boxed() {
			long = 25 * time.Minute
			w.pass.Store(true)
			defer w.pass.Store(false)
		}
		return w.again(c, dir, long)
	}
	gone := func() error {
		if x, err := w.sandbox(c.Name); err != nil || x.Status == "running" {
			return fmt.Errorf("the gVisor sandbox it had is %q %v", x, err)
		}
		return nil
	}
	r.do("into gVisor, with a port", true, func() (string, error) {
		if err := move("gvisor", func(in string) error {
			if err := w.click(want{Role: "tab", Label: "Access", In: in}); err != nil {
				return err
			}
			if err := w.click(want{Role: "textField", Label: "Ports", In: in}); err != nil {
				return err
			}
			if err := w.c.Input(map[string]any{"type": "text", "text": "18080:8080"}); err != nil {
				return err
			}
			return w.c.Key("Enter")
		}); err != nil {
			return "", err
		}
		return "port 18080 answers from the sandbox", w.port(c, 18080, 8080, true)
	})
	r.do("out of it", false, func() (string, error) {
		if err := errors.Join(move("none", nil), gone()); err != nil {
			return "", err
		}
		return "", w.port(c, 18080, 8080, false)
	})
	if w.vms {
		r.do("into it again", true, func() (string, error) { return "", move("gvisor", nil) })
		r.do("into a VM", false, func() (string, error) { return "", errors.Join(move("vm", nil), gone()) })
		r.do("back into gVisor", false, func() (string, error) {
			if err := move("gvisor", nil); err != nil {
				return "", err
			}
			if x, err := w.vm(c); err != nil || x.State == "running" {
				return "", fmt.Errorf("the VM it had, %s, is %s %v", x.Name, x.State, err)
			}
			return "", nil
		})
	}
	t.Log("\n" + table([]row{r.row}))
}

// runsc runs gVisor's runsc on the test's own sandboxes.
func (w *world) runsc(args ...string) (string, error) {
	bins, _ := filepath.Glob(w.in("m", "runtime", "gvisor", "*", "runsc"))
	if len(bins) != 1 {
		return "", fmt.Errorf("%d runsc", len(bins))
	}
	x := w.command(bins[0], append([]string{"--root", w.in("m", "runtime", "gvisor", "state"), "--rootless", "--network=none"}, args...)...)
	x.WaitDelay = time.Second
	stop := time.AfterFunc(time.Minute, func() { _ = x.Process.Kill() })
	defer stop.Stop()
	var out, bad strings.Builder
	x.Stdout, x.Stderr = &out, &bad
	if err := x.Run(); err != nil {
		return out.String(), fmt.Errorf("runsc %s: %w: %s", args[0], err, tail(bad.String(), 400))
	}
	return out.String(), nil
}

type sandbox struct{ ID, Status string }

// sandbox is an agent's gVisor sandbox as runsc lists it, none if it has none.
func (w *world) sandbox(name string) (sandbox, error) {
	out, err := w.runsc("list", "--format=json")
	if err != nil {
		return sandbox{}, err
	}
	var all []sandbox
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		return sandbox{}, fmt.Errorf("%w: %s", err, tail(out, 300))
	}
	for _, x := range all {
		if strings.Contains(x.ID, "-"+name+"-") {
			return x, nil
		}
	}
	return sandbox{}, nil
}

// inSandbox runs a sh script as root in an agent's gVisor sandbox.
func (w *world) inSandbox(c cell, script string) (string, error) {
	x, err := w.sandbox(c.Name)
	if err != nil {
		return "", err
	}
	if x.Status != "running" {
		return "", fmt.Errorf("its sandbox %q is %q", x.ID, x.Status)
	}
	return w.runsc("exec", x.ID, "/bin/sh", "-c", script)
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
