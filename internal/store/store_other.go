//go:build !windows

package store

// Current is this program's own Store package.
func Current() (Package, bool) { return Package{}, false }

// Run runs the command from its copy, where this one is a package's.
func Run(string, []string, string) (code int, ran bool, err error) { return 0, false, nil }

// RestartAfterUpdate has Windows open the app again after a Store update.
func RestartAfterUpdate() {}

// AliasOn reports whether Windows has the package's agentyard on the PATH.
func AliasOn() bool { return false }

func installed(string) (bool, error) { return false, nil }
