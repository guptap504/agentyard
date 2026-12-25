//go:build unix && !linux

package rexhome

func zombie(int) bool { return false } // launchd hears of every process that ends
