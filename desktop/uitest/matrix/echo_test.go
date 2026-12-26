package matrix

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// The monkey (uitest/monkey's TestReal) types into the app's terminals, and
// its strings and keys add up to lines that nobody chose. A shell or a harness
// there would run them as the account, which may be somebody's server. So in
// its world this test binary stands in for both: it shows each line again and
// runs nothing.

// forMonkey is how many agents TestHold is to have in that world; 0 when it
// isn't asked for it.
func forMonkey() int {
	return map[string]int{"agents": 2, "one": 1}[os.Getenv("AGENTYARD_MATRIX_HOLD")]
}

// echoing beside a program says that it's the stand-in; it holds the version
// that it says it is.
const echoing = ".echoes"

// onlyEchoes is the stand-in for the account's shell.
const onlyEchoes = "only-echoes"

// heldText is what <dir>/held says once it's proven that every terminal
// only echoes. uitest/monkey's TestReal looks for it.
const heldText = "its terminals only echo\n"

// echoes is that stand-in, if this process is one.
func echoes() (version string, is bool) {
	at := []string{os.Args[0]}
	if self, err := os.Executable(); err == nil {
		at = append(at, self)
		if real, err := filepath.EvalSymlinks(self); err == nil {
			at = append(at, real)
		}
	}
	for _, p := range at {
		if b, err := os.ReadFile(p + echoing); err == nil {
			return strings.TrimSpace(string(b)), true
		}
	}
	return "", false
}

func echo(version string, args []string) int {
	if slices.Contains(args, "--version") {
		fmt.Println(version)
		return 0
	}
	if i, err := os.Stdin.Stat(); err != nil || i.Mode()&fs.ModeCharDevice == 0 {
		return 1 // asked for something, not in a window
	}
	signal.Ignore(os.Interrupt, syscall.SIGQUIT)
	started(args)
	fmt.Println("This only shows again what you type.")
	in := bufio.NewReader(os.Stdin)
	for {
		l, err := in.ReadString('\n')
		fmt.Print(l)
		if err != nil {
			return 0
		}
	}
}

// started has agentyard told that a session began, as the default harness
// does, by the hook in the settings it's given. That hook is agentyard's own
// command, and the only one that the stand-in runs.
func started(args []string) {
	i := slices.Index(args, "--settings")
	if i < 0 || i+1 >= len(args) {
		return
	}
	b := []byte(args[i+1])
	if !strings.HasPrefix(strings.TrimSpace(args[i+1]), "{") {
		b, _ = os.ReadFile(args[i+1])
	}
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	_ = json.Unmarshal(b, &s)
	dir, _ := os.Getwd()
	said, _ := json.Marshal(map[string]string{"hook_event_name": "SessionStart", "source": "startup", "session_id": "echoes", "cwd": dir})
	for _, g := range s.Hooks["SessionStart"] {
		for _, h := range g.Hooks {
			c := exec.Command("/bin/sh", "-c", h.Command)
			if isWindows {
				c = exec.Command("cmd.exe", "/c", h.Command)
			}
			c.Stdin = strings.NewReader(string(said))
			_ = c.Run()
		}
	}
}

// echoOnly puts the stand-in in the PATH's first folder, for every harness
// and, on Windows, for PowerShell. Elsewhere Rex starts the account's own
// shell whatever SHELL says, and the start files of the test's home
// (echoShell) have it become the stand-in.
func (w *world) echoOnly() {
	self, err := os.Executable()
	if err != nil {
		w.t.Fatal(err)
	}
	put := func(name, version string) {
		at := w.in("b", exe(name))
		_ = os.Remove(at)
		if err := copyFile(self, at); err != nil {
			w.t.Fatal(err)
		}
		w.put(at+echoing, version)
	}
	put(onlyEchoes, "1.0.0")
	if isWindows {
		put("pwsh", "7.5.0")
	}
	for _, n := range harness.Names() {
		a, _ := harness.Get(n)
		version := "99.0.0"
		if ins, err := a.Install(harness.InstallInput{}); err == nil && ins.Host != nil && ins.Host.Version != "" {
			version = ins.Host.Version
		}
		put(a.Info().Binary, version)
	}
}

// echoShell ends a shell's start file: a shell with a terminal, in which
// somebody would type, becomes the stand-in.
func (w *world) echoShell(file string) string {
	if forMonkey() == 0 {
		return ""
	}
	at := w.in("b", exe(onlyEchoes))
	if strings.HasSuffix(file, ".fish") {
		return "\nstatus is-interactive; and isatty stdin; and exec '" + at + "'\n"
	}
	return "\ncase $- in *i*) [ -t 0 ] && exec '" + at + "';; esac\n"
}

// notEchoing is every process in the agents' windows that isn't the stand-in
// or agentyard, which starts it.
func (w *world) notEchoing(agents ...string) (bad map[int]string, windows int, err error) {
	ps, err := procs()
	if err != nil {
		return nil, 0, err
	}
	in := map[int]bool{}
	for _, a := range agents {
		for pid := range w.inRex(a) {
			in[pid] = true
		}
	}
	windows = len(in)
	for more := true; more; {
		more = false
		for _, p := range ps {
			if in[p.Parent] && !in[p.PID] {
				in[p.PID], more = true, true
			}
		}
	}
	bad = map[int]string{}
	for _, p := range ps {
		if in[p.PID] && !w.standIn(programOf(p.PID, p.Command)) {
			bad[p.PID] = p.Command
		}
	}
	return bad, windows, nil
}

// standIn says that the program at is the stand-in or agentyard, also by a
// link in agentyard's folder of programs.
func (w *world) standIn(at string) bool {
	if to, err := filepath.EvalSymlinks(at); err == nil {
		at = to
	}
	if at == w.bin {
		return true
	}
	bin, err := filepath.EvalSymlinks(w.in("b"))
	return err == nil && filepath.Dir(at) == bin && exists(at+echoing)
}

// proven fails unless a shell and the harnesses in the app's windows are the
// stand-in and, on Linux, nothing here can write to the account's own home.
func (w *world) proven(agents ...string) error {
	closed, err := confinedNow()
	if err != nil {
		return err
	}
	if len(closed) > 0 { // in the log, for whoever reads it afterwards
		w.t.Logf("confined: a file can't be made in %s (each tried, each refused)", strings.Join(closed, ", "))
	}
	if err := w.show(agents[0]); err != nil {
		return err
	}
	if err := w.newShell(cell{Name: agents[0]}, 2); err != nil {
		return err
	}
	windows := 0
	err = w.until(20*time.Second, "only the stand-in in every window", func() (bool, string) {
		bad, n, err := w.notEchoing(agents...)
		windows = n
		return err == nil && len(bad) == 0 && n > len(agents), fmt.Sprintf("%d windows, %v, and running there: %v", n, err, bad)
	})
	if err == nil {
		w.t.Logf("only the stand-in runs in the %d windows", windows)
	}
	return err
}

// mustNotWrite tries to make a file in each folder and fails if it can.
func mustNotWrite(dirs ...string) error {
	for _, d := range dirs {
		f, err := os.CreateTemp(d, "agentyard-matrix-*")
		if err == nil {
			f.Close()
			return errors.Join(fmt.Errorf("a program of this test can write to %s", d), os.Remove(f.Name()))
		}
		if !errors.Is(err, fs.ErrPermission) {
			return err
		}
	}
	return nil
}

// ownHome is the account's own home, whatever HOME says.
func ownHome() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func TestWritesAreFound(t *testing.T) {
	d := t.TempDir()
	if err := mustNotWrite(d); err == nil {
		t.Error("a folder that can be written to passes as closed")
	}
	if left, _ := os.ReadDir(d); len(left) > 0 {
		t.Errorf("the try is left there: %v", left)
	}
}

func TestStandInIsKnown(t *testing.T) {
	d := t.TempDir()
	w := &world{t: t, dir: d, bin: filepath.Join(d, "agentyard")}
	w.put(w.in("b", "claude"), "")
	w.put(w.in("b", "other"), "")
	w.put(w.in("b", "claude")+echoing, "1.0.0")
	for at, want := range map[string]bool{w.bin: true, w.in("b", "claude"): true, w.in("b", "other"): false, "/bin/bash": false, "bash": false} {
		if got := w.standIn(at); got != want {
			t.Errorf("%s is the stand-in: %v", at, got)
		}
	}
}
