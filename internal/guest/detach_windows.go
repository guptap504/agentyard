package guest

import "os/exec"

// detach does nothing on Windows, which has no login shells to read.
func detach(*exec.Cmd) {}

// LoginShell is "" on Windows.
func LoginShell() string { return "" }
