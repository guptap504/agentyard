//go:build !windows

package cli

import "os"

// makeSparse: a file that is only extended is sparse already.
func makeSparse(*os.File) error { return nil }
