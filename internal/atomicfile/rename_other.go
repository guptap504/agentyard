//go:build !windows

package atomicfile

import "os"

func rename(root *os.Root, from, to string) error { return root.Rename(from, to) }

// Replace is os.Rename; on Windows, over a file that another program may
// have open.
func Replace(from, to string) error { return os.Rename(from, to) }
