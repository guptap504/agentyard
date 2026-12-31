package mygo

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// This binary, run again, is an app that opens a folder chooser: "quit"
// quits with it open, "wait" ends as the chooser does, "stay" says after a
// while that it's still open.
func init() {
	mode := os.Getenv("AGENTYARD_TEST_CHOOSER")
	if mode == "" {
		return
	}
	App.WhenReady(func() {
		w := NewWindow(WindowOptions{Title: "t", Width: 400, Height: 300, URL: "about:blank"})
		time.AfterFunc(time.Second, func() {
			fmt.Println("opening")
			_, _ = Dialog.Open(OpenDialogOptions{Parent: w, Directory: true})
			if mode != "quit" {
				fmt.Println("ended")
				os.Exit(0)
			}
		})
		switch mode {
		case "quit":
			time.AfterFunc(3*time.Second, App.Quit)
		default:
			time.AfterFunc(12*time.Second, func() {
				fmt.Println("still open")
				os.Exit(0)
			})
		}
	})
	if App.Run() != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

func display(t *testing.T) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("no display")
	}
}

func TestQuitUnderAFileDialog(t *testing.T) {
	display(t)
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "AGENTYARD_TEST_CHOOSER=quit")
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v\n%.2000s", err, out)
	}
}

// The desktop portal ends with its file dialog open: the dialog ends too,
// for GTK holds the window's input as long. A dialog of GTK's own stays.
func TestPortalGoneUnderItsFileDialog(t *testing.T) {
	display(t)
	portal := "/usr/libexec/xdg-desktop-portal"
	if _, err := os.Stat(portal + "-gtk"); err != nil {
		t.Skip("no desktop portal")
	}
	bus := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address")
	r, err := bus.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = bus.Process.Kill(); _ = bus.Wait() }()
	addr, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "DBUS_SESSION_BUS_ADDRESS="+strings.TrimSpace(addr), "XDG_CURRENT_DESKTOP=GNOME")
	for _, c := range []struct{ mode, debug, want string }{
		{"wait", "", "ended"},
		{"stay", "no-portals", "still open"},
	} {
		front := exec.Command(portal, "-r")
		front.Env = env
		if err := front.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		app := exec.Command(os.Args[0])
		app.Env = append(env, "AGENTYARD_TEST_CHOOSER="+c.mode, "GDK_DEBUG="+c.debug)
		out, err := app.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Start(); err != nil {
			t.Fatal(err)
		}
		var said []string
		for l := bufio.NewScanner(out); l.Scan(); {
			said = append(said, l.Text())
			if l.Text() == "opening" {
				time.AfterFunc(3*time.Second, func() { _ = front.Process.Kill() })
			}
		}
		if err := app.Wait(); err != nil || len(said) == 0 || said[len(said)-1] != c.want {
			t.Errorf("GDK_DEBUG=%q: %q, %v; want %q", c.debug, said, err, c.want)
		}
		_ = front.Process.Kill()
		_ = front.Wait()
	}
}
