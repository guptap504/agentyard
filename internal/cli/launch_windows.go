package cli

import "errors"

// errNoExec: Windows can't replace a process, so runLaunch runs argv as a
// child instead.
var errNoExec = errors.New("no exec on Windows")

func execLaunch(string, []string) error { return errNoExec }
