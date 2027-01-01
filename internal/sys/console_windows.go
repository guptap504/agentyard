// Pseudo-consoles: StartConsole runs a program in a Windows pseudo-console
// of its own (nothing here on other systems, which have pseudo-terminals).
//
// A pseudo-console isn't a pipe: a conhost process reads what the program
// writes, and writes what a terminal should read. Which conhost matters.
// The one in Windows (up to 11 24H2 at least) keeps a screen of its own and
// draws that for the terminal: images, which it doesn't know, are lost.
// OpenConsole, Microsoft's newer build of it, which Rex ships beside
// rex.exe and runs its own windows in, passes on what the program wrote.
// StartConsole takes either.

package sys

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Console is a program in a pseudo-console. Read gives its output, to
// io.EOF once the console closed; Write types into it.
type Console struct {
	in, out *os.File
	process windows.Handle

	mu   sync.Mutex
	host consoleHost // nil once closed
}

// consoleHost is what keeps a pseudo-console.
type consoleHost interface {
	handle() windows.Handle // the HPCON
	resize(windows.Coord) error
	close()
}

// StartConsole runs argv in a new pseudo-console of cols by rows. openConsole is
// the OpenConsole.exe that hosts it; "" is Windows' own.
func StartConsole(openConsole string, argv []string, cols, rows int) (*Console, error) {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return nil, err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	c := &Console{in: inW, out: outR}
	size := coord(cols, rows)
	if openConsole != "" {
		c.host, err = startOpenConsole(openConsole, size, inR, outW)
	} else {
		c.host, err = startSystem(size, inR, outW)
	}
	// The console has its own copies of its ends.
	inR.Close()
	outW.Close()
	if err == nil {
		err = c.spawn(append([]string{path}, argv[1:]...))
	}
	if err != nil {
		c.Close()
		outR.Close()
		return nil, err
	}
	return c, nil
}

func (c *Console) spawn(argv []string) error {
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	// The attribute's value is the handle itself, not a pointer to it.
	h := c.host.handle()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&h)), unsafe.Sizeof(h)); err != nil {
		return err
	}
	// Empty standard handles, or the program would share this process's
	// where those are pipes, and write past the pseudo-console.
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags = windows.STARTF_USESTDHANDLES
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return err
	}
	var made windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &made); err != nil {
		return fmt.Errorf("starting %s: %w", argv[0], err)
	}
	windows.CloseHandle(made.Thread)
	c.process = made.Process
	return nil
}

func (c *Console) Read(b []byte) (int, error)  { return c.out.Read(b) }
func (c *Console) Write(b []byte) (int, error) { return c.in.Write(b) }

// Resize sets the console's size.
func (c *Console) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.host == nil {
		return os.ErrClosed
	}
	return c.host.resize(coord(cols, rows))
}

// Wait waits for the program and gives its exit code. What it started may
// still run in the console: Close ends that.
func (c *Console) Wait() (int, error) {
	if _, err := windows.WaitForSingleObject(c.process, windows.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	err := windows.GetExitCodeProcess(c.process, &code)
	return int(code), err
}

// Kill ends the program.
func (c *Console) Kill() error { return windows.TerminateProcess(c.process, 1) }

// Close closes the console: Windows tells what still runs in it, as when a
// console window closes, and ends it. It may wait until the output is read.
func (c *Console) Close() {
	c.mu.Lock()
	h := c.host
	c.host = nil
	c.mu.Unlock()
	c.in.Close()
	if h != nil {
		h.close()
	}
}

func coord(cols, rows int) windows.Coord {
	return windows.Coord{X: int16(max(1, min(cols, 0x7fff))), Y: int16(max(1, min(rows, 0x7fff)))}
}

// systemConsole is a pseudo-console of Windows' own.
type systemConsole windows.Handle

func startSystem(size windows.Coord, in, out *os.File) (consoleHost, error) {
	var h windows.Handle
	if err := windows.CreatePseudoConsole(size, windows.Handle(in.Fd()), windows.Handle(out.Fd()), 0, &h); err != nil {
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}
	return systemConsole(h), nil
}

func (s systemConsole) handle() windows.Handle { return windows.Handle(s) }
func (s systemConsole) resize(c windows.Coord) error {
	return windows.ResizePseudoConsole(windows.Handle(s), c)
}
func (s systemConsole) close() { windows.ClosePseudoConsole(windows.Handle(s)) }

// openConsole is a pseudo-console hosted by an OpenConsole.exe. It is what
// Windows' CreatePseudoConsole makes, and an HPCON points at: Microsoft's
// conpty.dll, which runs OpenConsole the same way, relies on that too
// (src/winconpty in github.com/microsoft/terminal).
type openConsole struct {
	signal    windows.Handle // a pipe to the console: its size; its end closes it
	reference windows.Handle // the console, for a program to be started in
	process   windows.Handle
}

func startOpenConsole(exe string, size windows.Coord, in, out *os.File) (_ consoleHost, err error) {
	// The console's own end of the console driver, then a client's.
	server, err := openDevice(0, `\Device\ConDrv\Server`, windows.GENERIC_ALL, true, 0)
	if err != nil {
		return nil, fmt.Errorf("the console driver: %w", err)
	}
	defer windows.CloseHandle(server)
	o := &openConsole{}
	defer func() {
		if err != nil {
			o.close()
		}
	}()
	o.reference, err = openDevice(server, `\Reference`, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.SYNCHRONIZE, false, windows.FILE_SYNCHRONOUS_IO_NONALERT)
	if err != nil {
		return nil, fmt.Errorf("the console driver: %w", err)
	}
	var signal windows.Handle
	if err := windows.CreatePipe(&signal, &o.signal, nil, 0); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(signal)
	if err := windows.SetHandleInformation(signal, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		return nil, err
	}
	cmd := Command(exe)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: fmt.Sprintf(`%s --headless --width %d --height %d --signal 0x%x --server 0x%x`,
			syscall.EscapeArg(exe), size.X, size.Y, uintptr(signal), uintptr(server)),
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(signal), syscall.Handle(server)},
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	err = cmd.Process.WithHandle(func(h uintptr) {
		p := windows.CurrentProcess()
		_ = windows.DuplicateHandle(p, windows.Handle(h), p, &o.process, 0, false, windows.DUPLICATE_SAME_ACCESS)
	})
	cmd.Process.Release()
	if err != nil {
		return nil, err
	}
	return o, nil
}

func (o *openConsole) handle() windows.Handle { return windows.Handle(unsafe.Pointer(o)) }

func (o *openConsole) resize(c windows.Coord) error {
	b := binary.LittleEndian.AppendUint16(nil, 8) // PTY_SIGNAL_RESIZE_WINDOW
	b = binary.LittleEndian.AppendUint16(b, uint16(c.X))
	b = binary.LittleEndian.AppendUint16(b, uint16(c.Y))
	var n uint32
	return windows.WriteFile(o.signal, b, &n, nil)
}

// close has the console end what runs in it, and then itself.
func (o *openConsole) close() {
	for _, h := range []*windows.Handle{&o.signal, &o.reference, &o.process} {
		if *h != 0 {
			windows.CloseHandle(*h)
			*h = 0
		}
	}
}

var ntOpenFile = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtOpenFile")

// openDevice opens name, in dir when there is one.
func openDevice(dir windows.Handle, name string, access uint32, inherit bool, options uint32) (windows.Handle, error) {
	s, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := &windows.OBJECT_ATTRIBUTES{RootDirectory: dir, ObjectName: s, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(*oa))
	if inherit {
		oa.Attributes |= windows.OBJ_INHERIT
	}
	var h windows.Handle
	var io windows.IO_STATUS_BLOCK
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	st, _, _ := ntOpenFile.Call(uintptr(unsafe.Pointer(&h)), uintptr(access), uintptr(unsafe.Pointer(oa)), uintptr(unsafe.Pointer(&io)), share, uintptr(options))
	runtime.KeepAlive(s)
	if st != 0 {
		return 0, windows.NTStatus(st)
	}
	return h, nil
}

var errNoOpenConsole = errors.New("no OpenConsole.exe")

// OpenConsoleBesideRex finds the OpenConsole.exe Rex runs its windows in: beside the
// program that started this one (Rex starts a window's program itself),
// else beside the rex on the PATH.
func OpenConsoleBesideRex() (string, error) {
	var dirs []string
	if p, err := imagePath(uint32(os.Getppid())); err == nil && strings.EqualFold(exeBase(p), "rex.exe") {
		dirs = append(dirs, p[:len(p)-len("rex.exe")])
	}
	if p, err := exec.LookPath("rex.exe"); err == nil {
		dirs = append(dirs, p[:len(p)-len(exeBase(p))])
	}
	for _, d := range dirs {
		if fi, err := os.Stat(d + "OpenConsole.exe"); err == nil && fi.Mode().IsRegular() {
			return d + "OpenConsole.exe", nil
		}
	}
	return "", errNoOpenConsole
}

func exeBase(p string) string { return p[strings.LastIndexAny(p, `\/`)+1:] }

func imagePath(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	b := make([]uint16, 32<<10)
	n := uint32(len(b))
	if err := windows.QueryFullProcessImageName(h, 0, &b[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(b[:n]), nil
}
