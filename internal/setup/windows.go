package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// On Windows, smolvm runs on the Windows Hypervisor Platform (an optional
// feature), and it unpacks Linux files, links and all, on this machine:
// a symbolic link there needs Developer Mode, or an elevated process.
// Neither is something setup turns on: it shows the admin step.

// WHPUpgrade turns on the Windows Hypervisor Platform.
var WHPUpgrade = &Upgrade{
	Command: "dism /online /enable-feature /featurename:HypervisorPlatform /all /norestart",
	Then:    "restart Windows (the feature applies after a restart) and run agentyard daemon restart: it switches to microVMs",
	Gives:   "isolation in smolvm microVMs",
	Restart: true,
}

// DevModeUpgrade turns on Developer Mode (Settings > System > For
// developers), which lets this account make symbolic links.
var DevModeUpgrade = &Upgrade{
	Command: `reg add "HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock" /t REG_DWORD /f /v AllowDevelopmentWithoutDevLicense /d 1`,
	Then:    "run agentyard daemon restart: it switches to microVMs (or turn on Developer Mode in Settings > System > For developers)",
	Gives:   "isolation in smolvm microVMs (smolvm unpacks Linux files, links and all, which Windows allows with Developer Mode)",
}

// windowsSandbox is sandboxOf on Windows.
func windowsSandbox(o Options) (string, string, *Upgrade) {
	switch {
	case o.GOARCH != "amd64":
		return SandboxNone, "smolvm has no build for Windows on " + o.GOARCH + " yet", nil
	case !o.WHP() && !o.Symlinks(Dir(o.Home)):
		// Both: one admin prompt runs the two.
		return SandboxNone, "the Windows Hypervisor Platform is off, and this account can't make symbolic links (Developer Mode is off), which smolvm needs", &Upgrade{
			Command: WHPUpgrade.Command + " && " + DevModeUpgrade.Command,
			Then:    WHPUpgrade.Then,
			Gives:   "isolation in smolvm microVMs (the hypervisor, and Developer Mode for the Linux files smolvm unpacks, links and all)",
			Restart: true,
		}
	case !o.WHP():
		return SandboxNone, "the Windows Hypervisor Platform is off", WHPUpgrade
	case !o.Symlinks(Dir(o.Home)):
		return SandboxNone, "this account can't make symbolic links (Developer Mode is off), and smolvm needs them", DevModeUpgrade
	}
	return SandboxSmolvm, "", nil
}

// canSymlink tries a symbolic link in dir.
func canSymlink(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	p := filepath.Join(dir, fmt.Sprintf(".symlink-check-%d", os.Getpid()))
	os.Remove(p)
	if err := os.Symlink(filepath.Base(dir), p); err != nil {
		return false
	}
	os.Remove(p)
	return true
}

// A link on Windows is a record, runtime/bin/<name>.path, holding the
// program's path: agentyard runs the program itself, and UsePath puts its
// folder on PATH (smolvm and rex need the files beside them).
func linkRecord(home, name string) string { return filepath.Join(BinDir(home), name+".path") }

// linked are the names with a record there, smolvm and rex first.
func linked(home string) []string {
	names := []string{"smolvm", "rex"}
	es, _ := os.ReadDir(BinDir(home))
	for _, e := range es {
		if n, ok := strings.CutSuffix(e.Name(), ".path"); ok && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

// linkedTarget is what runtime/bin/<name> leads to ("" when nothing).
func linkedTarget(goos, home, name string) string {
	if goos == "windows" {
		b, err := os.ReadFile(linkRecord(home, name))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	t, err := filepath.EvalSymlinks(filepath.Join(BinDir(home), name))
	if err != nil {
		return ""
	}
	return t
}

// ToolPath is the path to run setup's program name (smolvm, rex, a harness's) by,
// on this machine: "" when setup linked none.
func ToolPath(home, name string) string {
	p := toolPath(runtime.GOOS, home, name)
	if p == "" || !fileExists(p) {
		return ""
	}
	return p
}

// toolPath is the path agentyard runs a linked program by: runtime/bin's
// link, or on Windows, the program itself.
func toolPath(goos, home, name string) string {
	if goos == "windows" {
		return linkedTarget(goos, home, name)
	}
	return filepath.Join(BinDir(home), name)
}

// exe is a program's file name on goos.
func exe(goos, name string) string {
	if goos == "windows" {
		return name + ".exe"
	}
	return name
}
