package npipe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Dial opens a connection to the named pipe at path (\\.\pipe\name),
// waiting while every instance of it is busy, until ctx ends.
func Dial(ctx context.Context, path string) (net.Conn, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	for {
		h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			// An overlapped handle: Go's poller does its I/O, so reads and
			// writes can run at once, and Close ends a blocked read.
			return &conn{f: os.NewFile(uintptr(h), path), path: path}, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, fmt.Errorf("connecting to %s: %w", path, err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// conn is a named pipe client as a net.Conn.
type conn struct {
	f    *os.File
	path string
}

func (c *conn) Read(b []byte) (int, error) {
	n, err := c.f.Read(b)
	if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
		err = io.EOF
	}
	return n, err
}
func (c *conn) Write(b []byte) (int, error)        { return c.f.Write(b) }
func (c *conn) Close() error                       { return c.f.Close() }
func (c *conn) LocalAddr() net.Addr                { return addr(c.path) }
func (c *conn) RemoteAddr() net.Addr               { return addr(c.path) }
func (c *conn) SetDeadline(t time.Time) error      { return c.f.SetDeadline(t) }
func (c *conn) SetReadDeadline(t time.Time) error  { return c.f.SetReadDeadline(t) }
func (c *conn) SetWriteDeadline(t time.Time) error { return c.f.SetWriteDeadline(t) }

type addr string

func (a addr) Network() string { return "npipe" }
func (a addr) String() string  { return string(a) }
