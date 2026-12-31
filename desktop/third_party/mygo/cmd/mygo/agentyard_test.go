package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// executable names the program on every platform; what people see keeps the
// name.
func TestExecutable(t *testing.T) {
	c := &Config{Name: "Agent Yard", Slug: "agentyard", Identifier: "dev.x", Version: "1.0.0", Executable: "yard-gui"}
	for _, goos := range []string{"darwin", "windows", "linux"} {
		if got := c.programName(goos); got != "yard-gui" {
			t.Errorf("%s: the program is %q", goos, got)
		}
	}
	if got := archiveExecutables(c, "darwin-arm64", []string{"Agent Yard.app"}); len(got) != 1 || got[0] != "Agent Yard.app/Contents/MacOS/yard-gui" {
		t.Errorf("the update's program on macOS: %q", got)
	}
	c.Executable = ""
	for goos, want := range map[string]string{"darwin": "Agent Yard", "windows": "Agent Yard", "linux": "agentyard"} {
		if got := c.programName(goos); got != want {
			t.Errorf("%s: without it, %q, want %q", goos, got, want)
		}
	}
	for _, bad := range []string{"a/b", ".x", ".."} {
		c := *c
		c.Executable = bad
		if err := c.validate(); err == nil || !strings.Contains(err.Error(), "executable") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// An app's own customCloseApp runs in place of the installer's closing,
// which stays the default.
func TestInstallerCloseHooks(t *testing.T) {
	c := &Config{Name: "x", Identifier: "dev.x", Version: "1.0.0", root: t.TempDir()}
	script := func() string {
		t.Helper()
		s, err := installerScript(c, "setup.exe", "x.exe", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := script(); strings.Contains(s, "customCloseApp") || !strings.Contains(s, "  Call CloseApp\n") || !strings.Contains(s, "  Call un.CloseApp\n") {
		t.Error("without an include, the installer closes the app itself")
	}
	if err := os.WriteFile(filepath.Join(c.root, "x.nsh"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c.Windows.InstallerInclude = "x.nsh"
	s := script()
	for prefix, macro := range map[string]string{"": "customCloseApp", "un.": "customUnCloseApp"} {
		if want := "  !ifmacrodef " + macro + "\n    !insertmacro " + macro + "\n  !else\n    Push \"$INSTDIR\"\n    Call " + prefix + "CloseApp\n  !endif\n"; !strings.Contains(s, want) {
			t.Errorf("no\n%s", want)
		}
	}
}
