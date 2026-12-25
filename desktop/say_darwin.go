package main

import "github.com/guptap504/agentyard/internal/proc"

// say tells a person who started the app from the Finder, before there is a
// window.
func say(msg string) {
	_ = proc.Command("/usr/bin/osascript", "-e", "on run argv", "-e", "display alert (item 1 of argv) as critical", "-e", "end run", msg).Run()
}
