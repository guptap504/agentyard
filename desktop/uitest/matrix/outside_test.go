package matrix

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver/rex"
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
	// Rex knows its windows' programs, also one whose environment is hidden.
	// Any seen once is the agent's for as long as it lives: once it's stopped
	// there's no window to ask.
	inRex, seen := w.inRex(c.Name), w.seen[c.Name]
	for _, p := range all {
		if inRex[p.PID] || seen[p.PID] != "" && seen[p.PID] == p.Start {
			mine[p.PID] = true
		}
	}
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
			if w.seen[c.Name] == nil {
				w.seen[c.Name] = map[int]string{}
			}
			w.seen[c.Name][p.PID] = p.Start
		}
	}
	return out, nil
}

// inRex is the PIDs of the programs in an agent's windows, none if it has no
// session.
func (w *world) inRex(session string) map[int]bool {
	if w.far != nil && w.far.win { // its agents are all there
		return rexPids(rexAt(filepath.Join(w.far.set.Dir, w.far.home)), session)
	}
	return rexPids(w.rex(), session)
}

func rexPids(r *rex.Driver, session string) map[int]bool {
	ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	out := map[int]bool{}
	id, ok, err := r.FindSession(ctx, session)
	if err != nil || !ok {
		return out
	}
	wins, _ := r.Layout(ctx, id)
	for _, x := range wins {
		for _, b := range x.Blocks {
			if p, err := r.Process(ctx, id, b); err == nil && p.PID > 0 {
				out[p.PID] = true
			}
		}
	}
	return out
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
		b, err := w.far.run("cat ~/@AY/mesh.yaml", "")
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
		if err != nil || c.Isolation == "vm" {
			if err == nil {
				return w.vmRuns(c)
			}
			return "", err
		}
		for _, l := range ls {
			if f := strings.Fields(strings.ReplaceAll(l, "WITH A KEY ", "")); len(f) > 1 && strings.Contains(strings.ToLower(strings.ReplaceAll(f[1], w.far.set.Dir, "")), c.Harness) {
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
			if strings.Contains(strings.ToLower(strings.ReplaceAll(prog, w.dir, "")), c.Harness) {
				return fmt.Sprintf("%d processes, %s on this computer", len(ps), filepath.Base(prog)), nil
			}
		}
		var s []string
		for _, p := range ps {
			s = append(s, w.safe(p.Command, 100))
		}
		return "", fmt.Errorf("no process of %s's: %s", c.Harness, strings.Join(s, "; "))
	}
	if c.Isolation == "gvisor" {
		return w.sandboxRuns(c)
	}
	if c.Isolation == "devcontainer" {
		return w.containerRuns(c)
	}
	return w.vmRuns(c)
}

// keyInVM names a key that's in a file or a process of an agent's VM.
func (w *world) keyInVM(c cell) (string, error) {
	all, err := w.inVM(c, `cat /proc/[0-9]*/environ /proc/[0-9]*/cmdline 2>/dev/null | tr '\0' '\n'; find /state /home /root /run /tmp /etc -xdev -type f -size -2000k -exec cat {} + 2>/dev/null; true`)
	if err != nil {
		return "", err
	}
	if len(all) < 1000 {
		return "", fmt.Errorf("only %d bytes read in the VM", len(all))
	}
	return w.hasKey(all), nil
}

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
			if strings.Contains(l, "WITH A KEY") && c.Isolation != "vm" {
				files = append(files, "process "+l)
			}
		}
		note := ""
		if c.Isolation == "vm" {
			k, err := w.keyInVM(c)
			if err != nil {
				return "", err
			}
			if k != "" {
				files = append(files, "the VM: "+k+" in a file or a process")
			}
			note = ", the VM's processes and files"
		}
		if len(files) > 0 {
			return "", errors.New("a key there in " + strings.Join(files, "; "))
		}
		if c.Login == "forward" { // else the test itself put the whole login there
			if err := w.far.noRefresh(); err != nil {
				return "", err
			}
			note += "; no refresh token, and no key but the test's, in all of its home"
		}
		return fmt.Sprintf("%d processes, its files there", len(ls)) + note, nil
	}
	ps, err := w.of(c)
	if err != nil {
		return "", err
	}
	var bad []string
	if c.Isolation == "vm" {
		k, err := w.keyInVM(c)
		if err != nil {
			return "", err
		}
		if k != "" {
			bad = append(bad, "the VM has "+k+" in a file or a process")
		}
	} else if c.boxed() {
		all, err := w.inBox(c, `cat /proc/[0-9]*/environ /proc/[0-9]*/cmdline 2>/dev/null | tr '\0' '\n'; find /state /home /root /run /tmp /etc -xdev -type f -size -2000k -exec cat {} + 2>/dev/null; true`)
		if err != nil {
			return "", err
		}
		if len(all) < 1000 {
			return "", fmt.Errorf("only %d bytes read in the sandbox", len(all))
		}
		if k := w.hasKey(all); k != "" {
			bad = append(bad, "the sandbox has "+k+" in a file or a process")
		}
	}
	var hidden []string
	for _, p := range ps {
		if p.Hidden {
			hidden = append(hidden, strconv.Itoa(p.PID))
		}
		if c.boxed() { // on this side of the sandbox: what the user exported is theirs, and the agent can't see it
			continue
		}
		if k := w.hasKey(p.Env); k != "" {
			bad = append(bad, fmt.Sprintf("process %d was started with %s", p.PID, k))
		}
	}
	bad = append(bad, w.raw(w.in("m", "state"))...)
	if len(bad) > 0 {
		return "", errors.New(strings.Join(bad, "; "))
	}
	note := fmt.Sprintf("%d processes, its state folder", len(ps))
	if c.boxed() {
		note += ", the sandbox's processes and files"
	}
	if len(hidden) > 0 {
		note += "; NOT the environment of " + strings.Join(hidden, ", ") + ", which can't be read"
	}
	return note, nil
}

// leftovers is what's still there of an agent that was removed, but for the
// state agentyard says it keeps.
func (w *world) leftovers(c cell) error {
	if c.Host != "" {
		out, err := w.far.run("ls ~/@AY/agents 2>/dev/null; ls ~/@AY/secrets 2>/dev/null | grep '^"+c.Name+"[.]'; grep -n '^  "+c.Name+":' ~/@AY/mesh.yaml; true", "")
		if err != nil || strings.Contains(out, c.Name) {
			return fmt.Errorf("still there: %v %s", err, out)
		}
		x, err := w.vm(c)
		if err != nil || x.Name == "" {
			return err
		}
		if x.State == "running" {
			return errors.New("its VM still runs there")
		}
		if out, err := w.far.run(farAy+" remove "+c.Name+" --purge", ""); err != nil {
			return fmt.Errorf("--purge there: %w %s", err, out)
		}
		if x, err := w.vm(c); err != nil || x.Name != "" {
			return fmt.Errorf("its VM %s is there after --purge %v", x.Name, err)
		}
		return nil
	}
	var left []string
	for _, f := range []string{c.Name + ".sock", c.Name + ".ssh.sock"} {
		if _, err := os.Lstat(w.in("m", "agents", f)); err == nil {
			left = append(left, "agents/"+f)
		}
	}
	keys, _ := filepath.Glob(w.in("m", "secrets", c.Name+".*")) // its API key, copied
	left = append(left, keys...)
	// The dialog says that the sandbox is kept: stopped, until it's purged.
	if x, err := w.vm(c); err != nil {
		left = append(left, err.Error())
	} else if x.State == "running" {
		left = append(left, "its VM runs")
	} else if x.Name != "" {
		if out, err := w.ay("remove", c.Name, "--purge"); err != nil {
			left = append(left, fmt.Sprintf("--purge: %v %s", err, out))
		}
		if x, err := w.vm(c); err != nil || x.Name != "" {
			left = append(left, fmt.Sprintf("its VM %s after --purge %v", x.Name, err))
		}
	}
	if c.Isolation == "gvisor" {
		if x, err := w.sandbox(c.Name); err != nil || x.Status == "running" {
			left = append(left, fmt.Sprintf("its sandbox is %q %v", x, err))
		}
	}
	if c.Isolation == "devcontainer" {
		if x, err := w.container(c.Name); err != nil || x.Status == "running" {
			left = append(left, fmt.Sprintf("its container is %q %v", x, err))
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
