package wire

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The engine can't have golang.org/x/sys/windows, which has package net with it
// (cef.System says why).
var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	createEvent         = kernel32.NewProc("CreateEventW")
	setEvent            = kernel32.NewProc("SetEvent")
	createNamedPipe     = kernel32.NewProc("CreateNamedPipeW")
	connectNamedPipe    = kernel32.NewProc("ConnectNamedPipe")
	getOverlappedResult = kernel32.NewProc("GetOverlappedResult")
	waitForAny          = kernel32.NewProc("WaitForMultipleObjects")
	clientProcess       = kernel32.NewProc("GetNamedPipeClientProcessId")
)

// event makes an event that stays set.
func event() (syscall.Handle, error) {
	h, _, err := createEvent.Call(0, 1, 0, 0)
	if h == 0 {
		return 0, err
	}
	return syscall.Handle(h), nil
}

// Port gets or sends frames. It's a named pipe under a name that the app makes
// up, which the engine opens.
type Port = *port

type port struct {
	mu     sync.Mutex
	h      syscall.Handle // the app's end, until the engine is there
	stop   syscall.Handle // an event: it's closed
	closed bool
	engine syscall.Handle // its process
	pipe   *os.File
}

// message is one, whole. A picture is a handle of the engine's process, which
// the app takes over.
type message struct {
	picture uint64
	f       Frame
}

const messageSize = int(unsafe.Sizeof(message{}))

func path(name string) string { return `\\.\pipe\` + name }

// Listen makes the app's end.
func Listen(name string) (Port, error) {
	n, err := syscall.UTF16PtrFromString(path(name))
	if err != nil {
		return nil, err
	}
	const (
		duplex, first    = 3, 0x80000 // PIPE_ACCESS_DUPLEX, FILE_FLAG_FIRST_PIPE_INSTANCE
		messages, noNets = 4 | 2, 8   // PIPE_TYPE_MESSAGE and PIPE_READMODE_MESSAGE, PIPE_REJECT_REMOTE_CLIENTS
	)
	r, _, err := createNamedPipe.Call(uintptr(unsafe.Pointer(n)), duplex|first|syscall.FILE_FLAG_OVERLAPPED, messages|noNets, 1, 4096, 4096, 0, 0)
	h := syscall.Handle(r)
	if h == syscall.InvalidHandle {
		return nil, fmt.Errorf("making the pipe for pictures: %w", err)
	}
	stop, err := event()
	if err != nil {
		_ = syscall.CloseHandle(h)
		return nil, err
	}
	return &port{h: h, stop: stop}, nil
}

// Dial finds it, in the engine.
func Dial(name string) (Port, error) {
	n, err := syscall.UTF16PtrFromString(path(name))
	if err != nil {
		return nil, err
	}
	const identify = 0x100000 | 1<<16 // SECURITY_SQOS_PRESENT, SECURITY_IDENTIFICATION: whoever listens can't act as us
	h, err := syscall.CreateFile(n, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED|identify, 0)
	if err != nil {
		return nil, fmt.Errorf("finding the app's pipe for pictures: %w", err)
	}
	return &port{pipe: os.NewFile(uintptr(h), "pictures")}, nil
}

// CloseListen ends the app's end, and with it a Receive that waits.
func (p Port) CloseListen() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	_, _, _ = setEvent.Call(uintptr(p.stop))
	if p.pipe != nil {
		p.pipe.Close()
	}
}

// meet waits for the engine.
func (p Port) meet() error {
	came, err := event()
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(came)
	wait := &syscall.Overlapped{HEvent: came}
	const already, forever = syscall.Errno(535), 0xffffffff // ERROR_PIPE_CONNECTED, INFINITE
	const takeHandles = 0x40                                // PROCESS_DUP_HANDLE
	r, _, err := connectNamedPipe.Call(uintptr(p.h), uintptr(unsafe.Pointer(wait)))
	switch {
	case r != 0 || err == already:
	case err == syscall.ERROR_IO_PENDING:
		either := [2]syscall.Handle{came, p.stop}
		if at, _, _ := waitForAny.Call(2, uintptr(unsafe.Pointer(&either)), 0, forever); at != 0 {
			_ = syscall.CancelIoEx(p.h, wait)
			var n uint32
			_, _, _ = getOverlappedResult.Call(uintptr(p.h), uintptr(unsafe.Pointer(wait)), uintptr(unsafe.Pointer(&n)), 1) // wait is Go's again after this
			_ = syscall.CloseHandle(p.h)
			return errors.New("the pipe for pictures was closed")
		}
	default:
		_ = syscall.CloseHandle(p.h)
		return err
	}
	var pid uint32
	if r, _, _ := clientProcess.Call(uintptr(p.h), uintptr(unsafe.Pointer(&pid))); r != 0 {
		p.engine, _ = syscall.OpenProcess(takeHandles, false, pid)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pipe = os.NewFile(uintptr(p.h), "pictures")
	if p.closed {
		p.pipe.Close()
	}
	return nil
}

// Send tells of a frame, with a handle to its picture if the app hasn't it
// yet, or 0. An app that doesn't answer loses the frame.
func (p Port) Send(f Frame, picture uintptr) error {
	m := &message{uint64(picture), f}
	_ = p.pipe.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := p.pipe.Write(unsafe.Slice((*byte)(unsafe.Pointer(m)), messageSize)); err != nil {
		if picture != 0 {
			_ = syscall.CloseHandle(syscall.Handle(picture))
		}
		return fmt.Errorf("sending a picture: %w", err)
	}
	return nil
}

// Receive waits for the next frame. Its picture, if it has one, is a handle
// that the caller closes.
func (p Port) Receive() (f Frame, picture uintptr, err error) {
	if p.pipe == nil {
		if err := p.meet(); err != nil {
			return f, 0, err
		}
	}
	m := new(message)
	if n, err := p.pipe.Read(unsafe.Slice((*byte)(unsafe.Pointer(m)), messageSize)); err != nil || n != messageSize {
		if p.engine != 0 {
			_ = syscall.CloseHandle(p.engine)
			p.engine = 0
		}
		return f, 0, fmt.Errorf("waiting for a picture: %d bytes: %w", n, err)
	}
	if m.picture != 0 {
		var h syscall.Handle
		self, _ := syscall.GetCurrentProcess()
		if err := syscall.DuplicateHandle(p.engine, syscall.Handle(m.picture), self, &h, 0, false, syscall.DUPLICATE_SAME_ACCESS|syscall.DUPLICATE_CLOSE_SOURCE); err == nil {
			picture = uintptr(h)
		}
	}
	return m.f, picture, nil
}
