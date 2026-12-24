package lasting

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSocketFileDeleted(t *testing.T) {
	Every = 10 * time.Millisecond
	dir, err := os.MkdirTemp("", "ay") // short enough for a socket's path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	l, err := Unix(path)
	if err != nil {
		t.Skip(err)
	}
	ended := make(chan error, 1)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				ended <- err
				return
			}
			c.Write([]byte("hi"))
			c.Close()
		}
	}()
	for range 3 {
		os.Remove(path)
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if c, err := net.Dial("unix", path); err == nil {
				b := make([]byte, 2)
				if _, err := c.Read(b); err != nil {
					t.Error(err)
				}
				c.Close()
				break
			}
			if time.Now().After(end) {
				t.Fatal("nobody reaches it")
			}
		}
	}
	l.Close()
	if err := <-ended; !errors.Is(err, net.ErrClosed) {
		t.Error(err)
	}
	if _, err := os.Lstat(path); err == nil {
		t.Error("closed, its file is still there")
	}
}

type flaky struct {
	net.Listener
	fails int
}

func (f *flaky) Accept() (net.Conn, error) {
	if f.fails--; f.fails >= 0 {
		return nil, errors.New("too many open files")
	}
	a, _ := net.Pipe()
	return a, nil
}

func TestAcceptFailsForAMoment(t *testing.T) {
	if c, err := Keep(&flaky{fails: 2}).Accept(); err != nil || c == nil {
		t.Error(err)
	}
}
