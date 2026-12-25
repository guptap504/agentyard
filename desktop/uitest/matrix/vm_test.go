package matrix

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// vm is a VM as smolvm lists it.
type vm struct {
	Name   string            `json:"name"`
	State  string            `json:"state"`
	Labels map[string]string `json:"labels"`
	PID    int               `json:"pid"`
}

func (w *world) smolvm(args ...string) (string, error) {
	at := w.in("m", "runtime", "bin", exe("smolvm"))
	if !exists(at) {
		at = exe("smolvm")
	}
	c := w.command(at, args...)
	c.WaitDelay = time.Second
	stop := time.AfterFunc(time.Minute, func() { _ = c.Process.Kill() })
	defer stop.Stop()
	var out, bad strings.Builder
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Run(); err != nil {
		return out.String(), fmt.Errorf("smolvm %s: %w: %s", args[1], err, tail(bad.String(), 400))
	}
	return out.String(), nil
}

// vm is an agent's VM, with no name if it has none. The test's smolvm has
// its own data folder, so these are its own VMs alone.
func (w *world) vm(c cell) (vm, error) {
	if !w.vms {
		return vm{}, nil // none was ever asked for
	}
	out, err := w.smolvm("machine", "ls", "--json")
	if err != nil {
		return vm{}, err
	}
	var all []vm
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		return vm{}, fmt.Errorf("%w: %s", err, tail(out, 300))
	}
	for _, x := range all {
		if strings.Contains(x.Name, "-"+c.Name+"-") {
			return x, nil
		}
	}
	return vm{}, nil
}

// secretOf is the secret behind a VM's placeholder
// (SMOL_PLACEHOLDER_<BINDING>_…), read from the file its machine was created
// with (internal/daemon/e2e.go notes which), so that a wrong login or key is
// noticed here. smolvm's own swap isn't tested by this.
//
// For a binding that sets a header, whatever the VM sent is replaced.
func (w *world) secretOf(host, placeholder string) string {
	_, rest, held := strings.Cut(placeholder, "SMOL_PLACEHOLDER_")
	b, _ := os.ReadFile(w.in("m", "e2e-vm"))
	files, secret := map[string]string{}, ""
	for l := range strings.Lines(string(b)) {
		flag, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		name, of, _ := strings.Cut(v, "=")
		if flag == "--secret-file" {
			files[name] = of
			continue
		}
		up := strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				return r
			}
			return '_'
		}, strings.ToUpper(name))
		env, to, _ := strings.Cut(of, "@")
		hosts, _, sets := strings.Cut(to, ":set-header=")
		if held && strings.HasPrefix(rest, up+"_") || sets && slices.Contains(strings.Split(hosts, ","), host) {
			x, _ := os.ReadFile(files[env]) // the last one wins: the newest VM's
			secret = strings.TrimSpace(string(x))
		}
	}
	return secret[strings.LastIndex(secret, " ")+1:] // a header's file starts with "Bearer "
}

// inVM runs a sh script as root in an agent's VM.
func (w *world) inVM(c cell, script string) (string, error) {
	x, err := w.vm(c)
	if err != nil {
		return "", err
	}
	if x.Name == "" {
		return "", errors.New("it has no VM")
	}
	return w.smolvm("machine", "exec", "--name", x.Name, "--", "/bin/sh", "-c", script)
}

// vmRuns checks that the harness runs in a Linux of its own and not on this
// computer.
func (w *world) vmRuns(c cell) (string, error) {
	x, err := w.vm(c)
	if err != nil {
		return "", err
	}
	if x.State != "running" {
		return "", fmt.Errorf("its VM %q is %q", x.Name, x.State)
	}
	out, err := w.inVM(c, `uname -s; for d in /proc/[0-9]*; do tr '\0' ' ' < $d/cmdline 2>/dev/null; echo; done`)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(out, "Linux") || !strings.Contains(strings.ToLower(out), c.Harness) {
		return "", fmt.Errorf("no %s in its VM: %s", c.Harness, tail(out, 600))
	}
	ps, err := w.of(c)
	if err != nil {
		return "", err
	}
	for _, p := range ps {
		prog, _, _ := strings.Cut(p.Command, " ")
		if strings.Contains(strings.ToLower(filepath.Base(prog)), c.Harness) {
			return "", fmt.Errorf("%s runs on this computer: %s", c.Harness, w.safe(p.Command, 120))
		}
	}
	return "in the VM " + x.Name, nil
}
