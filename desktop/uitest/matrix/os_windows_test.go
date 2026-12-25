package matrix

import (
	"os"
	"os/exec"
	"path/filepath"
)

var systemPath = os.Getenv("SystemRoot") + `\System32;` + os.Getenv("SystemRoot") + `;` + os.Getenv("SystemRoot") + `\System32\WindowsPowerShell\v1.0;` + os.Getenv("SystemRoot") + `\System32\OpenSSH;` + gitPath()

// gitPath is the git the test was started with (a portable one, where none is
// installed), else the usual one.
func gitPath() string {
	if self, err := os.Executable(); err == nil { // the one brought along with this program (win_there_test.go)
		if at := filepath.Join(filepath.Dir(filepath.Dir(self)), "git", "cmd"); exists(at) {
			return at
		}
	}
	if p, err := exec.LookPath("git"); err == nil {
		return filepath.Dir(p)
	}
	return os.Getenv("ProgramFiles") + `\Git\cmd`
}

func systemEnv(e map[string]string, home string) {
	for _, k := range []string{"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "ProgramFiles", "ProgramFiles(x86)", "ProgramData", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "OS", "PSModulePath"} {
		e[k] = os.Getenv(k)
	}
	delete(e, "SHELL")
	e["USERPROFILE"], e["TEMP"], e["TMP"] = home, e["TMPDIR"], e["TMPDIR"]
	e["USERNAME"] = os.Getenv("USERNAME") // whose pipes they are
	e["APPDATA"], e["LOCALAPPDATA"] = filepath.Join(home, "AppData", "Roaming"), filepath.Join(home, "AppData", "Local")
}

func (w *world) fence(argv []string) []string { return argv }
