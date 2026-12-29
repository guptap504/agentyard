package sys

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// What a killed program started ends with it, also what it detached.
func TestRunWholeEndsHelpers(t *testing.T) {
	if os.Getenv("PROC_WHOLE_PARENT") != "" {
		time.Sleep(300 * time.Millisecond) // the job is there by then
		c := exec.Command("ping.exe", "-n", "60", "127.0.0.1")
		c.SysProcAttr = &windows.SysProcAttr{CreationFlags: detachedProcess | windows.CREATE_NEW_PROCESS_GROUP}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("child %d\n", c.Process.Pid)
		select {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := CommandContext(ctx, os.Args[0], "-test.run=TestRunWholeEndsHelpers")
	p.Env = append(os.Environ(), "PROC_WHOLE_PARENT=1")
	out, err := p.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	pid := make(chan int, 1)
	go func() {
		line, _ := bufio.NewReader(out).ReadString('\n')
		n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "child ")))
		pid <- n
	}()
	done := make(chan error, 1)
	go func() { done <- RunWhole(p) }()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(<-pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	cancel()
	if err := <-done; err == nil {
		t.Error("it was killed, and says nothing of it")
	}
	if r, _ := windows.WaitForSingleObject(h, 5000); r != windows.WAIT_OBJECT_0 {
		t.Error("the helper runs on")
	}
}
