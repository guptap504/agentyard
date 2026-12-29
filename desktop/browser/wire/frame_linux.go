package wire

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Port gets or sends frames. It's a socket under a name that the app makes up,
// which the engine opens: an abstract one, that leaves no file behind.
type Port = *port

type port struct {
	listen *net.UnixListener // the app's end, until the engine is there

	mu     sync.Mutex
	conn   *net.UnixConn
	closed bool
}

const frameSize = int(unsafe.Sizeof(Frame{}))

func path(name string) *net.UnixAddr { return &net.UnixAddr{Name: "@" + name, Net: "unixpacket"} }

// Listen makes the app's end.
func Listen(name string) (Port, error) {
	l, err := net.ListenUnix("unixpacket", path(name))
	if err != nil {
		return nil, fmt.Errorf("making the socket for pictures: %w", err)
	}
	return &port{listen: l}, nil
}

// Dial finds it, in the engine.
func Dial(name string) (Port, error) {
	conn, err := net.DialUnix("unixpacket", nil, path(name))
	if err != nil {
		return nil, fmt.Errorf("finding the app's socket for pictures: %w", err)
	}
	if !ours(conn) {
		conn.Close()
		return nil, errors.New("the socket for pictures is another user's")
	}
	return &port{conn: conn}, nil
}

// ours reports whether this user has the other end: anybody on the computer
// can open such a socket.
func ours(conn *net.UnixConn) bool {
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	_ = raw.Control(func(fd uintptr) {
		u, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		ok = err == nil && int(u.Uid) == os.Getuid()
	})
	return ok
}

// CloseListen ends the app's end, and with it a Receive that waits.
func (p Port) CloseListen() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.listen != nil {
		p.listen.Close()
	}
	if p.conn != nil {
		p.conn.Close()
	}
}

// meet waits for the engine.
func (p Port) meet() error {
	for {
		conn, err := p.listen.AcceptUnix()
		if err != nil {
			return err
		}
		if !ours(conn) {
			conn.Close()
			continue
		}
		p.listen.Close() // there's one engine
		p.mu.Lock()
		defer p.mu.Unlock()
		p.conn = conn
		if p.closed {
			conn.Close()
		}
		return nil
	}
}

// Send tells of a frame, with its picture (a file) if the app hasn't it yet, or
// 0. The file stays the caller's. An app that doesn't answer loses the frame.
func (p Port) Send(f Frame, picture uintptr) error {
	var with []byte
	if picture != 0 {
		with = syscall.UnixRights(int(picture))
	}
	_ = p.conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	if _, _, err := p.conn.WriteMsgUnix(unsafe.Slice((*byte)(unsafe.Pointer(&f)), frameSize), with, nil); err != nil {
		return fmt.Errorf("sending a picture: %w", err)
	}
	return nil
}

// Receive waits for the next frame. Its picture, if it has one, is a file that
// the caller closes.
func (p Port) Receive() (f Frame, picture uintptr, err error) {
	if p.conn == nil {
		if err := p.meet(); err != nil {
			return f, 0, err
		}
	}
	with := make([]byte, syscall.CmsgSpace(4))
	n, more, _, _, err := p.conn.ReadMsgUnix(unsafe.Slice((*byte)(unsafe.Pointer(&f)), frameSize), with)
	if more > 0 {
		if m, err := syscall.ParseSocketControlMessage(with[:more]); err == nil && len(m) > 0 {
			if fds, err := syscall.ParseUnixRights(&m[0]); err == nil && len(fds) > 0 {
				picture = uintptr(fds[0])
			}
		}
	}
	if err != nil || n != frameSize {
		if picture != 0 {
			_ = syscall.Close(int(picture))
		}
		return f, 0, fmt.Errorf("waiting for a picture: %d bytes: %w", n, err)
	}
	return f, picture, nil
}
