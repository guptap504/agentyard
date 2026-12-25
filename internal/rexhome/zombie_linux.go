package rexhome

import (
	"bytes"
	"os"
	"strconv"
)

func zombie(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	i := bytes.LastIndexByte(b, ')') // its name may have one
	return err == nil && i >= 0 && i+2 < len(b) && b[i+2] == 'Z'
}
