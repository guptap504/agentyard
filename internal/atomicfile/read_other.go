//go:build !windows

package atomicfile

import "os"

// Read is os.ReadFile; on Windows, of a file that Write may be replacing
// just now.
func Read(name string) ([]byte, error) { return os.ReadFile(name) }
