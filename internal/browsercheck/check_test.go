package browsercheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This test's program plays agentyard-browser.
func TestMain(m *testing.M) {
	how := os.Getenv("BROWSERCHECK_STANDIN")
	if how == "" {
		os.Exit(m.Run())
	}
	a := os.Args[1:]
	if len(a) != 5 || a[0] != "check" || a[1] != "--framework" || a[3] != "--data" || filepath.Base(a[2]) != Framework {
		fmt.Fprintf(os.Stderr, "asked %q\n", a)
		os.Exit(2)
	}
	if err := os.WriteFile(filepath.Join(a[4], "x"), nil, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	switch how {
	case "noisy":
		fmt.Fprintln(os.Stderr, "[0101/INFO] hello")
	case "fails":
		fmt.Fprint(os.Stderr, "starting\nthe page stayed blank\n\n")
		os.Exit(1)
	case "silent":
		os.Exit(3)
	case "hangs":
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}

func TestRun(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for how, want := range map[string]string{"works": "", "noisy": "", "fails": "the page stayed blank", "silent": "exit status 3", "hangs": "it didn't finish within 2s"} {
		t.Setenv("BROWSERCHECK_STANDIN", how)
		o := Options{Program: self, Dir: "/runtime/browser/1.2.3", Data: filepath.Join(t.TempDir(), "data")}
		if how == "hangs" {
			o.Timeout = 2 * time.Second
		}
		res, err := Run(t.Context(), o)
		if err != nil || res.Why != want || (res.Failed == "") != (want == "") {
			t.Errorf("%s: %+v %v", how, res, err)
		}
	}
	// What can't be tried isn't the version's fault.
	if res, err := Run(t.Context(), Options{Program: filepath.Join(t.TempDir(), "none"), Data: t.TempDir()}); err == nil {
		t.Errorf("no program: %+v", res)
	}
	t.Setenv("BROWSERCHECK_STANDIN", "hangs")
	gone := errors.New("gone")
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(200*time.Millisecond, func() { cancel(gone) })
	if res, err := Run(ctx, Options{Program: self, Data: t.TempDir()}); !errors.Is(err, gone) {
		t.Errorf("cancelled: %+v %v", res, err)
	}
}

func TestProgram(t *testing.T) {
	t.Setenv(EnvProgram, "")
	if p, err := Program(); err == nil || !strings.Contains(err.Error(), "agentyard-browser") {
		t.Errorf("beside a test's program: %q %v", p, err)
	}
	t.Setenv(EnvProgram, "/x/y")
	if p, err := Program(); err != nil || p != "/x/y" {
		t.Errorf("%q %v", p, err)
	}
}
