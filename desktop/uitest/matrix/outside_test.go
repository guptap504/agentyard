package matrix

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// state is the folder agentyard keeps for an agent; its harness's processes
// have it in their environment.
func (w *world) state(c cell) string { return w.in("m", "state", c.Name) }

// of is an agent's own processes on this computer: the ones agentyard
// started for it and theirs.
func (w *world) of(c cell) ([]proc, error) {
	all, err := procs()
	if err != nil {
		return nil, err
	}
	mine := map[int]bool{}
	st := w.state(c)
	for _, p := range all {
		for _, end := range []string{" ", string(os.PathSeparator), "\""} {
			if strings.Contains(p.Env+" ", st+end) {
				mine[p.PID] = true
			}
		}
	}
	for grew := true; grew; {
		grew = false
		for _, p := range all {
			if mine[p.Parent] && !mine[p.PID] {
				mine[p.PID], grew = true, true
			}
		}
	}
	var out []proc
	for _, p := range all {
		if mine[p.PID] {
			out = append(out, p)
		}
	}
	return out, nil
}

func (w *world) pids(c cell, dir string) ([]int, error) {
	if c.Host != "" {
		ls, err := w.far.of(c.Name)
		var out []int
		for _, l := range ls {
			n, _, _ := strings.Cut(l, " ")
			i, _ := strconv.Atoi(n)
			out = append(out, i)
		}
		return out, err
	}
	ps, err := w.of(c)
	var out []int
	for _, p := range ps {
		out = append(out, p.PID)
	}
	return out, err
}

func (w *world) noProcess(c cell, dir string) error {
	return w.until(20*time.Second, "no process of "+c.Name+" left", func() (bool, string) {
		if c.Host != "" {
			ls, err := w.far.of(c.Name)
			return err == nil && len(ls) == 0, fmt.Sprint(ls, err)
		}
		ps, err := w.of(c)
		if err != nil {
			return false, err.Error()
		}
		var s []string
		for _, p := range ps {
			s = append(s, fmt.Sprintf("%d %s", p.PID, w.safe(p.Command, 120)))
		}
		return len(ps) == 0, strings.Join(s, "; ")
	})
}

// safe is the start of a command line, with no key in it.
func (w *world) safe(s string, n int) string {
	if w.hasKey(s[:min(n, len(s))]) != "" {
		return "(a command line with a key)"
	}
	return s[:min(n, len(s))]
}

// inMesh compares the agent's entry in mesh.yaml with what was chosen.
func (w *world) inMesh(c cell, dir string) error {
	if c.Host != "" { // its entry is on its machine
		b, err := w.far.run("cat ~/.agentyard/mesh.yaml", "")
		if err != nil {
			return err
		}
		for _, x := range []string{"\n  " + c.Name + ":", "path: ", "harness: " + c.Harness, "isolation: " + c.Isolation} {
			if !strings.Contains(b, x) {
				return fmt.Errorf("mesh.yaml there has no %q:\n%s", x, b)
			}
		}
		if w.hasKey(b) != "" {
			return errors.New("mesh.yaml there has a key in it")
		}
		return nil
	}
	m, err := w.mesh()
	if err != nil {
		return err
	}
	for _, p := range m.Projects {
		if p.Name != c.Name || p.Host != c.Host {
			continue
		}
		var errs []error
		same := func(what, got, want string) {
			if got != want {
				errs = append(errs, fmt.Errorf("%s is %q, not %q", what, got, want))
			}
		}
		same("path", filepath.Clean(p.Path), filepath.Clean(dir))
		b, _ := os.ReadFile(w.in("m", "mesh.yaml"))
		text := string(b)
		_, entry, _ := strings.Cut(text, "\n  "+c.Name+":")
		for i, l := range strings.Split(entry, "\n") { // up to the next entry
			if i > 0 && l != "" && !strings.HasPrefix(l, "    ") {
				entry = strings.Join(strings.Split(entry, "\n")[:i], "\n")
				break
			}
		}
		has := func(key, v string) {
			if v != "" && !strings.Contains(entry, key+": "+v) && !strings.Contains(entry, key+`: "`+v+`"`) {
				errs = append(errs, fmt.Errorf("no %s: %s in its entry:\n%s", key, v, entry))
			}
		}
		has("harness", c.Harness)
		has("isolation", c.Isolation)
		has("model", c.Model)
		if c.Login == "api_key" && !strings.Contains(entry, "file:"+w.keyFile(c)) {
			errs = append(errs, fmt.Errorf("its entry doesn't say where the API key is:\n%s", entry))
		}
		if c.Login == "login" && !strings.Contains(entry, "login") {
			errs = append(errs, fmt.Errorf("its entry doesn't say it logs in by itself:\n%s", entry))
		}
		if k := w.hasKey(text); k != "" {
			errs = append(errs, errors.New("mesh.yaml has "+k+" in it"))
		}
		return errors.Join(errs...)
	}
	return errors.New("mesh.yaml has no " + c.addr())
}

// isolated checks what runs for the agent against what was chosen.
func (w *world) isolated(c cell, dir string) (string, error) {
	card, err := w.card(c.addr())
	if err != nil {
		return "", err
	}
	if c.Harness != "" && card.Harness != c.Harness {
		return "", fmt.Errorf("agentyard says its harness is %s, not %s", card.Harness, c.Harness)
	}
	if c.Host != "" {
		ls, err := w.far.of(c.Name)
		if err != nil || c.Isolation != "none" {
			return "", errors.Join(err, errNotYet)
		}
		for _, l := range ls {
			if f := strings.Fields(strings.ReplaceAll(l, "WITH A KEY ", "")); len(f) > 1 && strings.Contains(strings.ToLower(f[1]), c.Harness) {
				return fmt.Sprintf("%d processes, %s on the machine", len(ls), filepath.Base(f[1])), nil
			}
		}
		return "", fmt.Errorf("no process of %s's there: %s", c.Harness, strings.Join(ls, "; "))
	}
	ps, err := w.of(c)
	if err != nil {
		return "", err
	}
	if c.Isolation == "none" {
		for _, p := range ps {
			prog, _, _ := strings.Cut(p.Command, " ")
			if strings.Contains(strings.ToLower(prog), c.Harness) {
				return fmt.Sprintf("%d processes, %s on this computer", len(ps), filepath.Base(prog)), nil
			}
		}
		var s []string
		for _, p := range ps {
			s = append(s, w.safe(p.Command, 100))
		}
		return "", fmt.Errorf("no process of %s's: %s", c.Harness, strings.Join(s, "; "))
	}
	return "", errNotYet
}

var errNotYet = errors.New("checking a sandbox isn't written yet")

// noKey looks for a raw key in what the agent's processes were given and in
// what agentyard keeps for it. One that reuses a login with no sandbox may
// read the account's own login file itself, which is outside both.
func (w *world) noKey(c cell) (string, error) {
	if c.Host != "" {
		ls, err := w.far.of(c.Name)
		files, ferr := w.far.raw()
		if err := errors.Join(err, ferr); err != nil {
			return "", err
		}
		for _, l := range ls {
			if strings.Contains(l, "WITH A KEY") {
				files = append(files, "process "+l)
			}
		}
		if len(files) > 0 {
			return "", errors.New("a key there in " + strings.Join(files, "; "))
		}
		return fmt.Sprintf("%d processes, its files there", len(ls)), nil
	}
	ps, err := w.of(c)
	if err != nil {
		return "", err
	}
	var bad []string
	for _, p := range ps {
		if k := w.hasKey(p.Env); k != "" {
			bad = append(bad, fmt.Sprintf("process %d was started with %s", p.PID, k))
		}
	}
	bad = append(bad, w.raw(w.in("m", "state"))...)
	if len(bad) > 0 {
		return "", errors.New(strings.Join(bad, "; "))
	}
	return fmt.Sprintf("%d processes, its state folder", len(ps)), nil
}

// leftovers is what's still there of an agent that was removed, but for the
// state agentyard says it keeps.
func (w *world) leftovers(c cell) error {
	if c.Host != "" {
		out, err := w.far.run("ls ~/.agentyard/agents 2>/dev/null; grep -n '^  "+c.Name+":' ~/.agentyard/mesh.yaml; true", "")
		if err != nil || strings.Contains(out, c.Name) {
			return fmt.Errorf("still there: %v %s", err, out)
		}
		return nil
	}
	var left []string
	for _, f := range []string{c.Name + ".sock", c.Name + ".ssh.sock"} {
		if _, err := os.Lstat(w.in("m", "agents", f)); err == nil {
			left = append(left, "agents/"+f)
		}
	}
	if _, err := w.screen(c.Name); err == nil {
		left = append(left, "its Rex session")
	}
	if len(left) > 0 {
		return errors.New("still there: " + strings.Join(left, ", "))
	}
	return nil
}
