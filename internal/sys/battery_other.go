//go:build !darwin && !windows

package sys

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// powerSupplies is where Linux lists them.
var powerSupplies = "/sys/class/power_supply"

func battery() (percent int, onBattery bool) {
	read := func(dir, name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		return strings.TrimSpace(string(b))
	}
	dirs, _ := filepath.Glob(filepath.Join(powerSupplies, "*"))
	for _, d := range dirs {
		if read(d, "type") != "Battery" || read(d, "scope") == "Device" || read(d, "status") != "Discharging" { // Device: a mouse's
			continue
		}
		if n, err := strconv.Atoi(read(d, "capacity")); err == nil {
			return n, true
		}
	}
	return 0, false
}
