package sys

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// DialPipe reaches a pipe server, and the connection is a stream both ways.
func TestDialEcho(t *testing.T) {
	path := fmt.Sprintf(`\\.\pipe\agentyard-npipe-test-%d`, os.Getpid())
	p, _ := windows.UTF16PtrFromString(path)
	srv, err := windows.CreateNamedPipe(p, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		if err := windows.ConnectNamedPipe(srv, nil); err != nil && err != windows.ERROR_PIPE_CONNECTED {
			done <- err
			return
		}
		f := os.NewFile(uintptr(srv), path)
		defer f.Close()
		buf := make([]byte, 5)
		if _, err := io.ReadFull(f, buf); err != nil {
			done <- err
			return
		}
		_, err := f.Write(append([]byte("echo:"), buf...))
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialPipe(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 10)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "echo:hello" {
		t.Fatalf("read %q, %v", got, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The server has closed: the next read is EOF, not an error.
	if _, err := c.Read(got); err != io.EOF {
		t.Errorf("after close: %v", err)
	}
}
