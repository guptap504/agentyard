package matrix

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
)

// TestDevContainer makes an agent of every harness in a dev container, by
// clicks. AGENTYARD_MATRIX_DOCKER is the engine's address, such as
// unix:///var/run/docker.sock: no test reaches one without it. What's made
// there has the test's home as its label, and is removed by that alone.
func TestDevContainer(t *testing.T) {
	at := os.Getenv("AGENTYARD_MATRIX_DOCKER")
	if at == "" {
		t.Skip("AGENTYARD_MATRIX_DOCKER isn't set")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("no docker here")
	}
	cells := []cell{{Login: "reuse"}, {Login: "api_key"}, {Login: "login"}, {Login: "api_key", NoLogin: true}}
	openImages(t)
	w := newWorld(t, append([]string{mate}, names("d", len(harness.Names()))...))
	w.boxes = at
	if err := os.Symlink(docker, w.in("b", "docker")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.noneOfOurs) // before the world ends, which needs no engine
	w.open()
	if err := w.start(cell{Name: mate, Harness: usual, Isolation: "none", Login: "api_key", Model: w.about[usual].Model}); err != nil {
		t.Fatal(err)
	}
	if why := w.cantIsolate("devcontainer"); why != "" {
		w.picture("devcontainer")
		t.Fatal("this machine can't run it: ", why)
	}
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	var rows []row
	for i, h := range harness.Names() {
		c := cells[i%len(cells)]
		c.Name, c.Harness, c.Isolation, c.Peers, c.Model = names("d", i+1)[i], h, "devcontainer", []string{mate}, w.about[h].Model
		if len(only) > 0 && !slices.Contains(only, h) && !slices.Contains(only, h+"/"+c.kind()) {
			continue
		}
		if why := w.cantIsolateFor(h, "devcontainer"); why != "" {
			rows = append(rows, row{cell: c, Did: []did{{What: "add", Skip: true, Note: why}}})
			continue
		}
		rows = append(rows, w.try(c))
	}
	t.Log("\n" + table(rows))
}

// docker runs the engine's command.
func (w *world) docker(args ...string) (string, error) {
	x := w.command("docker", args...)
	x.Path = w.in("b", "docker")
	if len(x.Args) > len(args)+1 { // behind a fence
		x.Path = x.Args[0]
	}
	x.WaitDelay = time.Second
	stop := time.AfterFunc(2*time.Minute, func() { _ = x.Process.Kill() })
	defer stop.Stop()
	var out, bad strings.Builder
	x.Stdout, x.Stderr = &out, &bad
	if err := x.Run(); err != nil {
		return out.String(), fmt.Errorf("docker %s: %w: %s", args[0], err, tail(bad.String(), 400))
	}
	return out.String(), nil
}

// ours picks what this test's agentyard made, and nothing else of the
// engine's.
func (w *world) ours() string { return "label=" + spec.LabelHome + "=" + spec.HomeID(w.in("m")) }

// container is an agent's, none if it has none.
func (w *world) container(name string) (sandbox, error) {
	out, err := w.docker("ps", "-a", "--filter", w.ours(), "--filter", "label="+spec.LabelAgent+"="+name, "--format", "{{.ID}} {{.State}}")
	if err != nil {
		return sandbox{}, err
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return sandbox{}, nil
	}
	if len(f) != 2 {
		return sandbox{}, errors.New("more than one: " + out)
	}
	return sandbox{ID: f[0], Status: f[1]}, nil
}

// inContainer runs a sh script as root in an agent's container.
func (w *world) inContainer(c cell, script string) (string, error) {
	x, err := w.container(c.Name)
	if err != nil {
		return "", err
	}
	if x.Status != "running" {
		return "", fmt.Errorf("its container %q is %q", x.ID, x.Status)
	}
	return w.docker("exec", "-u", "root", x.ID, "/bin/sh", "-c", script)
}

// containerRuns checks that the harness runs in its container, with no
// network but the relay.
func (w *world) containerRuns(c cell) (string, error) {
	out, err := w.inContainer(c, `uname -s; cat /proc/net/dev; for d in /proc/[0-9]*; do tr '\0' ' ' < $d/cmdline 2>/dev/null; echo; done`)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(out, "Linux") || !strings.Contains(strings.ToLower(out), c.Harness) {
		return "", fmt.Errorf("no %s in its container: %s", c.Harness, tail(out, 600))
	}
	if strings.Contains(out, "eth0") {
		return "", errors.New("it has a network of its own: " + tail(out, 300))
	}
	return "in its container, no network of its own", nil
}

// noneOfOurs removes the containers and images this test's agentyard made.
func (w *world) noneOfOurs() {
	for _, k := range []struct{ list, rm []string }{
		{[]string{"ps", "-aq", "--filter", w.ours()}, []string{"rm", "-f"}},
		{[]string{"images", "-q", "--filter", w.ours()}, []string{"rmi", "-f"}},
	} {
		out, err := w.docker(k.list...)
		if ids := strings.Fields(out); err == nil && len(ids) > 0 {
			slices.Sort(ids)
			_, err = w.docker(append(k.rm, slices.Compact(ids)...)...)
		}
		if err != nil {
			w.t.Error(err)
		}
	}
}
