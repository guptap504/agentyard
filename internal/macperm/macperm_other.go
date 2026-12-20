//go:build !darwin || !cgo

package macperm

import "errors"

// Check: nothing to check off macOS (or in a build without cgo).
func Check() State { return State{} }

// Ask: macOS only.
func Ask(string) error {
	return errors.New("macOS permissions: only on macOS, in a build with cgo")
}
