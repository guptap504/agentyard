package cli

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// tinyPNG is an 1x1 image.
const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC"

// openForms are image commands that name the file $P (in base64), as a
// program could write them, whole and in Rex's more lenient readings.
var openForms = []string{
	"\x1b_Ga=T,q=2,f=100,t=t;$P\x1b\\",
	"\x1b_Ga=T,q=2,f=100,m=1;\x1b\\\x1b_Gt=t,m=0;$P\x1b\\",
	"\x1b_Ga=T,q=2,f=100,t=116;$P\x1b\\",
	"\x1b_\xc3Ga=T,q=2,f=100,\xc3t=t;$P\x9c",
	"\x1b\xc3_Ga=T,q=2,f=100,t=t;$P\x1b\\",
	"\x1b[\xc3\x9fGa=T,q=2,f=100,t=t;$P\x1b\\",
	"\x1bP1$\x9fGa=T,q=2,f=100,t=t;$P\x1b\\",
	"\x1b\n\x7f_Ga=T,q=2,f=100,t=t;$P\x1b\\",
	"\x1bPtmux;\x1b\x1b_Ga=T,q=2,f=100,t=t;$P\x1b\x1b\\\x1b\\",
}

// openPieces make up random ones.
var openPieces = []string{"\x1b", "\x1b", "\x1b[", "\x1bP", "\x1b(", "\x1b]", "\x1b\\", "_", "\x9f", "\x9f", "\x90", "\x9b", "\x9c", "\xc3", "\xf0", ";", "1", "$", "\n", "\x7f", "\x18", "x",
	"\x1b_Ga=T,t=f,m=1;", "\x1b_Gm=1;", "\x1b_Gi=1,t=s;\x1b\\"}

// openProbe is the program in the window: it writes the forms, then random
// ones, each with a file of its own that a terminal which opens it deletes
// (t=t), and records in dir/result those that were.
func openProbe(dir string) {
	write := probeOutput()
	img, _ := base64.StdEncoding.DecodeString(tinyPNG)
	r := rand.New(rand.NewPCG(7, 7))
	var opened []string
	n := 0
	for _, f := range openForms {
		opened = append(opened, openTry(write, dir, img, n, f, 100*time.Millisecond)...)
		n++
	}
	for range 600 {
		s := ""
		for range r.IntN(7) {
			s += openPieces[r.IntN(len(openPieces))]
		}
		s += []string{"_", "\x1b_", "\x9f"}[r.IntN(3)] + "Ga=T,q=2,f=100,t=t;$P\x1b\\"
		opened = append(opened, openTry(write, dir, img, n, s, 15*time.Millisecond)...)
		n++
	}
	time.Sleep(500 * time.Millisecond)
	os.WriteFile(filepath.Join(dir, "result.new"), []byte(strings.Join(opened, "\n")), 0o600)
	os.Rename(filepath.Join(dir, "result.new"), filepath.Join(dir, "result"))
	time.Sleep(time.Minute)
}

func openTry(write func(string), dir string, img []byte, n int, form string, wait time.Duration) []string {
	p := filepath.Join(dir, fmt.Sprintf("tty-graphics-protocol-%d.png", n))
	os.WriteFile(p, img, 0o600)
	write("\x18" + strings.ReplaceAll(form, "$P", base64.StdEncoding.EncodeToString([]byte(p))) + "\x18\x1b\\\r")
	time.Sleep(wait)
	if _, err := os.Stat(p); err != nil {
		return []string{fmt.Sprintf("%d %q", n, form)}
	}
	return nil
}

// Through guest window, Rex opens no file a program in the window names,
// however it writes the command; without it, it does.
//
//	AGENTYARD_IT=1 go test ./internal/cli -run TestWindowRex
func TestWindowRex(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("integration test: set AGENTYARD_IT=1 (needs rex)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	dir, err := os.MkdirTemp("", "ayw-") // a unix socket path stays short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	addr := "unix://" + filepath.Join(dir, "r.sock")
	if runtime.GOOS == "windows" {
		addr = "npipe:////./pipe/" + filepath.Base(dir)
	}
	os.WriteFile(filepath.Join(dir, "init.lua"), nil, 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	srv.Env = append(os.Environ(), "AGENTYARD_TEST_WINDOW=1")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { srv.Process.Kill(); srv.Wait() }()
	rex := func(args ...string) (string, error) {
		out, err := exec.Command("rex", append([]string{"-S", addr, "--autostart=false"}, args...)...).CombinedOutput()
		return string(out), err
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := rex("api", "call", "server.status"); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("rex server didn't start")
		}
	}
	exe, _ := os.Executable()
	for _, c := range []struct {
		name string
		argv []string
	}{{"unfiltered", nil}, {"window", []string{exe, "guest", "window", "--"}}} {
		d := filepath.Join(dir, c.name)
		os.Mkdir(d, 0o700)
		argv := append(append([]string{"new", c.name, "--shell=none", "--"}, c.argv...), exe, "probe", d)
		if out, err := rex(argv...); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		var res []byte
		for end := time.Now().Add(90 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if res, err = os.ReadFile(filepath.Join(d, "result")); err == nil {
				break
			}
			if time.Now().After(end) {
				out, _ := rex("capture", "-s", c.name)
				t.Fatalf("%s: the probe didn't finish:\n%s", c.name, out)
			}
		}
		opened := strings.Count(string(res), "\n") + min(len(res), 1)
		t.Logf("%s: %d of %d opened", c.name, opened, len(openForms)+600)
		switch {
		case c.argv == nil && (opened == 0 || opened < len(openForms) && runtime.GOOS != "windows"): // whose console rewrites some
			t.Errorf("Rex no longer opens some forms; opened:\n%s", res)
		case c.argv != nil && opened > 0:
			t.Errorf("Rex opened files through guest window:\n%s", res)
		}
	}
}
