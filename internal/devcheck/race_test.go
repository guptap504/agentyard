//go:build race && !windows

package devcheck

func init() { withRace = true }
