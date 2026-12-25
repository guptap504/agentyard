package matrix

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Windows machine used from another computer ($AGENTYARD_MATRIX_FAR_THERE).
// This test binary is there too, as b\ssh.exe beside the throwaway home
// matrix-far, and the real sshd runs nothing but it: it takes the place of
// that sshd's shell and starts each command as winFar does, in that home. The
// folder both are in is made and named by hand, and nothing is written outside.
//
// There is no USERPROFILE that keeps a program from asking Windows itself for
// the account's folders, its registry or its Credential Manager: agentyard's
// end-to-end build doesn't (internal/creds), and thereFrom says no when a
// folder isn't in the home.

// How a command is told apart there.
const (
	coded = "b64:"    // the command that follows, in base64: no shell on the way reads it
	inSh  = "sh64:"   // a sh script, for Git's sh
	verb  = "matrix:" // one of thereDo's
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func unb64(s string) string {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	return string(b)
}

// thereLine is what the real ssh is given in place of command.
func (s sshSettings) thereLine(command string) string {
	return s.There + " -T -- " + s.Target + " " + coded + b64(command)
}

var winHome = regexp.MustCompile(`^[A-Za-z]:\\(?:[A-Za-z0-9._~-]+\\)+ay-win\\matrix-far$`)

// confinedWin says why the machine can't be used so, "" if it can.
func (s sshSettings) confinedWin() string {
	switch {
	case !winHome.MatchString(s.Dir) || strings.Contains(s.Dir, ".."):
		return "it isn't …\\ay-win\\matrix-far"
	case s.There != strings.TrimSuffix(s.Dir, "matrix-far")+`b\ssh.exe`:
		return "the test's own program there isn't beside it"
	}
	return ""
}

// setThere takes the settings of this run, on the machine: ssh.exe setup.
func setThere(self string) error {
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	if err != nil {
		return err
	}
	var s sshSettings
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	beside := filepath.Dir(self)
	if filepath.Base(beside) != "b" || filepath.Base(s.Dir) != "matrix-far" || filepath.Dir(s.Dir) != filepath.Dir(beside) || s.SSH != "" {
		return fmt.Errorf("%s isn't beside %s", s.Dir, self)
	}
	if exists(s.Dir) {
		return errors.New(s.Dir + " is there already: an earlier run didn't end")
	}
	for _, d := range []string{"AppData/Local/Temp", "AppData/Roaming", ".tmp", "p"} {
		if err := os.MkdirAll(filepath.Join(s.Dir, filepath.FromSlash(d)), 0o700); err != nil {
			return err
		}
	}
	// Windows' own bash.exe is the user's WSL: whatever asks for one gets a no.
	off := filepath.Join(beside, "off")
	if err := errors.Join(removeAll(off), os.MkdirAll(off, 0o700)); err != nil {
		return err
	}
	for _, name := range []string{"bash.exe", "wsl.exe"} {
		if err := os.Link(self, filepath.Join(off, name)); err != nil {
			return err
		}
	}
	if err := noWSL(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(beside, "ssh.json"), b, 0o600)
}

// noteCall keeps that a program asked for Windows' bash or wsl by its bare
// name, which would have started the user's WSL. thereEnd fails for it.
func noteCall(name string, args []string) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(self), "calls.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	by := ""
	if all, err := procs(); err == nil {
		for _, p := range all {
			if p.PID == os.Getppid() {
				by = p.Command
			}
		}
	}
	fmt.Fprintf(f, "%s %.200q, by %.300s\n", name, args, by)
}

// noWSL fails while the user's WSL runs: nothing here may start it, and when
// they use it the test isn't to be there.
func noWSL() error {
	c := exec.Command("powershell", "-NoProfile", "-Command", "(Get-Process vmmemWSL, wslhost -ErrorAction SilentlyContinue).Name; 'looked'")
	quietly(c)
	out, err := c.Output()
	if err != nil || strings.TrimSpace(string(out)) != "looked" {
		return fmt.Errorf("WSL runs there: %s %v", strings.Join(strings.Fields(string(out)), " "), err)
	}
	return nil
}

// shims are what the scripts want and the small Git for Windows hasn't.
const shims = "cksum() { b2sum \"$@\"; }\nchmod() { :; }\nbash() { sh \"$@\"; }\nsleep() { :; }\n"

// gitSh is Git's sh, with its programs' folders.
func gitSh() (sh string, path []string, err error) {
	for dir := gitPath(); ; dir = filepath.Dir(dir) {
		if at := filepath.Join(dir, "usr", "bin", "sh.exe"); exists(at) {
			return at, []string{filepath.Join(dir, "usr", "bin"), filepath.Join(dir, "mingw64", "bin")}, nil
		}
		if dir == filepath.Dir(dir) {
			return "", nil, errors.New("no sh.exe with the Git at " + gitPath())
		}
	}
}

// thereCommand is what runs command there: Windows' own shell, or for a script
// of the test's, Git's sh.
func thereCommand(s sshSettings, command string) (*exec.Cmd, error) {
	if script, ok := strings.CutPrefix(command, inSh); ok {
		sh, path, err := gitSh()
		if err != nil {
			return nil, err
		}
		f, err := os.CreateTemp(filepath.Dir(s.There), "*.sh") // its command line would be too long
		if err != nil {
			return nil, err
		}
		_, werr := f.WriteString(shims + unb64(script))
		if err := errors.Join(werr, f.Close()); err != nil {
			return nil, err
		}
		cmd := exec.Command(sh, filepath.ToSlash(f.Name()))
		cmd.Env = append(winFarEnv(s), "HOME="+s.Dir, "PATH="+strings.Join(append(path, systemPath), ";"))
		quietly(cmd)
		return cmd, nil
	}
	cmd := exec.Command("cmd.exe")
	asSshd(cmd, command)
	cmd.Env = winFarEnv(s)
	return cmd, nil
}

// thereDo is the test's own looks and touches there that no script can do.
func thereDo(s sshSettings, what string) error {
	var args []string
	if err := json.Unmarshal([]byte(unb64(what)), &args); err != nil || len(args) == 0 {
		return errors.New("not one of the test's commands")
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch args[0] {
	case "dry":
		return thereFrom(s)
	case "memory":
		if err := noWSL(); err != nil {
			return err
		}
		c := exec.Command("powershell", "-NoProfile", "-Command", "[int]((Get-CimInstance Win32_OperatingSystem).FreePhysicalMemory / 1024)")
		quietly(c)
		out, err := c.Output()
		fmt.Print(string(out))
		return err
	case "of": // home, session, those known already
		return printJSON(thereOf(s, arg(1), arg(2), arg(3)))
	case "all":
		return printJSON(under(s.Dir))
	case "screen":
		t, err := screenAt(filepath.Join(s.Dir, arg(1)), arg(2))
		fmt.Print(t)
		return err
	case "type": // home, session, text
		ctx, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		r := rexAt(filepath.Join(s.Dir, arg(1)))
		id, ok, err := r.FindSession(ctx, arg(2))
		if err != nil || !ok {
			return errors.Join(err, errors.New("no Rex session "+arg(2)))
		}
		wins, err := r.Layout(ctx, id)
		if err != nil || len(wins) == 0 || len(wins[0].Blocks) == 0 {
			return errors.Join(err, errors.New("no window in its Rex session"))
		}
		return r.Write(ctx, wins[0].Blocks[0], arg(3))
	case "end":
		return thereEnd(s)
	}
	return errors.New("the test has no command " + args[0] + " there")
}

func printJSON(v any, err error) error {
	if err != nil {
		return err
	}
	b, err := json.Marshal(v)
	fmt.Println(string(b))
	return err
}

// thereFrom prints where programs there keep their things, and fails when it
// isn't all in the home.
func thereFrom(s sshSettings) error {
	bad := []error{}
	say := func(what, at string) {
		fmt.Printf("writes %s (%s)\n", at, what)
		if at != s.Dir && !strings.HasPrefix(at, s.Dir+`\`) {
			bad = append(bad, fmt.Errorf("%s is %s, not in the throwaway home", what, at))
		}
	}
	for _, kv := range winFarEnv(s) {
		k, v, _ := strings.Cut(kv, "=")
		if err := os.Setenv(k, v); err != nil {
			return err
		}
	}
	for what, f := range map[string]func() (string, error){"home": os.UserHomeDir, "config": os.UserConfigDir, "cache": os.UserCacheDir} {
		at, err := f()
		if err != nil {
			return err
		}
		say(what, at)
	}
	say("temp", filepath.Clean(os.TempDir()))
	for _, script := range []string{`$HOME`, `$env:LOCALAPPDATA`} {
		c := exec.Command("powershell", "-NoProfile", "-Command", script)
		c.Env = winFarEnv(s)
		quietly(c)
		out, err := c.Output()
		if err != nil {
			return err
		}
		say("PowerShell's "+script, strings.TrimSpace(string(out)))
	}
	if sh, _, err := gitSh(); err != nil {
		bad = append(bad, err)
	} else {
		fmt.Println("sh", sh)
	}
	return errors.Join(bad...)
}

// under is the processes there whose command line names something in dir, and
// all that they started.
func under(dir string) ([]proc, error) {
	all, err := procs()
	if err != nil {
		return nil, err
	}
	in := map[int]bool{}
	for _, p := range all {
		if p.PID != os.Getpid() && strings.Contains(strings.ToLower(p.Command), strings.ToLower(dir)) {
			in[p.PID] = true
		}
	}
	return family(all, in), nil
}

// family is the processes in it and all that they started.
func family(all []proc, in map[int]bool) []proc {
	for more := true; more; {
		more = false
		for _, p := range all {
			if !in[p.PID] && in[p.Parent] {
				in[p.PID], more = true, true
			}
		}
	}
	return slices.DeleteFunc(all, func(p proc) bool { return !in[p.PID] })
}

// thereOf is an agent's processes there: what runs in its windows with all
// that it started, what names its state folder, and those known (pid=start)
// for as long as they live.
func thereOf(s sshSettings, home, name, known string) ([]proc, error) {
	all, err := procs()
	if err != nil {
		return nil, err
	}
	at := filepath.Join(s.Dir, home)
	in := map[int]bool{}
	for pid := range rexPids(rexAt(at), name) {
		in[pid] = true
	}
	had := map[string]bool{}
	for _, x := range strings.Fields(known) {
		had[x] = true
	}
	state := strings.ToLower(filepath.Join(at, "state", name))
	for _, p := range all {
		if had[strconv.Itoa(p.PID)+"="+p.Start] || strings.Contains(strings.ToLower(p.Command)+`\`, state+`\`) {
			in[p.PID] = true
		}
	}
	return family(all, in), nil
}

// thereEnd waits until nothing of the home runs any more, and deletes it. It
// stops nothing itself.
func thereEnd(s sshSettings) error {
	var left []proc
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		var err error
		if left, err = under(s.Dir); err != nil {
			return err
		}
		if len(left) == 0 {
			break
		}
	}
	if len(left) > 0 {
		var out []string
		for _, p := range left {
			out = append(out, fmt.Sprintf("%d %.200s", p.PID, p.Command))
		}
		return errors.New("still running, so the home stays: " + strings.Join(out, "\n"))
	}
	var err error
	for range 20 {
		if err = removeAll(s.Dir); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	calls, _ := os.ReadFile(filepath.Join(filepath.Dir(s.There), "off", "calls.txt"))
	if len(calls) > 0 {
		err = errors.Join(err, errors.New("asked for WSL's: "+string(calls)))
	}
	// A harness may make itself the account's program for its links.
	c := exec.Command("powershell", "-NoProfile", "-Command", `foreach ($k in (Get-Item HKCU:\Software\Classes).GetSubKeyNames()) { $o = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey("Software\Classes\$k\shell\open\command"); if ($o -and "$($o.GetValue(''))".Contains('`+s.Dir+`')) { $k } }; 'looked'`)
	quietly(c)
	if out, lerr := c.Output(); lerr != nil || strings.TrimSpace(string(out)) != "looked" {
		err = errors.Join(err, lerr, errors.New("link handlers left in the account's registry: "+tail(string(out), 600)))
	}
	return err
}

// ---- from this side

// setUp hands the machine this run's settings.
func (f *far) setUp() error {
	s := f.set
	s.SSH, s.Host, s.Agent, s.Config = "", "", "", ""
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	c := exec.Command(f.set.SSH, append(f.set.with([]string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}), "--", f.set.Host, f.set.There+" setup")...)
	c.Stdin = strings.NewReader(string(b))
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("the machine doesn't take the test: %w: %s", err, tail(string(out), 500))
	}
	return nil
}

// do is one of thereDo's.
func (f *far) do(args ...string) (string, error) {
	b, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	out, err := f.command(verb+b64(string(b)), "")
	return strings.ReplaceAll(out, "\r\n", "\n"), err
}

func (f *far) procs(args ...string) ([]proc, error) {
	out, err := f.do(args...)
	var ps []proc
	if err == nil {
		err = json.Unmarshal([]byte(out), &ps)
	}
	return ps, err
}

// ofThere is of, on Windows, which doesn't tell a process's environment.
func (f *far) ofThere(name string) ([]string, error) {
	var had []string
	for pid, start := range f.seen[name] {
		had = append(had, pid+"="+start)
	}
	ps, err := f.procs("of", f.home, name, strings.Join(had, " "))
	var ls []string
	for _, p := range ps {
		if f.seen[name] == nil {
			f.seen[name] = map[string]string{}
		}
		f.seen[name][strconv.Itoa(p.PID)] = p.Start
		k := ""
		if f.w.hasKey(p.Command) != "" {
			k = "WITH A KEY "
		}
		ls = append(ls, fmt.Sprintf("%d %s%s", p.PID, k, strings.ReplaceAll(f.w.safe(p.Command, 200), `"`, "")))
	}
	return ls, err
}

// saysThere is says.
func (w *world) saysThere(c cell, key string) (string, error) {
	from := w.logAt()
	put := func(text string) error {
		_, err := w.far.do("type", w.far.home, c.Name, text)
		return err
	}
	if err := put("ping-one"); err != nil {
		return "", err
	}
	time.Sleep(time.Second)
	if err := put("\r"); err != nil {
		return "", err
	}
	if key == "" {
		time.Sleep(8 * time.Second)
		if l := w.askedModel(from, " key="+c.Harness); l != "" {
			return "", errors.New("the provider was asked with this computer's login: " + l)
		}
		return "", nil
	}
	note, start := "", time.Now()
	return note, w.until(90*time.Second, "the question at the provider", func() (bool, string) {
		if note == "" && time.Since(start) > 15*time.Second {
			note = "Enter had to be pressed twice"
			_ = put("\r")
		}
		s, _ := w.far.screen(c.Name)
		return w.askedModel(from, " key="+key) != "", tail(s, 700) + "; providers were asked:\n" + tail(w.log(from), 600)
	})
}

// floor is the free memory, in MB, below which the test leaves the machine to
// its user.
const floor = 700

// roomy ends the test, by its stop file, when the machine is short of memory.
func (f *far) roomy() {
	if f.set.There == "" {
		return
	}
	over := make(chan struct{})
	low := 0
	f.quiet = func() { close(over); f.w.t.Logf("the least free memory seen there: %d MB", low) }
	go func() {
		for {
			out, err := f.do("memory")
			if err != nil && strings.Contains(err.Error(), "WSL runs") {
				f.w.t.Errorf("stopping: %v", err)
				_ = os.WriteFile(f.w.in("stop"), nil, 0o600)
			}
			if n, nerr := strconv.Atoi(strings.TrimSpace(out)); err == nil && nerr == nil {
				if low == 0 || n < low {
					low = n
				}
				if n < floor {
					f.w.t.Errorf("only %d MB are free there: stopping", n)
					_ = os.WriteFile(f.w.in("stop"), nil, 0o600)
				}
			}
			select {
			case <-over:
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
}

// endThere stops the agentyards there by their own command, and deletes the
// home once nothing of it runs.
func (f *far) endThere() {
	f.mend()
	out, err := f.run(`for a in ~/.agentyard ~/.agentyard-*; do [ ! -e "$a/bin/agentyard.exe" ] || AGENTYARD_HOME="$a" "$a/bin/agentyard.exe" down || exit 1; done`, "")
	if err != nil {
		f.w.t.Errorf("ending there: %v %s", err, out)
	}
	if out, err := f.do("end"); err != nil {
		f.w.t.Errorf("ending there: %v %s", err, out)
	}
	if f.back != nil {
		_ = f.back.Process.Kill()
		_ = f.back.Wait()
	}
}
