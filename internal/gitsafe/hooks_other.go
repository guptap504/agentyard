//go:build !windows

package gitsafe

// noHooks is a hooks folder that can't be: no hook is in it, and none is put
// there (Git LFS writes its own as it cleans a file).
func noHooks() string { return "/dev/null" }
