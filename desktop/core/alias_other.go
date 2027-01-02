//go:build !darwin

package core

func isAlias(string) bool { return false }
