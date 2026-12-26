package matrix

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/registry"
)

// TestRemote adds a machine by clicks and makes agents on it, of every
// harness and login mode, with no sandbox; then removes the machine.
//
// $AGENTYARD_MATRIX_FAR is the machine, as ssh takes it (Linux or macOS), or
// "stand-in", which runs the far side's commands on this computer.
// $AGENTYARD_MATRIX_FAR_DIR is the throwaway home there: absolute, with
// "matrix" in its name; it's deleted afterwards. _FAR_MEMORY and _FAR_CPU
// limit all of it together (systemd's MemoryMax and CPUQuota). _FAR_CONFIG is
// an ssh config file to use in place of the user's; $AGENTYARD_MATRIX_PORT the
// port of the stand-in for the providers, which that machine reaches as its
// own 127.0.0.1 already.
// $AGENTYARD_MATRIX_DRY=1 stops once the far side has said where it would
// write.
func TestRemote(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	var cells []cell
	for _, h := range harness.Names() {
		for _, c := range []cell{{Login: "reuse"}, {Login: "api_key"}, {Login: "login"}, {Login: "forward"}} {
			c.Name, c.Harness, c.Isolation, c.Host = fmt.Sprintf("r%02d", len(cells)+1), h, "none", farHost
			cells = append(cells, c)
		}
	}
	w := farWorld(t, target, cells)
	if w == nil {
		return
	}
	w.remote(cells)
}

// TestRemoteNamesake is TestRemote with one agent on the machine, called what
// this computer's own agent is: a name is an agent's on its machine only.
// Each is added, started, talked to, linked with the other, sent a task by
// it, stopped, started and removed as itself, and the one here stays.
func TestRemoteNamesake(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	cells := []cell{{Name: mate, Harness: harness.DefaultName(), Isolation: "none", Login: "api_key", Host: farHost}}
	w := farWorld(t, target, cells)
	if w == nil {
		return
	}
	w.remote(cells)
	// This computer's own is still there, and still itself.
	if !w.inList(mate) {
		t.Errorf("%s went with %s@%s", mate, mate, farHost)
	}
	if m, err := w.mesh(); err != nil || m.Project(mate) == nil || m.ProjectAt(config.Address{Name: mate, Host: farHost}) != nil {
		t.Errorf("mesh.yaml afterwards: %v", err)
	}
	if err := w.show(mate); err != nil {
		t.Error(err)
	}
}

// remote adds the machine, tries the cells on it and removes it.
func (w *world) remote(cells []cell) {
	t := w.t
	var rows []row
	r := &ran{w: w, row: row{cell: cell{Name: "machine", Host: farHost}}}
	r.do("add the machine", true, func() (string, error) { return "", w.addMachine(farHost, "far") })
	if r.bad {
		t.FailNow()
	}
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	for _, c := range cells {
		if len(only) > 0 && !slices.Contains(only, c.Harness) && !slices.Contains(only, c.Harness+"/"+c.kind()) ||
			slices.Contains(strings.Fields(os.Getenv("AGENTYARD_MATRIX_SKIP")), c.Login) {
			continue
		}
		c.Model = w.about[c.Harness].Model
		rows = append(rows, w.try(c))
	}
	r.do("remove the machine", false, func() (string, error) { return "", w.removeMachine(farHost) })
	t.Log("\n" + table(append(rows, r.row)))
}

// farWorld is a world with the machine within reach, its far side looked at,
// and the mate at work on this computer; nil once that's all that was asked.
func farWorld(t *testing.T, target string, cells []cell) *world {
	names := []string{mate}
	for _, c := range cells {
		names = append(names, c.addr())
	}
	w := newWorld(t, names)
	if err := w.reach(target); err != nil {
		t.Fatal(err)
	}
	dry, err := "", error(nil)
	if w.far.set.There != "" {
		dry, err = w.far.do("dry")
		free, ferr := w.far.do("memory")
		dry, err = dry+"free memory, MB: "+free, errors.Join(err, ferr)
	} else {
		dry, err = w.far.run(`echo "home $(cd ~ && pwd -P)"; echo "account $(id -un), real home ${MATRIX_REAL:-?}"; for x in "$HOME" "$AGENTYARD_HOME" "$SMOLVM_DATA_DIR" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_STATE_HOME" "$XDG_CACHE_HOME" "$XDG_RUNTIME_DIR" "$TMPDIR" ~/@AY/bin/agentyard; do echo "writes $x"; done; env | grep -i "agentyard\|smolvm" | sed 's/=.*//' | sort | tr '\n' ' '; uname -sm; free -m 2>/dev/null | head -2; df -h "$HOME" | tail -1`, "")
	}
	t.Logf("on %s, before anything is started:\n%s", target, dry)
	if err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(dry) {
		if w.far.set.There != "" { // it has said no by itself
			break
		}
		if p, ok := strings.CutPrefix(strings.TrimSpace(l), "writes "); ok && p != w.far.set.Dir && !strings.HasPrefix(p, w.far.set.Dir+"/") {
			t.Fatalf("%s isn't in the throwaway home", p)
		}
	}
	if os.Getenv("AGENTYARD_MATRIX_DRY") != "" {
		return nil
	}
	w.far.roomy()
	if err := w.far.furnish(); err != nil {
		t.Fatal(err)
	}
	if at := os.Getenv("AGENTYARD_MATRIX_FAR_SEED"); at != "" {
		if err := w.far.seed(at); err != nil {
			t.Fatal(err)
		}
	}
	w.open()
	if err := w.far.measured(); err != nil {
		t.Fatal(err)
	}
	if w.real {
		return w
	}
	if err := w.start(cell{Name: mate, Harness: harness.DefaultName(), Isolation: "none", Login: "api_key"}); err != nil {
		t.Fatal(err)
	}
	return w
}

// farHost is the machine's name in the app.
const farHost = "far"

// TestRemoteVM is every harness once and every login mode once in a microVM
// on the machine, one VM at a time. Its memory is
// $AGENTYARD_MATRIX_FAR_VM_MEMORY MiB (1024).
func TestRemoteVM(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	memory := os.Getenv("AGENTYARD_MATRIX_FAR_VM_MEMORY")
	if memory == "" {
		memory = "1024"
	}
	var cells []cell
	add := func(h, login string) {
		cells = append(cells, cell{Name: fmt.Sprintf("m%02d", len(cells)+1), Harness: h, Isolation: "vm", Login: login, Host: farHost, Memory: memory})
	}
	for i, h := range harness.Names() {
		add(h, []string{"reuse", "api_key", "login"}[i%3])
		add(h, "forward")
	}
	w := farWorld(t, target, cells)
	if w == nil {
		return
	}
	w.vms = true
	w.remote(cells)
}

// addMachine is "Add a machine", from the click on it to "Done".
func (w *world) addMachine(name, target string) error {
	const add = "Add a machine"
	w.pass.Store(true) // it fetches Rex there
	defer w.pass.Store(false)
	if err := w.click(want{Role: "button", Label: "Add a machine…"}); err != nil {
		return err
	}
	if err := w.fill(want{Role: "textField", Label: "SSH host"}, target); err != nil {
		return err
	}
	if err := w.fill(want{Role: "textField", Label: "Name"}, name); err != nil {
		return err
	}
	if err := w.click(want{Role: "button", Label: "Set it up"}); err != nil {
		return err
	}
	if _, err := w.find(want{Role: "button", Label: "Done"}, 10*time.Minute); err != nil {
		return errors.Join(err, errors.New(tail(w.texts(), 900)))
	}
	if err := w.click(want{Role: "button", Label: "Done"}); err != nil {
		return err
	}
	if b, _ := os.ReadFile(w.in("m", "mesh.yaml")); !strings.Contains(string(b), name+":") {
		return errors.New("mesh.yaml has no " + name)
	}
	_, err := w.find(want{Role: "button", Label: "Add a project on " + name}, 30*time.Second)
	return err
}

// removingDialog is the title of the dialog that removes a machine.
const removingDialog = "Remove a machine"

// askRemoval opens the dialog that asks before a machine is removed, and gives
// what it says once it knows.
func (w *world) askRemoval(name, button string) (string, error) {
	n, err := w.find(want{Role: "button", Label: "Machines", In: "Views"}, 10*time.Second)
	if err != nil {
		return "", err
	}
	if !n.Is("checked") {
		if err := w.click(want{Role: "button", Label: "Machines", In: "Views"}); err != nil {
			return "", err
		}
	}
	if err := w.click(want{Role: "button", Label: "Remove " + name}); err != nil {
		return "", err
	}
	err = w.until(2*time.Minute, "the dialog knowing what goes", func() (bool, string) {
		n, err := w.find(want{Role: "button", Label: button, In: removingDialog}, time.Second)
		return err == nil && !n.Is("disabled"), tail(w.texts(), 600)
	})
	return w.texts(), err
}

// removeMachine is "Remove", from the click on it to the machine gone from
// the list, with all that's ours gone from the machine.
func (w *world) removeMachine(name string) error {
	said, err := w.askRemoval(name, "Delete it all")
	if err != nil {
		return err
	}
	if !strings.Contains(said, w.far.shown(w.far.home)) || !strings.Contains(said, "It can't be undone.") {
		return errors.New("the dialog doesn't say what goes: " + tail(said, 900))
	}
	w.picture("remove " + name)
	if err := w.click(want{Role: "button", Label: "Delete it all", In: removingDialog}); err != nil {
		return err
	}
	if err := w.until(3*time.Minute, name+" removed", func() (bool, string) { return !w.known(name), tail(w.texts(), 900) }); err != nil {
		return err
	}
	if err := errors.Join(w.gone(want{Role: "dialog", Label: removingDialog}, 10*time.Second), w.gone(want{Role: "button", Label: "Add a project on " + name}, 10*time.Second)); err != nil {
		return err
	}
	return w.nothingThere()
}

// known says whether mesh.yaml has the machine. (What's behind a dialog can't
// be seen, so that a button there is gone says nothing.)
func (w *world) known(host string) bool {
	b, _ := os.ReadFile(w.in("m", "mesh.yaml"))
	return strings.Contains(string(b), host+":")
}

// nothingThere: neither a file nor a process of ours is on the machine.
func (w *world) nothingThere() error {
	if w.far.win {
		at := filepath.Join(w.far.set.Dir, w.far.home)
		if exists(at) {
			return errors.New(at + " is still there")
		}
		return nil
	}
	return w.until(20*time.Second, "nothing of ours there", func() (bool, string) {
		if w.far.set.There != "" {
			out, err := w.far.run("ls -d ~/@AY 2>/dev/null; true", "")
			ps, perr := w.far.procs("all")
			for _, p := range ps {
				if strings.Contains(p.Command, `\`+w.far.home+`\`) {
					out += fmt.Sprintf("%d %.200s\n", p.PID, p.Command)
				}
			}
			return err == nil && perr == nil && strings.TrimSpace(out) == "", fmt.Sprint(tail(out, 600), err, perr)
		}
		out, err := w.far.run(`ls -d ~/@AY 2>/dev/null; ps -axww -o pid=,command= | grep -F "$HOME/@AY" | grep -v "grep\|/bin/sh -c\|base64"; true`, "")
		return err == nil && strings.TrimSpace(out) == "", fmt.Sprint(tail(out, 600), err)
	})
}

// reach sets the test's ssh up for the machine, and the way back from there
// to the stand-in for the providers.
func (w *world) reach(target string) error {
	dir := os.Getenv("AGENTYARD_MATRIX_FAR_DIR")
	f := &far{w: w, seen: map[string]map[string]string{}, set: sshSettings{Target: "far", Dir: dir, Memory: os.Getenv("AGENTYARD_MATRIX_FAR_MEMORY"), CPU: os.Getenv("AGENTYARD_MATRIX_FAR_CPU")}}
	if target == "stand-in" {
		if dir == "" {
			f.set.Dir = w.in("matrix-far")
			if err := removeAll(f.set.Dir); err != nil {
				return err
			}
		}
	} else {
		ssh, err := exec.LookPath("ssh")
		if err != nil {
			return err
		}
		f.set.SSH, f.set.Host, f.set.Agent, f.set.Config = ssh, target, os.Getenv("SSH_AUTH_SOCK"), os.Getenv("AGENTYARD_MATRIX_FAR_CONFIG")
	}
	f.set.There = os.Getenv("AGENTYARD_MATRIX_FAR_THERE")
	if err := f.named(); err != nil {
		return err
	}
	if why := f.set.confined(); why != "" {
		return fmt.Errorf("AGENTYARD_MATRIX_FAR_DIR %q can't be the home there: %s", f.set.Dir, why)
	}
	port := w.at[strings.LastIndex(w.at, ":")+1:]
	e := w.providers()
	for k, v := range e { // the same, with the far side's files
		if was := filepath.ToSlash(v); strings.Contains(was, filepath.ToSlash(w.in("p"))) {
			e[k] = f.typed(strings.ReplaceAll(was, filepath.ToSlash(w.in("p")), f.in("p")))
		}
	}
	f.set.Env = e
	b, err := json.Marshal(f.set)
	if err != nil {
		return err
	}
	w.put(w.in("b", "ssh.json"), string(b))
	w.far = f
	if f.set.There != "" {
		if err := f.setUp(); err != nil {
			return err
		}
	}
	if f.set.SSH == "" || os.Getenv("AGENTYARD_MATRIX_PORT") != "" {
		return nil
	}
	f.back = exec.Command(f.set.SSH, "-N", "-T", "-o", "BatchMode=yes", "-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=15", "-R", "127.0.0.1:"+port+":127.0.0.1:"+port, "--", target)
	f.back.Stderr = os.Stderr
	if err := f.back.Start(); err != nil {
		return err
	}
	return w.until(30*time.Second, "the way back to the stand-in", func() (bool, string) {
		out, err := f.run(`bash -c 'exec 3<>/dev/tcp/127.0.0.1/`+port+`'`, "") // sh has no /dev/tcp
		return err == nil, fmt.Sprint(out, err)
	})
}

// shown is how the app writes a folder of the home there.
func (f *far) shown(name string) string {
	if f.set.There != "" {
		return f.set.Dir + `\` + name
	}
	return "~/" + name
}

// named finds what this computer's folder there is called.
func (f *far) named() error {
	id, err := config.ID(f.w.in("m"))
	f.home = config.SpaceName(id)
	return err
}

// run runs a sh script in the throwaway home there. @AY in it is the name of
// this computer's folder in that home.
func (f *far) run(script, stdin string) (string, error) {
	script = strings.ReplaceAll(script, "@AY", f.home)
	if f.set.There != "" {
		script = inSh + b64(strings.ReplaceAll(script, "-exec cksum ", "-exec b2sum "))
	}
	return f.command(script, stdin)
}

func (f *far) command(script, stdin string) (string, error) {
	c := f.w.command(f.w.in("b", exe("ssh")), "-T", "-o", "BatchMode=yes", "--", "far", script)
	c.Stdin, c.Env = strings.NewReader(stdin), append(c.Env, cutFile+"=no")
	c.WaitDelay = time.Second
	stop := time.AfterFunc(8*time.Minute, func() { _ = c.Process.Kill() })
	defer stop.Stop()
	var out, bad strings.Builder
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Run(); err != nil {
		return out.String(), fmt.Errorf("on the machine: %w: %s", err, tail(bad.String(), 500))
	}
	return out.String(), nil
}

// seed unpacks an archive (.tar) in the home there: a template built on
// another machine of its kind, say, where there's no room to build one.
func (f *far) seed(at string) error {
	in, err := os.Open(at)
	if err != nil {
		return err
	}
	defer in.Close()
	c := f.w.command(f.w.in("b", exe("ssh")), "-T", "-o", "BatchMode=yes", "--", "far", "umask 077; tar -x -C ~ -f -")
	c.Stdin, c.Env = in, append(c.Env, cutFile+"=no")
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("unpacking %s there: %w: %s", at, err, tail(string(out), 300))
	}
	return nil
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// put writes a file there.
func (f *far) put(at, text string) error {
	_, err := f.run("mkdir -p "+quote(path.Dir(at))+" && cat > "+quote(at), text)
	return err
}

// furnish puts there what a computer has: the stand-in's certificate, git's
// settings, the shell's startup files, API keys and harness settings.
func (f *far) furnish() error {
	ca, err := os.ReadFile(f.w.in("p", "ca.pem"))
	if err != nil {
		return err
	}
	errs := []error{f.put(f.in("p", "ca.pem"), string(ca))}
	if f.set.There != "" { // Windows keeps its roots in no file
		roots, rerr := os.ReadFile(f.w.in("p", "roots.pem"))
		errs = append(errs, rerr, f.put(f.in("p", "roots.pem"), string(roots)))
	}
	_, err = f.run(`[ -s ~/p/roots.pem ] || cat /etc/ssl/certs/ca-certificates.crt /etc/pki/tls/certs/ca-bundle.crt /etc/ssl/cert.pem 2>/dev/null > ~/p/roots.pem; cat ~/p/ca.pem >> ~/p/roots.pem`, "")
	errs = append(errs, err, f.put(f.in(".gitconfig"), "[user]\n\tname = Test\n\temail = test@example.com\n[init]\n\tdefaultBranch = main\n"))
	var pat strings.Builder
	for h, a := range f.w.about {
		errs = append(errs, f.put(f.in("p", "key."+h), a.API+"\n"))
		pat.WriteString(a.API + "\n" + a.Key + "\n")
	}
	errs = append(errs, f.put(f.in("p", "patterns"), pat.String()))
	for _, h := range harness.Names() {
		errs = append(errs, f.files(filepath.Join("testdata", "logins", h, "base"), "", true))
	}
	return errors.Join(errs...)
}

// files copies a tree into the home there, with key in it, or takes it out.
func (f *far) files(from, key string, there bool) error {
	if _, err := os.Stat(from); err != nil {
		return nil
	}
	tmp, err := os.MkdirTemp(f.w.in("t"), "far")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := putFiles(from, tmp, key, true); err != nil {
		return err
	}
	return filepath.WalkDir(tmp, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(tmp, p)
		at := f.in(filepath.ToSlash(rel))
		if !there {
			_, err := f.run("rm -f "+quote(at), "")
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return f.put(at, string(b))
	})
}

// logins has only these harnesses signed in there.
func (f *far) logins(names ...string) error {
	vars := map[string]string{}
	maps.Copy(vars, f.set.Env)
	for _, k := range []string{"AGENTYARD_E2E_PROVIDERS", "AGENTYARD_E2E_CA"} {
		delete(vars, k)
	}
	var errs []error
	for _, h := range harness.Names() {
		there := slices.Contains(names, h)
		a := f.w.about[h]
		errs = append(errs, f.files(filepath.Join("testdata", "logins", h, "home"), a.Key, there))
		for k, v := range a.Env {
			if there {
				vars[k] = strings.ReplaceAll(v, "@KEY@", a.Key)
			}
		}
	}
	if f.set.There != "" { // it has none
		return errors.Join(errs...)
	}
	for at, text := range loginShell(vars) {
		errs = append(errs, f.put(f.in(at), text))
	}
	return errors.Join(errs...)
}

// farAy is our agentyard there: run puts its folder in for @AY.
const farAy = "~/@AY/bin/agentyard"

// card is an agent as its own machine lists it.
func (f *far) card(name string) (registry.Card, error) {
	out, err := f.run(farAy+" list --json", "")
	if err != nil {
		return registry.Card{}, err
	}
	return findCard(out, name)
}

// allow has the machine take tasks from an agent of this computer: both ends
// check (PLAN.md), and the app writes only its own.
func (f *far) allow(from, to string, flags ...string) error {
	b, err := f.run("cat ~/@AY/mesh.yaml", "")
	if err != nil {
		return err
	}
	m := selfName.FindStringSubmatch(b)
	if m == nil {
		return errors.New("its mesh.yaml doesn't name this computer:\n" + b)
	}
	// Listed there as "from: { host: mac }", or as "from@mac: {}" where the
	// machine has an agent called from itself.
	if !strings.Contains(b, "\n  "+from+"@"+m[1]+":") && !strings.Contains(b, "\n  "+from+": { host: "+m[1]+" }") {
		entry := from + ": { host: " + m[1] + " }"
		if strings.Contains(b, "\n  "+from+":") {
			entry = from + "@" + m[1] + ": {}"
		}
		b = strings.Replace(b, "\nprojects:\n", "\nprojects:\n  "+entry+"\n", 1)
		if err := f.put(f.in(f.home, "mesh.yaml"), b); err != nil {
			return err
		}
	}
	out, err := f.run(farAy+" peer "+from+"@"+m[1]+" "+to+" "+strings.Join(flags, " "), "")
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

// selfName is what the machine calls this computer: its first host.
var selfName = regexp.MustCompile(`(?m)^hosts:\s*\n\s+([\w.-]+):`)

// screen is an agent's window, from the Rex server there.
func (f *far) screen(session string) (string, error) {
	if f.win {
		return screenAt(filepath.Join(f.set.Dir, f.home), session)
	}
	if f.set.There != "" {
		return f.do("screen", f.home, session)
	}
	out, err := f.run(`R=~/@AY/runtime/bin/rex; [ -x "$R" ] || R=$(command -v rex); "$R" -S "unix://$HOME/@AY/rex/_server.sock" --autostart=false capture -s `+quote(session), "")
	return plain(out), err
}

var (
	gap    = regexp.MustCompile(`\x1b\[(\d*)C`)
	escape = regexp.MustCompile(`\x1b(?:\][^\x07\x1b]*(?:\x07|\x1b\\)|\[[0-?]*[ -/]*[@-~]|[()].|.)`)
)

// plain is a captured screen as text: Rex writes a gap as a step to the
// right.
func plain(s string) string {
	s = gap.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.Atoi(gap.FindStringSubmatch(m)[1])
		return strings.Repeat(" ", max(n, 1))
	})
	return escape.ReplaceAllString(s, "")
}

// of is the agent's processes there: "pid command", a line each. Those
// started with one of the test's keys say so. A harness that hides its
// environment (Codex on Linux) is found by Rex, and as the parent of
// agentyard's helper in it, and any seen once, by PID and start time, for as long as it lives.
func (f *far) of(name string) ([]string, error) {
	if f.set.There != "" {
		return f.ofThere(name)
	}
	var had []string
	for pid, start := range f.seen[name] {
		had = append(had, pid+" "+start)
	}
	out, err := f.run(`S="AGENTYARD_STATE=$HOME/@AY/state/`+name+`"
start() { LC_ALL=C ps -o lstart= -p "$1" 2>/dev/null | tr -s ' ' | sed 's/^ //;s/ $//'; }
if [ -d /proc/self ]; then
	# With limits, all that's this test's is in its slice: nothing is read of
	# another process, which may be a container's.
	grep -q '`+slice+`' /proc/self/cgroup && in='`+slice+`' || in=
	P=$(for d in /proc/[0-9]*; do grep -q "$in" $d/cgroup 2>/dev/null || continue; tr '\0' '\n' < $d/environ 2>/dev/null | grep -qxF "$S" && echo "${d#/proc/}"; done)
else
	P=$(ps -axEww -o pid=,command= | grep -F "$S " | grep -v grep | while read -r l; do echo "${l%% *}"; done)
fi
P="$P $([ -x ~/b/`+farUse+` ] && ~/b/`+farUse+` "$HOME" @AY '`+name+`' 2>/dev/null | tr '\n' ' ')"
for p in $P; do
	case "$(ps -ww -o command= -p $p)" in *"guest mcp"*) P="$P $(ps -o ppid= -p $p)";; esac
done
while read -r p s; do [ -n "$p" ] && [ "$(start $p)" = "$s" ] && P="$P $p"; done
for p in $(printf '%s\n' $P | sort -un); do
	c=$(ps -ww -o command= -p $p) || continue
	case "$c" in *"rex server run"*|*"agentyard daemon"*) continue;; esac
	k=
	if [ -d /proc/self ]; then
		tr '\0' '\n' < /proc/$p/environ 2>/dev/null | grep -qFf ~/p/patterns && k="WITH A KEY "
	else
		ps -Eww -o command= -p $p | grep -qFf ~/p/patterns && k="WITH A KEY "
	fi
	echo "$p|$(start $p)|$k$(printf '%s' "$c" | cut -d' ' -f1-3)"
done`, strings.Join(had, "\n")+"\n")
	var ls []string
	for l := range strings.Lines(out) {
		pid, rest, ok := strings.Cut(strings.TrimSpace(l), "|")
		start, command, ok2 := strings.Cut(rest, "|")
		if !ok || !ok2 {
			continue
		}
		if f.seen[name] == nil {
			f.seen[name] = map[string]string{}
		}
		f.seen[name][pid] = start
		ls = append(ls, pid+" "+command)
	}
	return ls, err
}

// raw is the files agentyard keeps there, but for its secrets, that hold a
// key.
func (f *far) raw() ([]string, error) {
	out, err := f.run(`grep -rlFf ~/p/patterns ~/@AY/state ~/@AY/agentyardd.log ~/@AY/mesh.yaml 2>/dev/null; true`, "")
	return strings.Fields(out), err
}

func (f *far) project(dir, name string) error {
	_, err := f.run(`mkdir -p `+quote(dir+"/src")+` && cd `+quote(dir)+` && echo "# `+name+`" > README.md && printf 'one\ntwo\n' > src/main.txt && echo ignored > .gitignore && echo kept > ignored && git init -q && git add . && git commit -q -m first`, "")
	return err
}

func (f *far) contents(dir string) map[string]string {
	out, err := f.run(`cd `+quote(dir)+` && find . -name .git -prune -o -type f -exec cksum {} + | sort; git status --porcelain; git rev-parse HEAD; git config --local --list`, "")
	return map[string]string{"the project there": out + fmt.Sprint(err)}
}

// noSlice takes the slice with the limits away, with anything that's still
// in it: the one thing of the test outside its throwaway home.
func (f *far) noSlice() error {
	if f.set.SSH == "" || f.set.Memory == "" && f.set.CPU == "" {
		return nil
	}
	c := exec.Command(f.set.SSH, "-T", "-o", "BatchMode=yes", "--", f.set.Host, `/bin/sh -c 'export XDG_RUNTIME_DIR=/run/user/$(id -u); systemctl --user stop `+slice+`; systemctl --user revert `+slice+` 2>/dev/null >&2; systemctl --user list-units --state=active --plain --no-legend `+slice+`; ls -d $XDG_RUNTIME_DIR/systemd/user.control/`+slice+`.d 2>/dev/null; true'`)
	out, err := c.Output()
	if err == nil && len(strings.TrimSpace(string(out))) > 0 {
		err = errors.New(string(out))
	}
	return err
}

// end stops what's there, checks that nothing of it still runs, and deletes
// the throwaway home.
func (f *far) end() {
	if f.win {
		f.winEnd()
		return
	}
	if f.quiet != nil {
		f.quiet()
	}
	if f.set.There != "" {
		f.endThere()
		return
	}
	out, err := f.run(`for a in ~/.agentyard ~/.agentyard-*; do [ -x "$a/bin/agentyard" ] && AGENTYARD_HOME="$a" "$a/bin/agentyard" down; done; sleep 1; for i in 1 2 3 4 5 6 7 8 9 10; do
	n=$(ps -axww -o pid=,command= 2>/dev/null | grep -F "$HOME/" | grep -v "grep\|/bin/sh -c\|base64" || true)
	[ -z "$n" ] && break; sleep 1; done; echo "left: $n"
cd / && case "$HOME" in */*matrix*) chmod -R u+w "$HOME" 2>/dev/null; rm -rf "$HOME";; esac`, "")
	if err != nil || !strings.Contains(out, "left: \n") {
		f.w.t.Errorf("ending on the machine: %v %s", err, out)
	}
	if err := f.noSlice(); err != nil {
		f.w.t.Errorf("the test's slice there: %v", err)
	}
	if f.back != nil {
		_ = f.back.Process.Kill()
		_ = f.back.Wait()
	}
}

// read is a file there ("" for none), at as sh takes it.
func (f *far) read(at string) string {
	out, _ := f.run("cat "+at+" 2>/dev/null", "")
	return out
}

// noRefresh looks through all of the home there and the environment of the
// test's processes for a refresh token and for any key that isn't one of this
// test's fakes or agentyard's placeholders (…smph and hex): it names where it
// is, never what it is.
func (f *far) noRefresh() error {
	const keys = `sk-ant-[a-z]+[0-9]+-[A-Za-z0-9_-]{24,}|sk-(proj-|or-v1-)?[A-Za-z0-9]{32,}|gh[opsu]_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9_]{40,}|ya29\.[A-Za-z0-9_-]{30,}|1//0[A-Za-z0-9_-]{30,}|AIza[A-Za-z0-9_-]{35}`
	out, err := f.run(`cd ~ && { grep -rIlF FAKE-never-sent . --exclude-dir=node_modules 2>/dev/null | sed 's/^/the refresh token in /'
grep -rIoE '`+keys+`' . --exclude-dir=node_modules 2>/dev/null | grep -v 'FAKE\|XXXX\|xxxx\|smph[0-9a-f]\{24\}' | sed 's/:[^:]*$//' | sort -u | sed 's/^/a key that is not the test'"'"'s in /'
grep -q '`+slice+`' /proc/self/cgroup 2>/dev/null && for d in /proc/[0-9]*; do
	grep -q '`+slice+`' $d/cgroup 2>/dev/null || continue
	tr '\0' '\n' < $d/environ 2>/dev/null | grep -E 'FAKE-never-sent|`+keys+`' | grep -v 'FAKEmatrix\|smph[0-9a-f]\{24\}' | sed "s/=.*/ of process ${d#\/proc\/}/;s/^/a key in /"
done; true; }`, "")
	if err == nil && strings.TrimSpace(out) != "" {
		err = errors.New(tail(out, 900))
	}
	return err
}
