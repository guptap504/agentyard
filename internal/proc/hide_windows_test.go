package proc

import (
	"os/exec"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// The constants the rule is tested with are Windows' own.
func TestFlagsAreWindows(t *testing.T) {
	if createNoWindow != windows.CREATE_NO_WINDOW || detachedProcess != windows.DETACHED_PROCESS || createNewConsole != windows.CREATE_NEW_CONSOLE {
		t.Fatal("the creation flags differ from golang.org/x/sys/windows'")
	}
}

func TestHideWithoutConsole(t *testing.T) {
	was := hasConsole
	defer func() { hasConsole = was }()

	hasConsole = func() bool { return false }
	c := Command("cmd.exe", "/c", "exit")
	if c.SysProcAttr == nil || c.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("with no console, a child has no CREATE_NO_WINDOW: %+v", c.SysProcAttr)
	}
	d := exec.Command("cmd.exe")
	d.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	if Hide(d).SysProcAttr.CreationFlags != windows.DETACHED_PROCESS {
		t.Fatal("a detached child was changed")
	}

	hasConsole = func() bool { return true }
	if c := Command("cmd.exe"); c.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW != 0 {
		t.Fatal("with a console, a child is hidden from it")
	}
}

// A test binary runs in a console (go test's); a child it starts through
// proc shares it, and runs.
func TestRunsInConsole(t *testing.T) {
	if !hasConsole() {
		t.Skip("no console")
	}
	if err := Command("cmd.exe", "/c", "exit", "0").Run(); err != nil {
		t.Fatal(err)
	}
}
