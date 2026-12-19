package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/attachui"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/state"
)

// termBuf is the user's terminal: everything written to it.
type termBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *termBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *termBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func (s *termBuf) wait(t *testing.T, want string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if strings.Contains(s.String(), want) {
			return
		}
	}
	t.Fatalf("never saw %q; tail:\n%q", want, s.String()[max(0, len(s.String())-600):])
}

// A real Rex server with two sessions of plain shells (no VMs): attach
// switches windows and sessions with the prefix keys and the picker, all
// in one run. AGENTYARD_IT=1 go test -run TestITAttachNav ./internal/cli
func TestITAttachNav(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("integration test: set AGENTYARD_IT=1 (needs rex)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	dir, err := os.MkdirTemp("", "smit-nav-")
	if err != nil {
		t.Fatal(err)
	}
	addr := "unix://" + filepath.Join(dir, "rx.sock")
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test server\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Process.Kill(); srv.Wait(); os.RemoveAll(dir) })
	rex := func(args ...string) string {
		t.Helper()
		var out []byte
		var err error
		for i := 0; i < 50; i++ {
			out, err = exec.Command("rex", append([]string{"-S", addr, "--autostart=false"}, args...)...).CombinedOutput()
			if err == nil {
				return string(out)
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("rex %v: %v\n%s", args, err, out)
		return ""
	}
	ids := map[string]string{}
	for _, s := range []string{"backend", "frontend"} {
		var b struct {
			Session string `json:"session_id"`
		}
		json.Unmarshal([]byte(rex("new", s, "--window", "agent", "--shell", "none", "--keep-open", "--json", "--", "/bin/sh", "-c", "PS1='"+s+"-agent> '; export PS1; exec /bin/sh -i")), &b)
		ids[s] = b.Session
	}
	rex("window", "new", "-s", "backend", "shell", "--shell", "none", "--keep-open", "--", "/bin/sh", "-c", "PS1='backend-shell> '; export PS1; exec /bin/sh -i")
	time.Sleep(300 * time.Millisecond)

	f := newFixture(t)
	d, _ := serveLife(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f.env.StartDaemon(ctx, "", "unix:///tmp/rx.sock")
	d.set("backend", state.Idle)
	d.set("frontend", state.Idle)
	d.sessions, d.rex = ids, addr
	f.env.RexServer = addr
	lc, src, err := f.env.daemon(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	scr := &termBuf{}
	detach, _ := rexattach.ParseDetachKey(`ctrl-\`)
	prefix, _ := rexattach.ParseDetachKey("ctrl-]")
	n := &attachNav{env: f.env, lc: lc, src: src, in: pr, out: scr, detach: detach, prefix: prefix,
		raw: func() (func(), error) { return func() {}, nil }, size: func() (int, int, error) { return 100, 30, nil }}
	type ended struct {
		at  attachui.Spot
		err error
	}
	done := make(chan ended, 1)
	go func() { at, err := n.run(ctx, attachui.Spot{Agent: "backend"}, false); done <- ended{at, err} }()
	typ := func(s string) {
		if _, err := pw.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	scr.wait(t, "backend-agent> ")
	scr.wait(t, "agentyard: backend · agent (1/2)")
	t0 := time.Now()
	typ("\x1dn") // next window: the shell
	scr.wait(t, "agentyard: backend · shell (2/2)")
	scr.wait(t, "backend-shell> ")
	t.Logf("a window switch: %v", time.Since(t0).Round(time.Millisecond))
	typ("echo in-$((6*7))\r")
	scr.wait(t, "in-42")
	t0 = time.Now()
	typ("\x1dj") // next agent
	scr.wait(t, "frontend-agent> ")
	t.Logf("an agent switch: %v", time.Since(t0).Round(time.Millisecond))
	scr.wait(t, "agentyard: frontend · agent")
	typ("\x1d\t") // back to backend's shell
	scr.wait(t, "agentyard: backend · shell (2/2)")
	typ("\x1dg") // the picker: backend agent, backend shell (here), frontend agent
	scr.wait(t, "Go to")
	scr.wait(t, "← you were here")
	typ("j")
	scr.wait(t, "frontend · agent") // the preview header follows the cursor
	typ("\r")
	scr.wait(t, "agentyard: frontend · agent ·")
	typ("echo there\r")
	scr.wait(t, "there")
	typ("\x1c")
	select {
	case e := <-done:
		if e.err != nil || e.at.Agent != "frontend" {
			t.Fatalf("ended at %+v: %v", e.at, e.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("attach didn't end")
	}
	if c := rex("capture", "-s", "backend", "-w", "shell"); !strings.Contains(c, "in-42") {
		t.Errorf("the shell window lost its output:\n%s", c)
	}
}
