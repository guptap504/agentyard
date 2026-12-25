package matrix

import (
	"encoding/json"
	"fmt"
	"os/exec"
)

// proc is a process. Windows doesn't tell another's environment: an agent's
// processes are told by their command lines.
type proc struct {
	PID, Parent int
	Command     string
	Env         string
}

func procs() ([]proc, error) {
	b, err := exec.Command("powershell", "-NoProfile", "-Command",
		"ConvertTo-Json -Compress @(Get-CimInstance Win32_Process | Select-Object ProcessId,ParentProcessId,CommandLine)").Output()
	if err != nil {
		return nil, fmt.Errorf("the process list: %w", err)
	}
	var all []struct {
		ProcessId, ParentProcessId int
		CommandLine                string
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	var out []proc
	for _, p := range all {
		out = append(out, proc{PID: p.ProcessId, Parent: p.ParentProcessId, Command: p.CommandLine, Env: p.CommandLine})
	}
	return out, nil
}
