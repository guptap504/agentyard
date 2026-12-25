package gitsafe

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// noHooks is a hooks folder that can't be: no hook is in it, and none is put
// there. Git LFS writes its own as it cleans a file, and takes /dev/null, no
// absolute path here, for a folder of the project; so it's one under a file.
func noHooks() string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "/dev/null"
	}
	return filepath.ToSlash(filepath.Join(dir, "cmd.exe", "none"))
}
