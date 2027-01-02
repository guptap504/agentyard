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

// MoveNew is os.Rename of what was just written to its place, where nothing
// is; on Windows, also while a virus scanner looks at it.
func MoveNew(from, to string) error { return os.Rename(from, to) }
