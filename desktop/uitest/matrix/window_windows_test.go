package matrix

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/guptap504/agentyard/internal/harness"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// TestRealWindow has the app open real windows, for a locked screen: how long
// a start takes, a second one while it runs, one after it was killed, and how
// soon it says that a harness ends as it starts, with a notification of the
// system's.
func TestRealWindow(t *testing.T) {
	if os.Getenv("AGENTYARD_MATRIX_REAL") == "" {
		t.Skip("AGENTYARD_MATRIX_REAL isn't set: it opens windows")
	}
	w := newWorld(t, []string{"one"})
	w.shown = true
	opens := func(what string) {
		t.Helper()
		at := time.Now()
		w.open()
		if err := w.until(20*time.Second, "the window", func() (bool, string) {
			title := windowOf(w.cmd.Process.Pid)
			return title != "", "none that shows"
		}); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: its window shows, and it answers, after %.1f s", what, time.Since(at).Seconds())
	}
	opens("the first start")
	time.Sleep(3 * time.Second)
	w.picture("window")

	second := w.command(w.app)
	at := time.Now()
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	late := time.AfterFunc(30*time.Second, func() { _ = second.Process.Kill() })
	if err := second.Wait(); err != nil {
		t.Errorf("a second start: %v", err)
	}
	late.Stop()
	t.Logf("a second start gave way after %.1f s", time.Since(at).Seconds())
	if _, err := w.c.Tree(); err != nil {
		t.Fatalf("the first one after that: %v", err)
	}

	_ = w.cmd.Process.Kill()
	<-w.exit
	w.c.Close()
	opens("a start after it was killed")

	front := func() string {
		var all json.RawMessage
		_ = w.c.Call("windows", map[string]any{}, &all)
		var of uint32
		h := windows.GetForegroundWindow()
		_, _ = windows.GetWindowThreadProcessId(h, &of)
		return fmt.Sprintf("the app is %d, in front is %d (window %#x): %s", w.cmd.Process.Pid, of, h, all)
	}
	t.Log(front())

	h := harness.DefaultName()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(self, w.in("b", exe(h))); err != nil {
		t.Fatal(err)
	}
	w.put(w.in("b", exe(h))+".dies", os.Getenv("AGENTYARD_MATRIX_REAL"))
	c := cell{Name: "one", Harness: h, Isolation: "none", Login: "api_key"}
	if _, _, err := w.project(c); err != nil {
		t.Fatal(err)
	}
	w.put(w.in("m", "mesh.yaml"), fmt.Sprintf("version: 1\nprojects:\n  one:\n    path: '%s'\n    isolation: none\n    harness: %s\n    auth: {%s: {api_key: 'file:%s'}}\n", w.in("w", "one"), h, h, w.keyFile(c)))
	at = time.Now()
	out, err := w.ay("up", "one")
	t.Logf("a harness that ends as it starts: up came back after %.1f s: %v %s", time.Since(at).Seconds(), err, strings.TrimSpace(out))
	if err := w.becomes("one", time.Minute, "error"); err != nil {
		t.Fatal(err)
	}
	took := time.Since(at)
	t.Logf("its agent is in error after %.1f s", took.Seconds())
	if took > 25*time.Second {
		t.Error("that's late")
	}
	time.Sleep(4 * time.Second)
	w.picture("failed")
	if s := w.texts(); !strings.Contains(s, "one") {
		t.Errorf("the app doesn't show the agent:\n%s", s)
	} else if strings.Contains(s, "one failed") {
		t.Errorf("the app shows the failure itself: Windows took no notification")
	}
	t.Logf("Windows has known an icon of the app in its notification area: %v", iconOf(w.app))
	if t.Failed() {
		t.Log(front())
		t.Logf("on screen:\n%s", w.texts())
	}
}

// windowOf is the title of the window of pid that shows, "" for none.
func windowOf(pid int) (title string) {
	text := windows.NewLazySystemDLL("user32.dll").NewProc("GetWindowTextW")
	_ = windows.EnumWindows(syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var of uint32
		_, _ = windows.GetWindowThreadProcessId(h, &of)
		if int(of) != pid || !windows.IsWindowVisible(h) {
			return 1
		}
		var b [200]uint16
		_, _, _ = text.Call(uintptr(h), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
		if s := windows.UTF16ToString(b[:]); s != "" {
			title = s
			return 0
		}
		return 1
	}), nil)
	return title
}

// iconOf says whether Windows 11 lists app among those that had an icon in the
// notification area, as one that shows a notification does.
func iconOf(app string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Control Panel\NotifyIconSettings`, registry.READ)
	if err != nil {
		return false
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	for _, n := range names {
		s, err := registry.OpenKey(k, n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		at, _, _ := s.GetStringValue("ExecutablePath")
		s.Close()
		if strings.EqualFold(at, app) {
			return true
		}
	}
	return false
}
