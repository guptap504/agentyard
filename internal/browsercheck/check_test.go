package browsercheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	if len(a) == 1 && a[0] == "able" && how == "fails" {
		fmt.Fprintln(os.Stderr, "noise\nagentyard-browser: it has no sandbox")
		os.Exit(1)
	} else if len(a) == 1 && a[0] == "able" {
		os.Exit(0)
	}
	if how == "ads" && len(a) == 7 && a[5] == "--ads" && a[6] == "/runtime/ublock/1" {
		fmt.Fprintln(os.Stderr, "agentyard-browser: the ad on it wasn't stopped")
		os.Exit(1)
	}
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
		fmt.Fprint(os.Stderr, "starting\nagentyard-browser: the page stayed blank\nmore noise\n\n")
		os.Exit(1)
	case "crashes":
		fmt.Fprint(os.Stderr, "[0101/INFO] hello\nSIGTRAP: trace trap\nPC=0x1\n\ngoroutine 1:\nx.go:1\n")
		os.Exit(2)
	case "talks":
		fmt.Fprint(os.Stderr, "something is\nwrong\n")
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
	for how, want := range map[string]string{"works": "", "noisy": "", "fails": "the page stayed blank", "silent": "exit status 3", "crashes": "Chromium crashed (SIGTRAP: trace trap)", "talks": "wrong", "hangs": "it didn't finish within 2s"} {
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
	t.Setenv("BROWSERCHECK_STANDIN", "ads")
	if res, err := Run(t.Context(), Options{Program: self, Dir: "/runtime/browser/1.2.3", Ads: "/runtime/ublock/1", Data: t.TempDir()}); err != nil || res.Failed != "it blocks an ad" || res.Why != "the ad on it wasn't stopped" {
		t.Errorf("an ad blocker: %+v %v", res, err)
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

func TestAble(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BROWSERCHECK_STANDIN", "works")
	if err := Able(t.Context(), self); err != nil {
		t.Error(err)
	}
	t.Setenv("BROWSERCHECK_STANDIN", "fails")
	err = Able(t.Context(), self)
	if runtime.GOOS != "linux" {
		if err != nil {
			t.Error(err)
		}
		return
	}
	if err == nil || err.Error() != "it has no sandbox" {
		t.Error(err)
	}
	// What a program made for glibc is on Alpine.
	foreign := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(foreign, []byte("#!/lib/no-such-loader\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Able(t.Context(), foreign); err == nil || !strings.Contains(err.Error(), "glibc") {
		t.Error(err)
	}
}

// A library is run as CEF's own program, with a copy of itself beside it.
func TestStart(t *testing.T) {
	if p, err := Start("/x/agentyard-browser", "/none"); err != nil || p != "/x/agentyard-browser" {
		t.Errorf("a program: %q %v", p, err)
	}
	from, fw := filepath.Join(t.TempDir(), "agentyard-browser.dll"), t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(from, "one")
	if p, err := Start(from, fw); err == nil {
		t.Errorf("without bootstrap.exe: %q", p)
	}
	write(filepath.Join(fw, "bootstrap.exe"), "boot")
	write(filepath.Join(fw, "libcef.dll"), "cef")
	is := func(want string) string {
		t.Helper()
		exe, err := Start(from, fw)
		if err != nil {
			t.Fatal(err)
		}
		boot, _ := os.ReadFile(exe)
		lib, _ := os.ReadFile(strings.TrimSuffix(exe, ".exe") + ".dll")
		if filepath.Dir(exe) != fw || string(boot) != "boot" || string(lib) != want {
			t.Errorf("%s: %q %q", exe, boot, lib)
		}
		if all, _ := filepath.Glob(filepath.Join(fw, "*")); len(all) != 4 {
			t.Errorf("%q", all)
		}
		return exe
	}
	one := is("one")
	if is("one") != one {
		t.Error("another name for the same")
	}
	write(strings.TrimSuffix(one, ".exe")+".dll", "half")
	is("one")
	write(from, "two")
	if is("two") == one {
		t.Error("the same name for another")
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
