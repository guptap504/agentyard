//go:build !windows

package cli

// ownProcs: only Windows' uninstaller asks, where a running program's
// files can't be removed.
func ownProcs(string) ([]ownProc, error) { return nil, nil }
