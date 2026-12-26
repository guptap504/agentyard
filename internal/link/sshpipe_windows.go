package link

import (
	"fmt"
	"os"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

var sshPipes atomic.Int64

// sshPipe is a named pipe (\\.\pipe\agentyard-ssh-<pid>-<n>), local clients
// only, one instance: our end synchronous, so os.File reads and writes it
// as usual, and the child's end overlapped, which ssh.exe needs.
func sshPipe(childReads bool) (ours, child *os.File, err error) {
	name := fmt.Sprintf(`\\.\pipe\agentyard-ssh-%d-%d`, os.Getpid(), sshPipes.Add(1))
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, nil, err
	}
	mode, access := uint32(windows.PIPE_ACCESS_INBOUND), uint32(windows.GENERIC_WRITE)
	if childReads {
		mode, access = windows.PIPE_ACCESS_OUTBOUND, windows.GENERIC_READ
	}
	srv, err := windows.CreateNamedPipe(p, mode|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 64<<10, 64<<10, 0, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("pipe for ssh: %w", err)
	}
	sa := &windows.SecurityAttributes{InheritHandle: 1}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	cli, err := windows.CreateFile(p, access, 0, sa, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		windows.CloseHandle(srv)
		return nil, nil, fmt.Errorf("pipe for ssh: %w", err)
	}
	return os.NewFile(uintptr(srv), name), os.NewFile(uintptr(cli), name), nil
}
