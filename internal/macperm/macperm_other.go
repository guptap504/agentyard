//go:build !darwin

package macperm

import "context"

func appOf(int) string { return "" }

// About is for macOS only.
func About(context.Context, string) Status { return Status{} }

// Check is for macOS only.
func Check(context.Context, string) Status { return Status{} }
