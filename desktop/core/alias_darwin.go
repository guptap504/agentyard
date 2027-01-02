package core

import "golang.org/x/sys/unix"

// isAlias says that a file is an alias of Finder's: it opens what it stands
// for, which may be an app, whatever it's called.
func isAlias(path string) bool {
	info := make([]byte, 32)
	n, err := unix.Getxattr(path, "com.apple.FinderInfo", info)
	return err == nil && n >= 10 && info[8]&0x80 != 0
}
