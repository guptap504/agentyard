//go:build !windows

package core

func addUserPath(string) error { return nil } // Windows' own
