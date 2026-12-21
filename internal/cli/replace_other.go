//go:build !linux

package cli

// replacePrevious is Linux's: sandboxes (whose exec leaves a harness
// running when its client goes) are Linux. Elsewhere there's nothing to
// end.
func replacePrevious(string) error { return nil }

func endPrevious(string) {}
