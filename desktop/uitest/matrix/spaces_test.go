package matrix

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
)

// TestSpaces is a machine that others use too: its owner, with an agentyard
// and an agent of their own, and a second user through the same account. This
// computer's agent works beside theirs, nobody sees another's, and removing
// the machine takes this computer's folder and nothing else: also when it's
// cut in the middle, or the machine isn't there. The variables are
// TestRemote's.
func TestSpaces(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	own := harness.DefaultName()
	c := cell{Name: "s01", Harness: own, Isolation: "none", Login: "forward", Host: farHost}
	w := farWorld(t, target, []cell{c, {Name: "olga", Harness: own, Host: farHost}, {Name: "second", Harness: own, Host: farHost}})
	if w == nil {
		return
	}
	c.Model = w.about[own].Model
	their, second := c, c
	their.Name, second.Name = "olga", "second"
	if iso := os.Getenv("AGENTYARD_MATRIX_SPACE_ISOLATION"); iso != "" { // ours in a sandbox: vm
		c.Isolation, c.Memory, w.vms = iso, "1024", iso == "vm"
	}
	mine := w.far.home
	r := &ran{w: w, row: row{cell: cell{Name: "machine", Host: farHost}}}
	w.logins(own)

	var was map[string]string
	theirHook := ""
	r.do("its owner's agentyard", true, func() (string, error) {
		// Their login has another key, to tell the two apart at the provider.
		if err := errors.Join(w.far.logins(), w.far.files(filepath.Join("testdata", "logins", own, "home"), w.about[own].API, true),
			w.far.files(filepath.Join("testdata", "logins", own, "theirs"), "", true)); err != nil {
			return "", err
		}
		if err := w.installThere(".agentyard"); err != nil {
			return "", err
		}
		if err := w.workThere(".agentyard", their); err != nil {
			return "", err
		}
		out, err := w.far.run("cat ~/hooked", "")
		theirHook = out
		out = strings.ReplaceAll(out, "\x00", "") // PowerShell's UTF-16
		if err != nil || !strings.Contains(out, ".agentyard/state/olga") && (w.far.set.There == "" || !strings.Contains(out, "started by")) {
			return "", fmt.Errorf("the account's own hook didn't run for its own agent, so the test shows nothing: %v %s", err, out)
		}
		was, err = w.theirs()
		return fmt.Sprintf("%d files and processes", len(was)), err
	})
	untouched := func() (string, error) {
		now, err := w.theirs()
		if d := differ(was, now); err == nil && d != "" {
			err = errors.New("the owner's changed: " + tail(d, 1500))
		}
		if err == nil {
			err = w.lists(".agentyard", their.Name)
		}
		return fmt.Sprintf("%d files and processes as they were", len(was)), err
	}
	r.do("added beside it", true, func() (string, error) {
		if err := w.addMachine(farHost, "far"); err != nil {
			return "", err
		}
		if err := w.sheet(farHost); err != nil {
			return "", err
		}
		defer w.clear()
		err := w.until(time.Minute, "where ours is", func() (bool, string) {
			t := w.texts()
			return strings.Contains(t, "Everything of yours there is in ~/"+mine) && strings.Contains(t, "Its owner's own agentyard is left alone."), tail(t, 900)
		})
		w.picture("spaces sheet")
		return "", err
	})
	r.do("untouched", false, untouched)
	start := func(c cell) (string, error) {
		w.pass.Store(true)
		defer w.pass.Store(false)
		if err := w.standsIn(c); err != nil {
			return "", err
		}
		if !c.boxed() {
			return "", w.start(c)
		}
		w.logins(c.Harness)
		dir, _, err := w.project(c)
		if err == nil {
			err = w.form(c, dir)
		}
		if err == nil {
			err = w.add(c)
		}
		if err == nil {
			_, err = w.ready(c, 25*time.Minute) // its template is built
		}
		return "", err
	}
	r.do("an agent", true, func() (string, error) { return start(c) })
	r.do("hello", false, func() (string, error) {
		from := w.logAt()
		note, err := w.hello(c)
		if err == nil && w.askedModel(from, " key="+own+" ") == "" {
			err = errors.New("the provider wasn't asked with this computer's login: " + tail(w.log(from), 800))
		}
		return note, err
	})
	r.do("nothing of the account's in it", false, func() (string, error) {
		out, err := w.far.run("cat ~/hooked", "")
		if strings.Contains(out, mine) || out != theirHook {
			err = errors.New("the owner's hook ran in our agent: " + out)
		}
		return "", err
	})

	// A second user, by the command line, with an agentyard of their own.
	other, at := "", w.in("p", "m2")
	r.do("a second user", true, func() (string, error) {
		id, err := config.ID(at)
		if err != nil {
			return "", err
		}
		other = config.SpaceName(id)
		w.pass.Store(true)
		out, err := w.ayIn(at, "host", "add", farHost, "far")
		w.pass.Store(false)
		if err != nil {
			return out, err
		}
		if !strings.Contains(out, w.far.shown(other)) || strings.Contains(out, c.Name) {
			return "", errors.New("it says: " + out)
		}
		if err := w.workThere(other, second); err != nil {
			return "", err
		}
		up, err := w.ayIn(at, "up") // its daemon, which links
		if err == nil {
			err = w.seesUp(at)
		}
		return tail(out, 900) + tail(up, 200), err
	})
	defer func() {
		if out, err := w.ayIn(at, "down"); err != nil {
			t.Errorf("ending the second user's: %v %s", err, out)
		}
	}()
	r.do("nobody sees another's", false, func() (string, error) {
		return "", errors.Join(w.lists(mine, c.Name), w.lists(other, second.Name), w.lists(".agentyard", their.Name))
	})
	works := func(home string, x cell, key string) error {
		var err error
		w.as(home, func() { _, err = w.says(x, key) })
		return err
	}
	r.do("all three at work", false, func() (string, error) {
		return "", errors.Join(works(mine, c, own), works(other, second, own+".api"), works(".agentyard", their, own+".api"))
	})
	if was != nil {
		r.do("its owner's files", false, func() (string, error) { // it worked, so its own changed
			now, err := w.theirs()
			was = now
			return "", err
		})
	}

	r.do("cancelled", false, func() (string, error) {
		said, err := w.askRemoval(farHost, "Delete it all")
		if err != nil {
			return "", err
		}
		w.picture("spaces remove")
		for _, x := range []string{w.far.shown(mine), c.Name + " (running)", "It can't be undone.", "project folders stay"} {
			if !strings.Contains(said, x) {
				return "", fmt.Errorf("the dialog doesn't say %q: %s", x, tail(said, 900))
			}
		}
		if c.Isolation == "vm" && !strings.Contains(said, "Sandboxes") {
			return "", errors.New("the dialog doesn't say that a VM goes: " + tail(said, 900))
		}
		for _, x := range []string{other, second.Name, their.Name} {
			if strings.Contains(said, x) {
				return "", fmt.Errorf("the dialog tells of another's: %q in %s", x, tail(said, 900))
			}
		}
		if err := w.click(want{Role: "button", Label: "Cancel", In: removingDialog}); err != nil {
			return "", err
		}
		return "", errors.Join(w.lists(mine, c.Name), works(mine, c, own))
	})
	dir := w.far.in("w", c.Name)
	project := w.far.contents(dir)
	others := func() (string, error) {
		_, err := untouched()
		return "", errors.Join(err, w.lists(other, second.Name), works(other, second, own+".api"), w.seesUp(at))
	}
	r.do("removed while its agent runs", true, func() (string, error) {
		if err := w.removeMachine(farHost); err != nil {
			return "", err
		}
		if w.inList(c.addr()) {
			return "", errors.New("its agent is still listed here")
		}
		if d := differ(project, w.far.contents(dir)); d != "" {
			return "", errors.New("the project changed: " + d)
		}
		return "", nil
	})
	r.do("the others whole", false, others)

	for i, after := range []time.Duration{100 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond} {
		r.do(fmt.Sprintf("cut %v into it", after), true, func() (string, error) {
			if err := w.addMachine(farHost, "far"); err != nil {
				return "", err
			}
			if i == 0 {
				again := c // its project folder is still there
				again.Name = "s02"
				if note, err := start(again); err != nil {
					return note, err
				}
			}
			return w.cutRemoval(after)
		})
		r.do("the others whole", false, others)
	}

	r.do("not reachable", true, func() (string, error) {
		if err := w.addMachine(farHost, "far"); err != nil {
			return "", err
		}
		w.far.cut(false)
		defer w.far.mend()
		said, err := w.askRemoval(farHost, "Remove here only")
		if err != nil {
			return "", err
		}
		w.picture("spaces unreachable")
		me := strings.TrimPrefix(mine, ".agentyard-")
		wipe := "~/" + mine + "/bin/agentyard space remove --for " + me
		if at := w.far.set.Dir + `\` + mine; w.far.set.There != "" {
			wipe = `"` + at + `\bin\agentyard.exe" space remove --for ` + me + ` && rmdir /s /q "` + at + `"`
		}
		if !strings.Contains(said, wipe) || !strings.Contains(said, "can't be reached") {
			return "", errors.New("the dialog says: " + tail(said, 900))
		}
		if err := w.click(want{Role: "button", Label: "Remove here only", In: removingDialog}); err != nil {
			return "", err
		}
		if err := errors.Join(w.until(time.Minute, "it off the list", func() (bool, string) { return !w.known(farHost), tail(w.texts(), 600) }), w.gone(want{Role: "dialog", Label: removingDialog}, 10*time.Second)); err != nil {
			return "", err
		}
		if t := w.texts(); !strings.Contains(t, "is still on it") {
			return "", errors.New("nothing says what stays there: " + tail(t, 600))
		}
		w.far.mend()
		if out, err := w.far.run("ls ~/@AY/space.json", ""); err != nil {
			return "", fmt.Errorf("its folder went all the same: %w %s", err, out)
		}
		do := w.far.run
		if w.far.set.There != "" { // for its own shell
			do = w.far.command
		}
		if out, err := do(wipe, ""); err != nil {
			return "", fmt.Errorf("the command it names: %w %s", err, out)
		}
		return wipe, w.nothingThere()
	})
	r.do("the others whole", false, others)
	r.do("the second user leaves", false, func() (string, error) {
		if out, err := w.ayIn(at, "host", "remove", farHost); err == nil || !strings.Contains(out, second.Name) {
			return "", fmt.Errorf("it doesn't ask first: %v %s", err, out)
		}
		out, err := w.ayIn(at, "host", "remove", farHost, "--yes")
		if err != nil {
			return "", fmt.Errorf("%w %s", err, out)
		}
		w.as(other, func() { err = w.nothingThere() })
		return tail(out, 600), err
	})
	r.do("the owner's as it was", false, untouched)
	r.do("nothing else left", false, func() (string, error) {
		out, err := w.far.run("ls -A ~ ~/Library/LaunchAgents ~/.config/systemd/user 2>/dev/null; true", "")
		if strings.Contains(out, ".agentyard-") || strings.Contains(out, strings.TrimPrefix(mine, ".agentyard-")) {
			err = errors.New("a trace of ours is there")
		}
		return strings.Join(strings.Fields(out), " "), err
	})
	t.Log("\n" + table([]row{r.row}))
}

// as has the far side's scripts mean another folder for ours meanwhile.
func (w *world) as(home string, do func()) {
	was := w.far.home
	w.far.home = home
	defer func() { w.far.home = was }()
	do()
}

// ayIn is a command of somebody else's agentyard on this computer.
func (w *world) ayIn(home string, args ...string) (string, error) {
	c := w.command(w.bin, args...)
	c.Env = append(c.Env, "AGENTYARD_HOME="+home, "SMOLVM_DATA_DIR="+filepath.Join(home, "vm"))
	c.WaitDelay = time.Second
	stop := time.AfterFunc(10*time.Minute, func() { _ = c.Process.Kill() })
	defer stop.Stop()
	out, err := c.CombinedOutput()
	return string(out), err
}

// installThere puts agentyard in a folder there, as a person who downloaded it
// has it: with the Linux build beside it on a Mac.
func (w *world) installThere(home string) error {
	out, err := w.far.run("uname -sm", "")
	f := strings.Fields(out)
	if err != nil || len(f) < 2 {
		return fmt.Errorf("uname: %w %s", err, out)
	}
	if w.far.set.There != "" {
		f = []string{"Windows", "x86_64"}
		if strings.Contains(out, "ARM64") {
			f[1] = "arm64"
		}
	}
	arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[f[1]]
	linux := filepath.Join(filepath.Dir(w.bin), "linux-"+arch, "agentyard")
	files := map[string]string{"agentyard": linux}
	if f[0] == "Darwin" {
		files = map[string]string{"agentyard": w.bin, "linux-" + arch + "/agentyard": linux}
	}
	if f[0] == "Windows" {
		files = map[string]string{"agentyard.exe": filepath.Join(filepath.Dir(w.bin), "windows-"+arch, "agentyard.exe"), "linux-" + arch + "/agentyard": linux}
	}
	for at, from := range files {
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		at = w.far.in(home, "bin", at)
		if err := w.far.put(at, string(b)); err != nil {
			return err
		}
		if _, err := w.far.run("chmod 755 "+quote(at), ""); err != nil {
			return err
		}
	}
	return nil
}

// workThere has an agent at work in a folder there, made by its command line:
// with the account's login in ~/.agentyard, else with an API key.
func (w *world) workThere(home string, c cell) error {
	w.pass.Store(true)
	defer w.pass.Store(false)
	dir := w.far.in("w", c.Name)
	if err := w.far.project(dir, c.Name); err != nil {
		return err
	}
	ay := farAy + " "
	var err error
	w.as(home, func() {
		do := func(script string) {
			if err != nil {
				return
			}
			out, rerr := w.far.run(script, "")
			if rerr != nil {
				err = fmt.Errorf("%s: %w %s", script, rerr, tail(out, 900))
			}
		}
		do(ay + "add " + quote(dir) + " --name " + c.Name + " --harness " + c.Harness + " --model " + c.Model + " --isolation none --no-detect")
		if home != ".agentyard" {
			do(`F=~/@AY/mesh.yaml; awk '{ print } $0 == "  ` + c.Name + `:" { print "    auth: {` + c.Harness + `: {mode: api_key, api_key: \"file:` + w.far.in("p", "key."+c.Harness) + `\"}}" }' $F > $F.new && mv $F.new $F`)
		}
		if up := ay + "up " + c.Name + " > ~/.tmp/up.log 2>&1"; w.far.set.There != "" { // Windows' sshd ends all that a command started with it
			at := strings.ReplaceAll(up, "@AY", home)
			go func() { _, _ = w.far.run(at, "") }()
			time.Sleep(time.Second)
		} else {
			do(up + " & sleep 1; true")
		}
		if err != nil {
			return
		}
		answered := map[int]bool{}
		err = w.until(6*time.Minute, c.Name+" at work there", func() (bool, string) {
			card, cerr := w.far.card(c.Name)
			if cerr == nil && card.State == "idle" {
				return true, ""
			}
			s, _ := w.far.screen(c.Name)
			for i, a := range w.about[c.Harness].Asks {
				if strings.Contains(s, a.Sees) && !answered[i] {
					answered[i] = true
					for _, k := range a.Keys {
						if w.far.set.There != "" {
							_, _ = w.far.do("type", home, c.Name, map[string]string{"Enter": "\r", "Escape": "\x1b", "Down": "\x1b[B"}[k])
							time.Sleep(time.Second)
							continue
						}
						_, _ = w.far.run(`R=~/@AY/runtime/bin/rex; [ -x "$R" ] || R=$(command -v rex); "$R" -S "unix://$HOME/@AY/rex/_server.sock" --autostart=false send-key -s `+quote(c.Name)+` `+strings.ToLower(k), "")
						time.Sleep(time.Second)
					}
				}
			}
			return false, fmt.Sprint(card.State, " ", card.StartError, " ", cerr, " ", tail(s, 400), w.far.read("~/.tmp/up.log"))
		})
	})
	return err
}

// lists checks that the agentyard in a folder there has this agent alone.
func (w *world) lists(home, name string) error {
	var err error
	w.as(home, func() {
		out, rerr := w.far.run(farAy+" list", "")
		if err = rerr; err != nil {
			return
		}
		for _, x := range []string{"s01", "second", "olga"} {
			if has := regexp.MustCompile(`(?m)\b` + x + `\b`).MatchString(out); has != (x == name) {
				err = errors.Join(err, fmt.Errorf("%s lists %s: %v\n%s", home, x, has, out))
			}
		}
	})
	return err
}

// seesUp: the second user's link is up.
func (w *world) seesUp(at string) error {
	return w.until(30*time.Second, "the second user's link", func() (bool, string) {
		out, err := w.ayIn(at, "status")
		return err == nil && regexp.MustCompile(`(?m)\b`+farHost+`\b.*\b(up|linked)\b`).MatchString(out), out
	})
}

// theirs is what's the owner's on the machine, but for what their running
// agentyard and agent write by themselves: each file of ~/.agentyard and of
// their login and settings, with its checksum, mode and time, and each process
// with its start. (TestSpacesApart looks at all of the account's files.)
func (w *world) theirs() (map[string]string, error) {
	var put []string
	for _, d := range []string{"home", "theirs"} {
		root := filepath.Join("testdata", "logins", harness.DefaultName(), d)
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(root, p)
				put = append(put, quote(filepath.ToSlash(rel)))
			}
			return nil
		})
	}
	out, err := w.far.run(`cd ~ && { printf '%s\n' `+strings.Join(put, " ")+`; find .agentyard \( -path .agentyard/state -o -path .agentyard/rex -o -path .agentyard/tools \) -prune -o -type f ! -name '*.log' ! -name '*.db*' -print | sort; } | while read -r f; do echo "file $f|$(cksum < "$f") $(ls -ln "$f" | tr -s ' ' | cut -d' ' -f1-8)"; done
ps -axww -o pid=,lstart=,command= | grep -F "$HOME/.agentyard/" | grep -v "grep\|/bin/sh -c\|base64" | while read -r p rest; do echo "process $p|$rest"; done
echo "version|$(~/.agentyard/bin/agentyard version)"`, "")
	m := map[string]string{}
	for l := range strings.Lines(out) {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "|"); ok {
			m[k] = v
		}
	}
	if w.far.set.There != "" && err == nil {
		var ps []proc
		ps, err = w.far.procs("all")
		for _, p := range ps {
			if strings.Contains(p.Command, `\.agentyard\`) {
				m[fmt.Sprintf("process %d", p.PID)] = p.Start + " " + p.Command
			}
		}
	}
	if err == nil && len(m) < 8 {
		err = errors.New("too little is seen of it: " + out)
	}
	return m, err
}

// cutRemoval removes the machine, has the network go a while into it, and
// finishes once it's back.
func (w *world) cutRemoval(after time.Duration) (string, error) {
	if _, err := w.askRemoval(farHost, "Delete it all"); err != nil {
		return "", err
	}
	if err := w.click(want{Role: "button", Label: "Delete it all", In: removingDialog}); err != nil {
		return "", err
	}
	time.Sleep(after)
	n := w.far.cut(false)
	defer w.far.mend()
	again, said, done := want{Role: "button", Label: "Try again", In: removingDialog}, "", false
	if err := w.until(2*time.Minute, "a word of it", func() (bool, string) {
		said = tail(w.texts(), 700)
		done = !w.known(farHost)
		return done || w.has(again), said
	}); err != nil {
		return "", err
	}
	w.picture(fmt.Sprintf("spaces cut %v", after))
	w.far.mend()
	if done {
		return fmt.Sprintf("%d connections cut; it was done by then", n), w.nothingThere()
	}
	if err := w.click(again); err != nil {
		return said, err
	}
	if w.has(want{Role: "button", Label: "Delete it all", In: removingDialog}) {
		if err := w.click(want{Role: "button", Label: "Delete it all", In: removingDialog}); err != nil {
			return said, err
		}
	}
	if err := w.until(3*time.Minute, "it removed", func() (bool, string) { return !w.known(farHost), tail(w.texts(), 900) }); err != nil {
		return said, err
	}
	return fmt.Sprintf("%d connections cut; it said: %s; finished after", n, said), w.nothingThere()
}

// shared are the files of the account that no setting keeps a harness from:
// skills for every harness; a folder of OpenCode's that it takes for the
// project's, as for one below the home folder it is; and what holds nothing of
// anybody's: Rex's and Copilot's ids of the machine, and Claude's cache. And
// agy's settings, which agentyard itself reads again and again on Linux to say
// in its forms whether the owner has a login (they name the kind; the key isn't
// there, so it keeps looking).
var shared = regexp.MustCompile(`^\./(\.gemini/antigravity-cli/settings\.json$|\.agents/|\.opencode/|\.local/state/(rex|gh)/|Library/Application Support/Microsoft/DeveloperTools/|\.cache/Microsoft/DeveloperTools/|(Library/Caches|\.cache)/claude-cli-nodejs/)`)

// TestSpacesApart is an agent of each harness, without isolation, on an
// account whose owner uses every one of them, with logins, settings, hooks and
// servers of their own: which of the owner's files ours read (the times say
// so), and what it leaves outside our folder.
func TestSpacesApart(t *testing.T) {
	target := os.Getenv("AGENTYARD_MATRIX_FAR")
	if target == "" {
		t.Skip("AGENTYARD_MATRIX_FAR isn't set")
	}
	var cells []cell
	only := strings.Fields(os.Getenv("AGENTYARD_MATRIX_ONLY"))
	for i, h := range harness.Names() {
		if len(only) == 0 || slices.Contains(only, h) {
			cells = append(cells, cell{Name: fmt.Sprintf("p%02d", i+1), Harness: h, Isolation: "none", Login: "forward", Host: farHost})
		}
	}
	w := farWorld(t, target, cells)
	if w == nil {
		return
	}
	r := &ran{w: w, row: row{cell: cell{Name: "machine", Host: farHost}}}
	r.do("add the machine", true, func() (string, error) {
		// The owner's keys are others than ours, to tell the two apart.
		errs := []error{w.far.logins()}
		for _, h := range harness.Names() {
			at := filepath.Join("testdata", "logins", h)
			errs = append(errs, w.far.files(filepath.Join(at, "home"), w.about[h].API, true), w.far.files(filepath.Join(at, "theirs"), "", true))
		}
		return "", errors.Join(append(errs, w.addMachine(farHost, "far"))...)
	})
	if r.bad {
		t.FailNow()
	}
	rows := []row{}
	for _, c := range cells {
		c.Model = w.about[c.Harness].Model
		e := &ran{w: w, row: row{cell: c}}
		had := map[string]string{}
		e.do("start", true, func() (string, error) {
			w.pass.Store(true)
			defer w.pass.Store(false)
			w.logins(c.Harness)
			if err := w.standsIn(c); err != nil {
				return "", err
			}
			var err error
			if had, err = w.aged(); err != nil {
				return "", err
			}
			return "", w.start(c)
		})
		if why := w.about[c.Harness].SilentOn; why != goos || w.far.set.SSH != "" {
			e.do("hello", false, func() (string, error) {
				from := w.logAt()
				note, err := w.hello(c)
				l := w.askedModel(from, " key=")
				if err == nil && field(l, "key") != c.Harness {
					err = errors.New("the provider wasn't asked with this computer's login: " + l)
				}
				return note, err
			})
		}
		e.do("the owner's files", false, func() (string, error) {
			now, err := w.aged()
			var read, wrote []string
			for f, was := range had {
				is, there := now[f]
				sum, _, _ := strings.Cut(is, " ")
				wasSum, _, _ := strings.Cut(was, " ")
				switch {
				case !there || sum != wasSum:
					wrote = append(wrote, f+" changed")
				case strings.HasSuffix(is, " read"):
					read = append(read, f)
				}
			}
			for f := range now {
				if _, was := had[f]; !was {
					wrote = append(wrote, f+" is new")
				}
			}
			slices.Sort(read)
			slices.Sort(wrote)
			if out, _ := w.far.run("cat ~/hooked", ""); out != "" {
				err = errors.Join(err, errors.New("something of the owner's ran: "+out))
			}
			note := fmt.Sprintf("%d; read: %s; left: %s", len(had), strings.Join(read, ", "), strings.Join(wrote, ", "))
			if len(had) < 10 {
				err = errors.Join(err, errors.New("too few are seen"))
			}
			for _, f := range read {
				if !shared.MatchString(f) {
					err = errors.Join(err, errors.New("it read "+f))
				}
			}
			for _, f := range wrote {
				if !shared.MatchString(f) {
					err = errors.Join(err, errors.New("it left "+f))
				}
			}
			return note, err
		})
		e.do("remove", false, func() (string, error) { return "", w.remove(c, w.far.in("w", c.Name)) })
		rows = append(rows, e.row)
	}
	r.do("remove the machine", false, func() (string, error) { return "", w.removeMachine(farHost) })
	t.Log("\n" + table(append(rows, r.row)))
}

// aged is each file of the account's own in the home there: its checksum,
// and "read" if anything has read it since the last call, by the time of its
// last access, which this then sets back.
func (w *world) aged() (map[string]string, error) {
	// The checksum is read first of all and last, so the time is taken before
	// it. What a shell, git and a test's own stand-ins read is no harness's.
	out, err := w.far.run(`cd ~ && at() { stat -c %X "$1" 2>/dev/null || stat -f %a "$1"; }
find . \( -name '.agentyard*' -o -path ./w -o -path ./p -o -path ./b -o -path ./.tmp -o -path ./.run -o -path ./hooked \) -prune -o -type f -print | grep -vE '^./[.](profile|zshenv|bash_profile|gitconfig)$|/fish/' | while read -r f; do
	r=read; [ "$(at "$f")" -lt 1600000000 ] && r=unread
	touch -a -t 202001010000 "$f"
	echo "$f|$(cksum < "$f" | tr ' ' -) $r"
	[ "$(at "$f")" -lt 1600000000 ] && echo "$f: its disk keeps no times of access" >&2 && exit 1
	touch -a -t 202001010000 "$f"
done`, "")
	m := map[string]string{}
	for l := range strings.Lines(out) {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "|"); ok {
			m[k] = v
		}
	}
	return m, err
}
