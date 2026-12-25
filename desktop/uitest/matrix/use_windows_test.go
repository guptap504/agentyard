package matrix

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

func blocks(i fs.FileInfo) int64 { return i.Size() }

func usesOf(pids []int) (map[int]use, error) {
	b, err := exec.Command("powershell", "-NoProfile", "-Command",
		"ConvertTo-Json -Compress @(Get-CimInstance Win32_Process | Select-Object ProcessId,WorkingSetSize,PrivatePageCount,KernelModeTime,UserModeTime,ThreadCount,HandleCount)").Output()
	if err != nil {
		return nil, fmt.Errorf("the processes' use: %w", err)
	}
	var all []struct {
		ProcessId, ThreadCount, HandleCount                            int
		WorkingSetSize, PrivatePageCount, KernelModeTime, UserModeTime float64
	}
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	out := map[int]use{}
	for _, p := range all {
		if slices.Contains(pids, p.ProcessId) { // times are in 100 ns
			out[p.ProcessId] = use{RSS: p.WorkingSetSize / 1024, Private: p.PrivatePageCount / 1024, CPU: (p.KernelModeTime + p.UserModeTime) / 1e7, Threads: p.ThreadCount, FDs: p.HandleCount}
		}
	}
	return out, nil
}

func freeMemory() int {
	b, err := exec.Command("powershell", "-NoProfile", "-Command", "(Get-CimInstance Win32_OperatingSystem).FreePhysicalMemory").Output()
	if err != nil {
		return -1
	}
	kb, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return -1
	}
	return kb >> 10
}
