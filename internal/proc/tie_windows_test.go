package proc

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// A child that waits for nothing ends when its parent is killed.
func TestTiedChildEndsWithItsParent(t *testing.T) {
	sleep := func() *exec.Cmd { return Command("ping.exe", "-n", "60", "127.0.0.1") }
	if os.Getenv("PROC_TIED_PARENT") != "" {
		c := sleep()
		if err := StartTied(c); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("child %d\n", c.Process.Pid)
		select {}
	}
	p := Command(os.Args[0], "-test.run=TestTiedChildEndsWithItsParent")
	p.Env = append(os.Environ(), "PROC_TIED_PARENT=1")
	out, err := p.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	pid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "child ")))
	if err != nil {
		p.Process.Kill()
		t.Fatalf("the parent said %q", line)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	p.Process.Kill()
	p.Wait()
	if r, _ := windows.WaitForSingleObject(h, 5000); r != windows.WAIT_OBJECT_0 {
		t.Error("the child runs on")
	}
}
