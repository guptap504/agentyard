package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
)

const remoteBin = "~/.agentyard/bin/agentyard"

// fakeRemote plays a Linux machine of this CPU type over ssh.
type fakeRemote struct {
	bin  []byte   // what was copied there
	cmds []string // every remote command
	man  setup.Manifest
	// allowed is the name host allow was run with there.
	allowed   string
	restarted bool   // daemon restart --if-older ran there
	home      string // the folder agentyard is in there
}

var spaceIn = regexp.MustCompile(`\.agentyard-[a-z0-9]{6}`)

func (f *fakeRemote) run(_ context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	cmd := args[len(args)-1]
	if s := spaceIn.FindString(cmd); s != "" {
		f.home = "~/" + s
		cmd = strings.ReplaceAll(cmd, s, ".agentyard")
	}
	f.cmds = append(f.cmds, cmd)
	sum := func() string { s := sha256.Sum256(f.bin); return hex.EncodeToString(s[:]) + "  " + remoteBin + "\n" }
	switch {
	case cmd == "uname -sm":
		io.WriteString(stdout, "Linux "+map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]+"\n")
	case strings.HasPrefix(cmd, "sha256sum"):
		if f.bin == nil {
			return &exitErr{}
		}
		io.WriteString(stdout, sum())
	case strings.HasPrefix(cmd, "mkdir -p ~/.agentyard/bin && "):
		f.bin, _ = io.ReadAll(stdin)
		io.WriteString(stdout, sum())
	case cmd == remoteBin+" setup --json":
		for _, e := range []progress.Event{{Step: "platform", Status: progress.OK, Msg: "Linux on arm64"}, {Step: "sandbox", Status: progress.Warn, Msg: "agents here run without isolation"}} {
			b, _ := json.Marshal(e)
			stdout.Write(append(b, '\n'))
		}
		io.WriteString(stdout, "\nAgents on this machine run without isolation.\n") // text after the events is skipped
	case strings.HasPrefix(cmd, "cat ~/.agentyard/runtime/manifest.json"):
		json.NewEncoder(stdout).Encode(f.man)
	case strings.HasPrefix(cmd, remoteBin+" host allow "):
		f.allowed, _, _ = strings.Cut(strings.TrimPrefix(cmd, remoteBin+" host allow "), " ")
		json.NewEncoder(stdout).Encode(hostAllowed{As: f.allowed})
	case strings.HasPrefix(cmd, remoteBin+" space join "):
		json.NewEncoder(stdout).Encode(spaceJoined{New: true})
	case strings.HasPrefix(cmd, "sh -c ") && strings.Contains(cmd, "echo rest"):
		io.WriteString(stdout, map[bool]string{true: "none", false: "there"}[f.bin == nil]+"\n")
	case strings.HasPrefix(cmd, "test -f"):
		return &exitErr{}
	case cmd == remoteBin+" daemon restart --if-older":
		f.restarted = true
		io.WriteString(stdout, "restarted the daemon (pid 1 → 2, build x); 0 agent(s) kept running\n")
	}
	return nil
}

type exitErr struct{}

func (*exitErr) Error() string { return "exit status 1" }

func linuxBuild(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		// binaryFor needs a linux-<arch> build beside the test binary.
		exe, _ := os.Executable()
		dir := filepath.Join(filepath.Dir(exe), "linux-"+runtime.GOARCH)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agentyard"), []byte("linux build"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
}

func TestHostAdd(t *testing.T) {
	linuxBuild(t)
	f := &fakeRemote{man: setup.Manifest{Sandbox: setup.SandboxNone, SandboxWhy: "this machine has no /dev/kvm"}}
	old := sshRun
	sshRun = f.run
	t.Cleanup(func() { sshRun = old })
	home := t.TempDir()
	env := Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
	var evs []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { evs = append(evs, e) }), "devbox", progress.OpSetup, nil)
	res, err := addHost(context.Background(), env, hostAddRequest{Name: "devbox", Target: "me@devbox"}, rep)
	if err != nil {
		t.Fatal(err)
	}
	if f.allowed == "" {
		t.Error("host allow didn't run there")
	}
	if !f.restarted {
		t.Error("an older daemon there wasn't restarted")
	}
	if res.Manifest.Sandbox != setup.SandboxNone || res.ClaudeLogin || len(f.bin) == 0 {
		t.Errorf("result %+v, copied %d bytes", res, len(f.bin))
	}
	var steps []string
	for _, e := range evs {
		steps = append(steps, e.Step+" "+string(e.Status))
		if e.Agent != "devbox" {
			t.Errorf("event for %q", e.Agent)
		}
	}
	if got := strings.Join(steps, ", "); got != "ssh start, ssh ok, copy start, copy ok, space ok, platform ok, sandbox warn, daemon start, daemon ok, mesh ok" {
		t.Errorf("steps: %s", got)
	}
	m, err := config.LoadMesh(config.MeshFile(home), env.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	if h := m.Host("devbox"); h == nil || h.URL != "ssh://me@devbox" || h.RemoteSpaceID() == "" || h.Home != f.home || h.Agentyard != f.home+"/bin/agentyard" {
		t.Errorf("host %+v", h)
	}
	if h := m.Host("devbox"); h != nil && !h.ForwardLogin {
		t.Error("its agents have no login: the machine's own isn't theirs")
	}
	// Again, with ssh args and a yes to forwarding: the same build isn't
	// copied twice, and the entry is replaced.
	f.cmds = nil
	asked := false
	req := hostAddRequest{Name: "devbox", Target: "me@devbox", SSHArgs: []string{"-i", "~/.ssh/dev box"},
		Forward: func(r hostAddResult) bool { asked = !r.ClaudeLogin; return true }}
	if _, err := addHost(context.Background(), env, req, nil); err != nil {
		t.Fatal(err)
	}
	if !asked {
		t.Error("not asked about forwarding with no login there")
	}
	m, err = config.LoadMesh(config.MeshFile(home), env.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	if h := m.Host("devbox"); h == nil || !h.ForwardLogin || strings.Join(h.SSHArgs, "|") != "-i|~/.ssh/dev box" || h.URL != "ssh://me@devbox" {
		t.Errorf("host after the second add: %+v", h)
	}
	// An update of agentyard there, as anybody types it: it stays on.
	env.Stdout = io.Discard
	if err := runHost(context.Background(), []string{"add", "devbox", "me@devbox"}, env); err != nil {
		t.Fatal(err)
	}
	if m, _ := config.LoadMesh(config.MeshFile(home), env.UserHome); !m.Host("devbox").ForwardLogin {
		t.Error("an update turned forward_login off")
	}
	if _, err := addHost(context.Background(), env, req, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	env.Stdout = &out
	if err := runHostForward(t.Context(), env, []string{"devbox", "off"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := config.LoadMesh(config.MeshFile(home), env.UserHome); m.Host("devbox").ForwardLogin || len(m.Host("devbox").SSHArgs) != 2 {
		t.Errorf("after forward off: %+v", m.Host("devbox"))
	}
	for _, c := range f.cmds {
		if strings.Contains(c, "cat >") {
			t.Error("copied again")
		}
	}
	if !bytes.Contains([]byte(strings.Join(f.cmds, "\n")), []byte("setup --json")) {
		t.Error("setup didn't run again")
	}
}

// fakeWindows plays a Windows PC over ssh: uname fails there (cmd.exe),
// and every step is an encoded PowerShell script.
type fakeWindows struct {
	files map[string][]byte // path → what was written there
	cmds  []string
	scps  int
}

// script decodes a powershell -EncodedCommand line ("" for another).
func script(cmd string) string {
	_, enc, ok := strings.Cut(cmd, "-EncodedCommand ")
	if !ok {
		return ""
	}
	b, _ := base64.StdEncoding.DecodeString(enc)
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return string(utf16.Decode(u))
}

func (f *fakeWindows) run(_ context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	cmd := args[len(args)-1]
	f.cmds = append(f.cmds, cmd)
	ps := script(cmd)
	quoted := func() string { // the path the script works on
		if m := regexp.MustCompile(`(?:-LiteralPath|\$p =) '([^']*)'`).FindStringSubmatch(ps); m != nil {
			return m[1]
		}
		return ""
	}
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) + "\n" }
	bin := `C:\Users\Ada Lovelace\.agentyard\bin\agentyard.exe`
	cmd, ps = spaceIn.ReplaceAllString(cmd, ".agentyard"), spaceIn.ReplaceAllString(ps, ".agentyard")
	switch {
	case cmd == "uname -sm":
		return &exitErr{} // 'uname' is not recognized as an internal or external command
	case strings.Contains(ps, "OSVersion.Platform"):
		io.WriteString(stdout, "Win32NT\r\nAMD64\r\nC:\\Users\\Ada Lovelace\r\n")
	case strings.Contains(ps, "New-Item -ItemType Directory"):
	case strings.Contains(ps, "Rename-Item"): // into place, from scp's .new
		b, ok := f.files[quoted()+".new"]
		if !ok {
			return &exitErr{}
		}
		delete(f.files, quoted()+".new")
		f.files[quoted()] = b
		io.WriteString(stdout, sum(b))
	case strings.Contains(ps, "Get-FileHash"):
		b, ok := f.files[quoted()]
		if !ok {
			return &exitErr{}
		}
		io.WriteString(stdout, sum(b))
	case strings.Contains(ps, "Get-Content"):
		if quoted() != `C:\Users\Ada Lovelace\.agentyard\runtime\manifest.json` {
			return &exitErr{}
		}
		json.NewEncoder(stdout).Encode(setup.Manifest{Sandbox: setup.SandboxSmolvm})
	case strings.Contains(ps, "'rest'"):
		io.WriteString(stdout, map[bool]string{true: "none", false: "there"}[f.files[bin] == nil]+"\r\n")
	case strings.HasPrefix(cmd, `"`+bin+`" space join `):
		json.NewEncoder(stdout).Encode(spaceJoined{New: true})
	case strings.Contains(ps, "Test-Path"):
		return &exitErr{} // no Claude login there
	case cmd == `"`+bin+`" setup --json`:
		b, _ := json.Marshal(progress.Event{Step: "platform", Status: progress.OK, Msg: "Windows on x86_64"})
		stdout.Write(append(b, '\n'))
	case cmd == `"`+bin+`" daemon restart --if-older`:
		io.WriteString(stdout, "started the daemon\n")
	case strings.HasPrefix(cmd, `"`+bin+`" host allow `):
		json.NewEncoder(stdout).Encode(hostAllowed{As: "mac"})
	default:
		return fmt.Errorf("unexpected command %q (%q)", cmd, ps)
	}
	return nil
}

// host add sets up a Windows PC: agentyard.exe and the Linux build its
// VMs mount, in the user's home there, and mesh.yaml names that
// agentyard.exe, so links and terminals reach it through cmd.exe.
func TestHostAddWindows(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "agentyard")
	os.WriteFile(exe, []byte("this build"), 0o755)
	for _, b := range []string{"windows-amd64/agentyard.exe", "linux-amd64/agentyard"} {
		p := filepath.Join(filepath.Dir(exe), filepath.FromSlash(b))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(b), 0o755)
	}
	f := &fakeWindows{files: map[string][]byte{}}
	old, oldSCP := sshRun, scpRun
	sshRun = f.run
	scpRun = func(_ context.Context, args []string, src, dst string) error {
		if slices.Contains(args, "-T") {
			t.Errorf("scp args %q", args)
		}
		target, path, _ := strings.Cut(dst, ":")
		if target != "ada@pc" {
			t.Errorf("scp to %q", dst)
		}
		b, err := os.ReadFile(src)
		f.files[spaceIn.ReplaceAllString(`C:\Users\Ada Lovelace\`+strings.ReplaceAll(path, "/", `\`), ".agentyard")] = b
		f.scps++
		return err
	}
	t.Cleanup(func() { sshRun, scpRun = old, oldSCP })
	home := t.TempDir()
	env := Env{Exe: exe, Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
	res, err := addHost(context.Background(), env, hostAddRequest{Name: "pc", Target: "ada@pc"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.OS != "windows" || res.Arch != "amd64" || res.Manifest.Sandbox != setup.SandboxSmolvm || res.ClaudeLogin {
		t.Errorf("result %+v", res)
	}
	bin := `C:\Users\Ada Lovelace\.agentyard\bin\agentyard.exe`
	// The VMs' Linux build: the bundled one, or this build itself when it
	// is that build (a test run on Linux x86_64), as for a Windows one.
	guest := "linux-amd64/agentyard"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		guest = "this build"
	}
	win := "windows-amd64/agentyard.exe"
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		win = "this build"
	}
	if string(f.files[bin]) != win || string(f.files[`C:\Users\Ada Lovelace\.agentyard\bin\linux-amd64\agentyard`]) != guest {
		t.Errorf("copied %q", f.files)
	}
	m, err := config.LoadMesh(config.MeshFile(home), env.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	h := m.Host("pc")
	if h != nil {
		bin = strings.Replace(bin, ".agentyard", config.SpaceName(h.RemoteSpaceID()), 1)
	}
	if h == nil || h.Agentyard != bin {
		t.Fatalf("host %+v", h)
	}
	if got := link.RemoteCommand(*h); got != `"`+bin+`" link --stdio --autostart --home "`+h.Home+`"` {
		t.Errorf("link command %q", got)
	}
	// Again: nothing copied twice.
	if _, err := addHost(context.Background(), env, hostAddRequest{Name: "pc", Target: "ada@pc"}, nil); err != nil {
		t.Fatal(err)
	}
	if f.scps != 2 {
		t.Errorf("%d copies, want 2 (none the second time)", f.scps)
	}
}

// A host that greets before each answer is set up as any other; one that
// never answers, answers without end or with a terminal's codes is said so
// in a line.
func TestHostAnswers(t *testing.T) {
	linuxBuild(t)
	home := t.TempDir()
	env := Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
	old, wait := sshRun, answerTimeout
	t.Cleanup(func() { sshRun, answerTimeout = old, wait })
	answerTimeout = 200 * time.Millisecond

	f := &fakeRemote{man: setup.Manifest{Sandbox: setup.SandboxNone, SandboxWhy: "no /dev/kvm"}}
	sshRun = func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
		io.WriteString(out, "Welcome to devbox\nLast login: today\n")
		return f.run(ctx, args, in, out)
	}
	add := func() error {
		_, err := addHost(context.Background(), env, hostAddRequest{Name: "devbox", Target: "me@devbox"}, nil)
		return err
	}
	for range 2 {
		if err := add(); err != nil {
			t.Error("greeted: ", err)
		}
	}
	for name, c := range map[string]struct {
		run  func(context.Context, io.Writer) error
		want string
	}{
		"silent": {func(ctx context.Context, _ io.Writer) error { <-ctx.Done(); return ctx.Err() }, "it didn't answer in"},
		"endless": {func(ctx context.Context, out io.Writer) error {
			_, err := io.Copy(out, endless{ctx}) // as link.StartSSH copies it
			return err
		}, "far more than was asked"},
		"codes": {func(_ context.Context, out io.Writer) error {
			io.WriteString(out, "\x1b]0;title\x07\x1b[31mhi \xff"+strings.Repeat("z", 5000))
			return nil
		}, "]0;title [31mhi z"},
	} {
		n := 0
		sshRun = func(ctx context.Context, _ []string, _ io.Reader, out io.Writer) error { n++; return c.run(ctx, out) }
		err := add()
		if err == nil || !strings.Contains(err.Error(), c.want) || len(err.Error()) > 500 || strings.ContainsAny(err.Error(), "\x1b\x07\n") {
			t.Errorf("%s: %.300v", name, err)
		}
	}
}

type endless struct{ ctx context.Context }

func (e endless) Read(p []byte) (int, error) { return len(p), e.ctx.Err() }

// A target that the daemon would dial otherwise than it was set up, or a
// name that's taken, is refused before the other machine is touched.
func TestHostTargets(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "mesh.yaml"), []byte("version: 1\nprojects:\n  web: { path: ~/web }\nhosts:\n  box: { url: ssh://me@box }\n  in: {}\n"), 0o600)
	env := Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
	old := sshRun
	t.Cleanup(func() { sshRun = old })
	reached := errors.New("reached")
	sshRun = func(context.Context, []string, io.Reader, io.Writer) error { return reached }
	for _, x := range [][2]string{{"dev", ""}, {"dev", "-oProxyCommand=x"}, {"dev", "me@-x"}, {"dev", "@x"}, {"dev", "me@x:22"}, {"dev", "x/y"}, {"dev", "me@x;id"}, {"dev", "me@${x}"}, {"dev", "a%20b"}, {"dev", "ssh://x"}, {"dev", "x\n"}, {"web", "me@x"}, {"local", "me@x"}} {
		if _, err := addHost(context.Background(), env, hostAddRequest{Name: x[0], Target: x[1]}, nil); err == nil || errors.Is(err, reached) {
			t.Errorf("%q: %v", x, err)
		}
	}
	// One that's here already keeps its address; the same one is set up again.
	for _, name := range []string{"box", "in"} {
		if _, err := addHost(context.Background(), env, hostAddRequest{Name: name, Target: "me@elsewhere"}, nil); err == nil || !strings.Contains(err.Error(), "another machine here already") || !strings.Contains(err.Error(), "url: ssh://me@elsewhere in hosts."+name) {
			t.Errorf("%s with another address: %v", name, err)
		}
	}
	if _, err := addHost(context.Background(), env, hostAddRequest{Name: "box", Target: "me@box"}, nil); !errors.Is(err, reached) {
		t.Errorf("the same address: %v", err)
	}
	for _, x := range []string{"devbox", "me@devbox", "me@10.0.0.2", "first.last+x@dev-box.example.com", "dev_box"} {
		if _, err := addHost(context.Background(), env, hostAddRequest{Name: "dev", Target: x}, nil); !errors.Is(err, reached) {
			t.Errorf("%q: %v", x, err)
		}
	}
}

// Stopping it says so, not what Go calls it.
func TestHostAddStopped(t *testing.T) {
	old := sshRun
	t.Cleanup(func() { sshRun = old })
	ctx, stop := context.WithCancel(context.Background())
	sshRun = func(ctx context.Context, _ []string, _ io.Reader, _ io.Writer) error {
		stop()
		<-ctx.Done()
		return ctx.Err()
	}
	env := Env{Getenv: func(string) string { return t.TempDir() }, UserHome: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
	_, err := addHost(ctx, env, hostAddRequest{Name: "dev", Target: "me@dev"}, nil)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "context") {
		t.Error(err)
	}
}

// A machine that this agentyard has no build for (a Mac, from Windows or
// Linux) is added once the user put this version there, and only then.
func TestHostAddOwnBuild(t *testing.T) {
	exe, _ := os.Executable()
	guest := filepath.Join(filepath.Dir(exe), "linux-amd64")
	if err := os.MkdirAll(guest, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(guest) })
	if err := os.WriteFile(filepath.Join(guest, "agentyard"), []byte("linux build"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := sshRun
	t.Cleanup(func() { sshRun = old })
	for _, x := range []struct{ there, says string }{
		{"", "put agentyard " + Version + " for it at HOME/bin/agentyard"},
		{"agentyard 0.0.1-older\n", "put agentyard " + Version},
		{"Welcome to mini\nagentyard " + Version + "\n", ""},
	} {
		f := &fakeRemote{man: setup.Manifest{Sandbox: setup.SandboxNone}}
		sshRun = func(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
			switch cmd := spaceIn.ReplaceAllString(args[len(args)-1], ".agentyard"); {
			case strings.HasPrefix(cmd, "mkdir -p ~/.agentyard/bin/linux-amd64 && "):
				b, _ := io.ReadAll(in)
				_, err := fmt.Fprintf(out, "%x  it\n", sha256.Sum256(b))
				return err
			case cmd == "uname -sm": // an Intel Mac: no agentyard carries a build for that
				_, err := io.WriteString(out, "Darwin x86_64\n")
				return err
			case cmd == remoteBin+" version":
				if x.there == "" {
					return &exitErr{}
				}
				_, err := io.WriteString(out, x.there)
				return err
			}
			return f.run(ctx, args, in, out)
		}
		home := t.TempDir()
		env := Env{Getenv: func(k string) string {
			if k == "AGENTYARD_HOME" {
				return home
			}
			return ""
		}, UserHome: home, Stdout: io.Discard, Stderr: io.Discard}
		id, err := config.ID(home)
		if err != nil {
			t.Fatal(err)
		}
		x.says = strings.Replace(x.says, "HOME", "~/"+config.SpaceName(id), 1)
		_, err = addHost(context.Background(), env, hostAddRequest{Name: "mini", Target: "me@mini"}, nil)
		if x.says == "" && err != nil || x.says != "" && (err == nil || !strings.Contains(err.Error(), x.says)) {
			t.Errorf("with %q there: %v", x.there, err)
		}
	}
}

// cmd.exe says that a program is missing in two lines, the second of which
// says nothing by itself.
func TestLastLineOfAMissingProgram(t *testing.T) {
	said := "a banner\r\n'\"C:\\x\\agentyard.exe\"' is not recognized as an internal or external command,\r\noperable program or batch file.\r\n"
	if got := oneLineOf(lastLine(said)); got != `'"C:\x\agentyard.exe"' is not recognized as an internal or external command, operable program or batch file.` {
		t.Errorf("%q", got)
	}
	if got := lastLine("one\ntwo\n"); got != "two" {
		t.Errorf("%q", got)
	}
}

type sshEnded int

func (e sshEnded) Error() string { return "exit status 255: Network is unreachable" }
func (e sshEnded) ExitCode() int { return int(e) }

// A Windows machine that goes away between the two questions isn't said to
// lack uname.
func TestGoneAfterUname(t *testing.T) {
	old := sshRun
	t.Cleanup(func() { sshRun = old })
	for code, want := range map[int]string{255: "unreachable", -1: "unreachable", 1: "uname"} {
		sshRun = func(_ context.Context, args []string, _ io.Reader, _ io.Writer) error {
			if args[len(args)-1] == "uname -sm" {
				return errors.New("exit status 1: 'uname' is not recognized")
			}
			return sshEnded(code)
		}
		err := newFar(context.Background(), "pc", nil).reach(progress.NewReporter(nil, "pc", progress.OpSetup, nil))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: %v", code, err)
		}
	}
	if s := script(probeWindows); !strings.HasPrefix(s, "$ProgressPreference='SilentlyContinue'") || !strings.Contains(probeWindows, "-OutputFormat Text") {
		t.Errorf("its errors come as XML: %s %s", probeWindows, s)
	}
}
