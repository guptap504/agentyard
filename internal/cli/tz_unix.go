//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"strings"
)

// systemTZ is the zone /etc/localtime links to (zoneinfo/<zone>), or "".
func systemTZ() string {
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, zone, ok := strings.Cut(filepath.ToSlash(target), "zoneinfo/"); ok {
			return zone
		}
	}
	return ""
}
