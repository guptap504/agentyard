// Command standin is test.ps1's Claude Code: built as claude.exe, it notes in
// AppData that it runs, as a coding agent keeps files there, and goes on until
// it's stopped.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

func main() {
	if slices.Contains(os.Args[1:], "--version") {
		fmt.Println("99.0.0 (Claude Code)") // newer than any, so agentyard installs none
		return
	}
	dir := filepath.Join(os.Getenv("APPDATA"), "agentyard-store-test")
	if err := os.MkdirAll(dir, 0o755); err == nil {
		err = os.WriteFile(filepath.Join(dir, "ran"), []byte("x"), 0o644)
		fmt.Println("noted it:", err)
	}
	for {
		time.Sleep(time.Hour)
	}
}
