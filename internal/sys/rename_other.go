//go:build !windows

package sys

import "os"

func rename(root *os.Root, from, to string) error { return root.Rename(from, to) }

// ReplaceFile is os.Rename; on Windows, over a file that another program may
// have open.
func ReplaceFile(from, to string) error { return os.Rename(from, to) }

// ReplaceFileIf is ReplaceFile unless ok, asked just before, returns an error.
func ReplaceFileIf(from, to string, ok func() error) error {
	if err := ok(); err != nil {
		return err
	}
	return os.Rename(from, to)
}
