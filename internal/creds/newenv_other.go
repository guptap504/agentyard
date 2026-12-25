//go:build !windows

package creds

// StoredVariable: only Windows stores the user's environment itself;
// elsewhere their login shell sets it up (LoginShellEnv).
var StoredVariable func(name string) (string, bool)
