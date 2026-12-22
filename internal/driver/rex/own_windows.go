package rex

import (
	"golang.org/x/sys/windows"

	"github.com/guptap504/agentyard/internal/rexhome"
)

// processAlive reports whether pid runs.
func processAlive(pid int) bool { return rexhome.Alive(pid) }

// processOurs: Windows gives no other process's command line cheaply, so a
// server that runs without answering is never taken for ours (it's left
// alone, and the error says so).
func processOurs(int, string) bool { return false }

func processKill(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}
