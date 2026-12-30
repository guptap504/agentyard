package sys

import (
	"bufio"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func osVersion() string {
	var u unix.Utsname
	kernel := ""
	if unix.Uname(&u) == nil {
		kernel = "Linux " + unix.ByteSliceToString(u.Release[:])
	}
	for _, file := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		defer f.Close()
		for s := bufio.NewScanner(f); s.Scan(); {
			if v, ok := strings.CutPrefix(s.Text(), "PRETTY_NAME="); ok {
				return strings.TrimSpace(strings.Trim(v, `"'`) + ", " + kernel)
			}
		}
	}
	return kernel
}
