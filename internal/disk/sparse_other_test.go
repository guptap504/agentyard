//go:build !windows

package disk

import "os"

// makeSparse: a file extended by truncate is sparse already.
func makeSparse(*os.File) error { return nil }
