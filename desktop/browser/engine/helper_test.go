package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// Chromium's sandbox on Windows lets a helper load no DLL from Go's own
// threads, which is where packages are initialised: with one that does, no
// page comes up. net does (Winsock).
func TestNoNet(t *testing.T) {
	c := exec.Command("go", "list", "-deps", ".")
	c.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64")
	b, err := c.CombinedOutput()
	if err != nil {
		t.Skip("no go here:", err, string(b))
	}
	if slices.Contains(strings.Fields(string(b)), "net") {
		t.Error("the engine has package net in it: its helpers on Windows can't start with it")
	}
}
