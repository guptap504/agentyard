package mygo

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// This binary, run again, is an app that quits with its folder chooser open.
func init() {
	if os.Getenv("AGENTYARD_TEST_CHOOSER") == "" {
		return
	}
	App.WhenReady(func() {
		w := NewWindow(WindowOptions{Title: "t", Width: 400, Height: 300, URL: "about:blank"})
		time.AfterFunc(time.Second, func() { _, _ = Dialog.Open(OpenDialogOptions{Parent: w, Directory: true}) })
		time.AfterFunc(3*time.Second, App.Quit)
	})
	if App.Run() != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

func TestQuitUnderAFileDialog(t *testing.T) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("no display")
	}
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "AGENTYARD_TEST_CHOOSER=1")
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v\n%.2000s", err, out)
	}
}
