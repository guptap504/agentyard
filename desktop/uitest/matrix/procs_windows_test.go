package matrix

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

// proc is a process. Windows doesn't tell another's environment: an agent's
// processes are told by their command lines.
type proc struct {
	PID, Parent int
	Command     string
	Env         string
	Start       string // when it started: with the PID, which process it is
	Hidden      bool   // its environment can't be read
}

func procs() ([]proc, error) {
	b, err := exec.Command("powershell", "-NoProfile", "-Command",
		"ConvertTo-Json -Compress @(Get-CimInstance Win32_Process | Select-Object ProcessId,ParentProcessId,CommandLine,@{n='Start';e={[string]$_.CreationDate.Ticks}})").Output()
	if err != nil {
		return nil, fmt.Errorf("the process list: %w", err)
	}
	var all []struct {
		ProcessId, ParentProcessId int
		CommandLine, Start         string
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	at := map[int]int64{}
	for _, p := range all {
		at[p.ProcessId], _ = strconv.ParseInt(p.Start, 10, 64)
	}
	var out []proc
	for _, p := range all {
		if at[p.ParentProcessId] > at[p.ProcessId] { // its parent has ended, and another program has that PID now
			p.ParentProcessId = 0
		}
		out = append(out, proc{PID: p.ProcessId, Parent: p.ParentProcessId, Command: p.CommandLine, Env: p.CommandLine, Start: p.Start, Hidden: true})
	}
	return out, nil
}

// older says that what started at a did so before b, or that it isn't known.
func older(a, b string) bool {
	x, err := strconv.ParseInt(a, 10, 64)
	y, err2 := strconv.ParseInt(b, 10, 64)
	return err != nil || err2 != nil || x < y
}

func become(*exec.Cmd) error { return errors.ErrUnsupported }

var stopSignal = os.Kill // there's nothing gentler
