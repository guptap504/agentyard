//go:build !windows

package sys

import "os"

// ReadAtomic is os.ReadFile; on Windows, of a file that WriteAtomic may be
// replacing just now.
func ReadAtomic(name string) ([]byte, error) { return os.ReadFile(name) }
