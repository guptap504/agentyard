//go:build !windows

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/guest"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// daemonSays is a socket whose daemon answers what the start commands are;
// an older one, for old, doesn't know the question.
func daemonSays(t *testing.T, commands string, old bool) string {
	t.Helper()
	sock := filepath.Join(testkit.ShortDir(t), "a.sock")
	l, err := new(net.ListenConfig).Listen(context.Background(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				d, e := json.NewDecoder(c), json.NewEncoder(c)
				for {
					var m wire.Message
					if d.Decode(&m) != nil {
						return
					}
					switch {
					case m.Method == wire.MethodHello:
						r, _ := wire.NewResult(m.ID, wire.HelloResult{Agent: "a", Proto: wire.Proto})
						e.Encode(r)
					case m.Method == wire.MethodShellStart && !old:
						r, _ := wire.NewResult(m.ID, wire.ShellStartResult{Commands: commands})
						e.Encode(r)
					default:
						e.Encode(wire.NewError(m.ID, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + m.Method}))
					}
				}
			}()
		}
	}()
	return sock
}

// A harness starts with what its start commands leave, never without
// agentyard's own variables, and starts whatever they do; a tab's command
// has them too. Runs agentyard itself, as the daemon's command lines would.
func TestStartCommandsRun(t *testing.T) {
	bin, err := os.Executable() // see TestMain
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	dir := filepath.Join(home, "my project")
	os.MkdirAll(filepath.Join(dir, "venv", "bin"), 0o700)
	os.WriteFile(filepath.Join(home, ".profile"), []byte("export FROM_RC=yes\n"), 0o600)
	os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("export FROM_RC=yes\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "venv", "bin", "activate"), []byte("VIRTUAL_ENV=\"$PWD/venv\"; export VIRTUAL_ENV\nPATH=\"$VIRTUAL_ENV/bin:$PATH\"; export PATH\n"), 0o600)
	// Only on the PATH the account has: a harness that commands can lose.
	tools := filepath.Join(home, "tools")
	os.Mkdir(tools, 0o700)
	os.WriteFile(filepath.Join(tools, "fakeharness"), []byte("#!/bin/sh\nprintf '%s|%s|%s|%s|%s' \"$FROM_RC\" \"$A\" \"$VIRTUAL_ENV\" \"$HTTPS_PROXY\" \"$AGENTYARD_AGENT\"\n"), 0o700)
	envFile := filepath.Join(home, "env")
	os.WriteFile(envFile, []byte("HTTPS_PROXY='http://swap/'\n"), 0o600)
	real, _ := filepath.EvalSymlinks(dir)

	for name, c := range map[string]struct {
		start         string
		old, gone     bool
		want, problem string
	}{
		"venv":       {start: ". venv/bin/activate\nexport A='it is'\n", want: "yes|it is|" + real + "/venv|http://swap/|a"},
		"ours":       {start: "export HTTPS_PROXY=http://mine/ AGENTYARD_AGENT=other A=1\n", want: "yes|1||http://swap/|a"},
		"unset":      {start: "unset AGENTYARD_AGENT AGENTYARD_SOCK HTTPS_PROXY; A=1; export A", want: "yes|1||http://swap/|a"},
		"exit":       {start: "export A=1\nexit 0\n", want: "yes|||http://swap/|a", problem: "they ended their shell"},
		"missing":    {start: ". .venv/bin/activate\n", want: "yes|||http://swap/|a", problem: ".venv/bin/activate"},
		"lost path":  {start: "PATH=/usr/bin; A=1; export A PATH\n", want: "yes|||http://swap/|a", problem: "a PATH without fakeharness"},
		"none":       {want: "yes|||http://swap/|a"},
		"old daemon": {old: true, want: "yes|||http://swap/|a", problem: "didn't say what they are"},
		"no daemon":  {gone: true, want: "yes|||http://swap/|a", problem: "didn't say what they are"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel() // two wait their 3 seconds for a daemon
			report := filepath.Join(t.TempDir(), "report.json")
			sock := daemonSays(t, c.start, c.old)
			if c.gone {
				sock += ".none"
			}
			cmd := exec.Command(bin, "guest", "launch", "--start", "--cd", dir, "--login-env", "--report", report, "--env-file", envFile,
				"--env", "AGENTYARD_SOCK="+sock, "--env", "AGENTYARD_AGENT=a", "--", "fakeharness")
			cmd.Env = []string{"AGENTYARD_TEST_WINDOW=1", "HOME=" + home, "SHELL=/bin/bash", "PATH=" + tools + ":/usr/bin:/bin"}
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("it didn't start: %v\n%s", err, stderr.String())
			}
			if string(out) != c.want {
				t.Errorf("got %s, want %s", out, c.want)
			}
			var rep guest.LoginEnvReport
			b, _ := os.ReadFile(report)
			if err := json.Unmarshal(b, &rep); err != nil {
				t.Fatal(err)
			}
			said := ""
			if rep.Start != nil {
				said = rep.Start.Problem
			}
			if c.problem == "" && said != "" || !strings.Contains(said, c.problem) || c.problem != "" && !strings.Contains(stderr.String(), c.problem) {
				t.Errorf("said %q, and in the window %q; want %q", said, stderr.String(), c.problem)
			}
		})
	}

	// A tab's command, with the account's own shell: words any of them has.
	tab := func(t *testing.T, sock string, argv ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"guest", "shell", "--sock", sock, "--cd", dir, "--note", "a note", "--"}, argv...)...)
		cmd.Env = []string{"AGENTYARD_TEST_WINDOW=1", "HOME=" + home, "PATH=/usr/bin:/bin", "XDG_CONFIG_HOME=" + home, "XDG_DATA_HOME=" + home, "XDG_CACHE_HOME=" + home}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}
	script := `printf '<%s|%s|%s>' "$A" "$1" "$PWD"`
	if out := tab(t, daemonSays(t, "export A='x y'\n", false), "sh", "-c", script, "sh", "it's $HOME"); !strings.Contains(out, "a note") || !strings.Contains(out, "<x y|it's $HOME|"+real+">") {
		t.Errorf("a tab: %s", out)
	}
	for _, old := range []bool{true, false} {
		t.Run(fmt.Sprintf("tab, old daemon %v", old), func(t *testing.T) {
			t.Parallel()
			if out := tab(t, daemonSays(t, "", old), "sh", "-c", script, "sh", "b"); !strings.Contains(out, "<|b|"+real+">") || old != strings.Contains(out, "without this agent's start commands") {
				t.Errorf("%s", out)
			}
		})
	}
}
