package matrix

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
)

// winFar runs one ssh or scp command of agentyard's as a Windows machine's
// sshd does, on this computer, in the throwaway home s.Dir: through cmd.exe,
// started in the home. What passes goes through this process, so that a
// network that's dead (hangFile) can be had too: nothing passes, and nobody
// is told.
func winFar(s sshSettings, beside string, scp bool, args []string) int {
	no := func(err error) int { fmt.Fprintln(os.Stderr, "matrix ssh:", err); return 255 }
	if !filepath.IsAbs(s.Dir) || filepath.Base(s.Dir) != "matrix-far" || filepath.Dir(s.Dir) != filepath.Dir(beside) {
		return no(fmt.Errorf("%s isn't this test's throwaway home", s.Dir))
	}
	if scp { // … -- file far:path
		from, to := args[len(args)-2], ""
		if h, p, ok := strings.Cut(args[len(args)-1], ":"); ok && h == s.Target && filepath.IsLocal(p) {
			to = filepath.Join(s.Dir, p)
		}
		if to == "" {
			return no(errors.New("that isn't in the throwaway home"))
		}
		if err := copyFile(from, to); err != nil {
			return no(err)
		}
		return 0
	}
	_, target, command, forwards, noCommand, err := parseSSH(args)
	switch {
	case err != nil:
		return no(err)
	case target != s.Target || noCommand || len(forwards) > 0 || command == "":
		return no(errors.New("not something this machine is asked"))
	}
	if exists(filepath.Join(beside, cutFile)) {
		return no(errors.New("connect to host far port 22: Network is unreachable"))
	}
	dead := func() bool {
		b, err := os.ReadFile(filepath.Join(beside, hangFile))
		return err == nil && (string(b) == "all" || strings.Contains(command, string(b)))
	}
	if dead() {
		time.Sleep(10 * time.Second) // agentyard's ConnectTimeout
		return no(errors.New("connect to host far port 22: Connection timed out"))
	}
	var hung atomic.Bool
	go func() {
		for !hung.Load() {
			hung.Store(dead())
			time.Sleep(50 * time.Millisecond)
		}
	}()
	if c, ok := strings.CutPrefix(command, coded); ok {
		command = unb64(c)
	}
	if v, ok := strings.CutPrefix(command, verb); ok {
		if err := thereDo(s, v); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	cmd, err := thereCommand(s, command)
	if err != nil {
		return no(err)
	}
	if s.There != "" {
		quietly(cmd)
		if script := cmd.Args[len(cmd.Args)-1]; strings.HasSuffix(script, ".sh") {
			defer os.Remove(filepath.FromSlash(script))
		}
	}
	cmd.Dir = s.Dir
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	bad, err3 := cmd.StderrPipe()
	if err := errors.Join(err1, err2, err3, cmd.Start()); err != nil {
		return no(err)
	}
	pass := func(to io.Writer, from io.Reader) {
		b := make([]byte, 64<<10)
		for {
			n, err := from.Read(b)
			if hung.Load() {
				select {}
			}
			if n > 0 {
				if _, err := to.Write(b[:n]); err != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go func() { pass(in, os.Stdin); in.Close() }()
	ends := make(chan bool, 2)
	go func() { pass(os.Stdout, out); ends <- true }()
	go func() { pass(os.Stderr, bad); ends <- true }()
	<-ends
	<-ends
	err = cmd.Wait()
	if hung.Load() {
		select {}
	}
	if e, ok := errors.AsType[*exec.ExitError](err); ok {
		return e.ExitCode()
	} else if err != nil {
		return no(err)
	}
	return 0
}

// hangFile, beside the stand-in ssh, is a network that's dead, for the
// connections whose command has its text in it, or for "all".
const hangFile = "ssh.hang"

// winFarEnv is what a login there starts with: nothing of this computer's
// agentyard, and the throwaway home for all that Windows keeps in one.
func winFarEnv(s sshSettings) []string {
	local := filepath.Join(s.Dir, "AppData", "Local")
	e := map[string]string{"USERPROFILE": s.Dir, "HOMEDRIVE": filepath.VolumeName(s.Dir), "HOMEPATH": s.Dir[len(filepath.VolumeName(s.Dir)):],
		"APPDATA": filepath.Join(s.Dir, "AppData", "Roaming"), "LOCALAPPDATA": local, "TEMP": filepath.Join(local, "Temp"), "TMP": filepath.Join(local, "Temp"), "PATH": systemPath, "USERNAME": os.Getenv("USERNAME")}
	for _, k := range []string{"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "OS"} {
		e[k] = os.Getenv(k)
	}
	for k, v := range s.Env {
		e[k] = v
	}
	if s.There != "" {
		e["PATH"] = filepath.Join(filepath.Dir(s.There), "off") + ";" + e["PATH"]
	}
	var out []string
	for k, v := range e {
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// winReach makes this computer the other machine too, with a home of its own.
func (w *world) winReach() {
	dir := w.in("matrix-far")
	if err := removeAll(dir); err != nil {
		w.t.Fatal(err)
	}
	for _, d := range []string{"AppData/Local/Temp", "AppData/Roaming"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o700); err != nil {
			w.t.Fatal(err)
		}
	}
	w.mendWin()
	w.far = &far{w: w, win: true, seen: map[string]map[string]string{}, set: sshSettings{Target: "far", Dir: dir, Env: w.providers()}}
	if err := w.far.named(); err != nil {
		w.t.Fatal(err)
	}
	b, err := json.Marshal(w.far.set)
	if err != nil {
		w.t.Fatal(err)
	}
	w.put(w.in("b", "ssh.json"), string(b))
	git, _ := os.ReadFile(w.in("h", ".gitconfig"))
	w.put(filepath.Join(dir, ".gitconfig"), string(git))
	for _, h := range harness.Names() {
		base := filepath.Join("testdata", "logins", h, "base")
		if exists(base) {
			if err := putFiles(base, dir, "", true); err != nil {
				w.t.Fatal(err)
			}
		}
	}
}

// hang has the connections there dead for so long: all, or the one of its
// terminals (" pipe "). Whatever stands before the real sshd reads ~/hang
// there.
func (f *far) hang(what string, long time.Duration) error {
	if f.win {
		f.w.put(f.w.in("b", hangFile), what)
		time.AfterFunc(long, f.w.mendWin)
		time.Sleep(200 * time.Millisecond)
		return nil
	}
	if what != "all" {
		what = "last"
	}
	_, err := f.run(fmt.Sprintf("echo %s %d > ~/hang", what, int(long.Seconds())), "")
	time.Sleep(1100 * time.Millisecond)
	return err
}

func (w *world) mendWin() {
	_ = os.Remove(w.in("b", cutFile))
	_ = os.Remove(w.in("b", hangFile))
}

// winEnd ends the agentyard there.
func (f *far) winEnd() {
	f.w.mendWin()
	bin := filepath.Join(f.set.Dir, f.home, "bin", "agentyard.exe")
	if exists(bin) {
		c := exec.Command(bin, "down")
		c.Env, c.Dir, c.WaitDelay = winFarEnv(f.set), f.set.Dir, time.Second
		if out, err := c.CombinedOutput(); err != nil {
			f.w.t.Errorf("agentyard down there: %v %s", err, out)
		}
	}
	if err := f.w.until(20*time.Second, "nothing left running there", func() (bool, string) {
		err := removeAll(f.set.Dir) // Windows keeps a running program's file
		return err == nil, fmt.Sprint(err)
	}); err != nil {
		f.w.t.Error(err)
	}
}

// TestFarTerminal is the terminal of an agent on another machine as its
// network goes: dead for it alone, dead for all that goes there, and cut. It
// comes back by itself on the same session, and what was typed meanwhile
// isn't lost without a word. On Windows, where each connection is an ssh's
// own; the other machine is this computer, in a home of its own, or
// TestRemote's $AGENTYARD_MATRIX_FAR, by the real ssh.
func TestFarTerminal(t *testing.T) {
	if !isWindows {
		t.Skip("elsewhere TestRemoteEdges does it, against a Linux machine or a Mac")
	}
	c := cell{Name: "e01", Harness: harness.DefaultName(), Isolation: "none", Login: "api_key", Host: farHost}
	w := newWorld(t, []string{c.addr()})
	if target := os.Getenv("AGENTYARD_MATRIX_FAR"); target == "" {
		w.winReach()
	} else if err := errors.Join(w.reach(target), w.far.furnish()); err != nil {
		t.Fatal(err)
	}
	w.open()
	r := &ran{w: w, row: row{cell: cell{Name: "machine", Host: farHost}}}
	r.do("add the machine", true, func() (string, error) { return "", w.addMachine(farHost, "far") })
	if r.bad {
		t.FailNow()
	}
	e := &ran{w: w, row: row{cell: c}}
	e.do("start", true, func() (string, error) { return "", w.start(c) })
	if e.bad {
		t.FailNow()
	}
	e.do("hello", true, func() (string, error) { return w.hello(c) })
	e.do("shells", true, func() (string, error) {
		start := time.Now()
		for _, n := range []int{2, 3, 4} {
			if !w.far.win { // its Rex isn't to be asked from here
				n = 0
			}
			if err := w.newShell(c, n); err != nil {
				return "", err
			}
		}
		took := time.Since(start)
		n, err := w.sshes(" pipe ")
		if err == nil && n != 1 {
			err = fmt.Errorf("%d ssh carry its terminals", n)
		}
		return fmt.Sprintf("3 more in %s, all over %d ssh", took.Round(10*time.Millisecond), n), err
	})
	e.do("back to its window", true, func() (string, error) {
		nodes, err := w.c.Tree()
		for _, n := range nodes {
			if n.Role == "tab" {
				return n.Label, w.click(want{Role: "tab", Label: n.Label})
			}
		}
		return "", errors.Join(err, errors.New("it has no tabs"))
	})
	const lost, unsent = "Lost the connection to this window", "you typed may not have arrived"
	const dead = 30 * time.Second // ssh itself would notice after 45 s
	for _, x := range []struct{ what, hang string }{{"its terminals' connection dies", " pipe "}, {"the network dies", "all"}} {
		e.do(x.what, false, func() (string, error) {
			defer w.mendWin()
			if err := w.far.hang(x.hang, dead); err != nil {
				return "", err
			}
			start := time.Now()
			if err := w.types(c.addr(), "abc"); err != nil {
				return "", err
			}
			if err := w.until(dead, "a word of it", func() (bool, string) { return strings.Contains(w.texts(), lost), w.said() }); err != nil {
				return "", err
			}
			told := time.Since(start)
			start = start.Add(dead)
			time.Sleep(time.Until(start))
			if err := w.until(time.Minute, "its terminal back", func() (bool, string) { t := w.texts(); return strings.Contains(t, unsent), w.said() }); err != nil {
				return "", err
			}
			back := time.Since(start)
			note := fmt.Sprintf("said after %s, back %s after the network, and it said: %s", told.Round(100*time.Millisecond), back.Round(100*time.Millisecond), w.said())
			if err := w.click(want{Role: "button", Label: "Type them again"}); err != nil {
				return note, err
			}
			if err := w.until(10*time.Second, "the keys there", func() (bool, string) {
				s, err := w.screenOf(c)
				return strings.Contains(s, "abc") && !strings.Contains(s, "abcabc"), fmt.Sprint(tail(s, 300), err)
			}); err != nil {
				return note, err
			}
			return note, w.types(c.addr(), "", "Backspace", "Backspace", "Backspace")
		})
		e.do("hello after "+x.what, false, func() (string, error) { return w.hello(c) })
	}
	e.do("cut", false, func() (string, error) {
		defer w.mendWin()
		n := w.far.cut(false)
		if err := w.until(time.Minute, "a word of it", func() (bool, string) { return strings.Contains(w.texts(), lost), w.said() }); err != nil {
			return "", err
		}
		time.Sleep(20 * time.Second) // its tries are far apart by now
		w.mendWin()
		start := time.Now()
		err := w.until(time.Minute, "its terminal back", func() (bool, string) { return !strings.Contains(w.texts(), lost), w.said() })
		return fmt.Sprintf("%d connections cut; back %s after the network", n, time.Since(start).Round(100*time.Millisecond)), err
	})
	e.do("hello after it", false, func() (string, error) { return w.hello(c) })
	r.do("remove the machine", false, func() (string, error) { return "", w.removeMachine(farHost) })
	t.Log("\n" + table([]row{r.row}) + "\n" + table([]row{e.row}))
}

// sshes is how many stand-in ssh run with text in their command.
func (w *world) sshes(text string) (int, error) {
	all, err := procs()
	n := 0
	for _, p := range all {
		if strings.Contains(p.Command, text) && strings.Contains(p.Command, "BatchMode=yes") {
			n++
		}
	}
	return n, err
}
