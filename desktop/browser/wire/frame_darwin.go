package wire

import (
	"fmt"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Port gets or sends frames. It's a Mach port that the app registers under a
// name it makes up, which the engine looks up.
type Port uint32

// Frame says which picture shows a page now. A picture itself (an IOSurface,
// which stays in the GPU's memory) is passed the first time it's used.
type Frame struct {
	Page    int32
	Kind    int32 // FramePage…
	Picture int32
	// Where an open drop-down is, and either's size, in points.
	X, Y, W, H int32
}

// Kinds of frame.
const (
	FramePage   = iota // the page
	FramePopup         // its open drop-down list
	FrameNoMore        // the list closed
)

var (
	machMsg    func(m unsafe.Pointer, opt int32, send, rcv, name, timeout, notify uint32) int32
	checkIn    func(bootstrap uint32, name string, port *uint32) int32
	lookUp     func(bootstrap uint32, name string, port *uint32) int32
	deallocate func(task, port uint32) int32
	modRefs    func(task, port, right uint32, delta int32) int32
	createPort func(surface uintptr) uint32
	fromPort   func(port uint32) uintptr
	bootstrap  uint32
	self       uint32
)

func init() {
	lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	ios, err := purego.Dlopen("/System/Library/Frameworks/IOSurface.framework/IOSurface", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	purego.RegisterLibFunc(&machMsg, lib, "mach_msg")
	purego.RegisterLibFunc(&checkIn, lib, "bootstrap_check_in")
	purego.RegisterLibFunc(&lookUp, lib, "bootstrap_look_up")
	purego.RegisterLibFunc(&deallocate, lib, "mach_port_deallocate")
	purego.RegisterLibFunc(&modRefs, lib, "mach_port_mod_refs")
	purego.RegisterLibFunc(&createPort, ios, "IOSurfaceCreateMachPort")
	purego.RegisterLibFunc(&fromPort, ios, "IOSurfaceLookupFromMachPort")
	value := func(name string) uint32 {
		a, err := purego.Dlsym(lib, name)
		if err != nil {
			panic(err)
		}
		return **(**uint32)(unsafe.Pointer(&a))
	}
	bootstrap, self = value("bootstrap_port"), value("mach_task_self_")
}

// The messages, as <mach/message.h> lays them out.
type (
	header struct {
		bits, size, remote, local, voucher uint32
		id                                 int32
	}
	bare struct {
		header
		f Frame
	}
	// withPicture has one port in it (mach_msg_port_descriptor_t).
	withPicture struct {
		header
		count, port, pad  uint32
		pad2              uint16
		disposition, kind uint8
		f                 Frame
	}
)

const (
	copySend = 19 // MACH_MSG_TYPE_COPY_SEND
	moveSend = 17 // MACH_MSG_TYPE_MOVE_SEND
	hasPort  = 1 << 31

	optSend    = 1
	optReceive = 2
	optTimeout = 0x10 // MACH_SEND_TIMEOUT

)

// Listen makes the app's end.
func Listen(name string) (Port, error) {
	var p uint32
	if r := checkIn(bootstrap, name, &p); r != 0 {
		return 0, fmt.Errorf("registering the port for pictures: error %d", r)
	}
	return Port(p), nil
}

// Dial finds it, in the engine.
func Dial(name string) (Port, error) {
	var p uint32
	if r := lookUp(bootstrap, name, &p); r != 0 {
		return 0, fmt.Errorf("finding the app's port for pictures: error %d", r)
	}
	return Port(p), nil
}

// CloseListen ends the app's end, and with it a Receive that waits.
func (p Port) CloseListen() { modRefs(self, uint32(p), 1, -1) } // MACH_PORT_RIGHT_RECEIVE

// Send tells of a frame, with its picture (an IOSurfaceRef) if the app hasn't
// it yet, or 0. An app that doesn't answer loses the frame.
func (p Port) Send(f Frame, picture uintptr) error {
	var r int32
	if picture != 0 {
		port := createPort(picture)
		m := &withPicture{count: 1, port: port, disposition: moveSend, f: f}
		m.header = header{bits: hasPort | copySend, size: uint32(unsafe.Sizeof(*m)), remote: uint32(p)}
		if r = machMsg(unsafe.Pointer(m), optSend|optTimeout, m.size, 0, 0, 100, 0); r != 0 {
			deallocate(self, port)
		}
	} else {
		m := &bare{f: f}
		m.header = header{bits: copySend, size: uint32(unsafe.Sizeof(*m)), remote: uint32(p)}
		r = machMsg(unsafe.Pointer(m), optSend|optTimeout, m.size, 0, 0, 100, 0)
	}
	if r != 0 {
		return fmt.Errorf("sending a picture: error %#x", uint32(r))
	}
	return nil
}

// Receive waits for the next frame. Its picture, if it has one, is the
// caller's to release.
func (p Port) Receive() (f Frame, picture uintptr, err error) {
	b := new([32]uint64)
	m := unsafe.Pointer(b)
	if r := machMsg(m, optReceive, 0, uint32(unsafe.Sizeof(*b)), uint32(p), 0, 0); r != 0 {
		return f, 0, fmt.Errorf("waiting for a picture: error %#x", uint32(r))
	}
	if (*header)(m).bits&hasPort != 0 {
		w := (*withPicture)(m)
		f, picture = w.f, fromPort(w.port)
		deallocate(self, w.port)
	} else {
		f = (*bare)(m).f
	}
	runtime.KeepAlive(b)
	return f, picture, nil
}
