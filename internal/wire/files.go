package wire

import "slices"

// The files tools: an agent and its subagents work in one folder, and say
// with these which files each is changing, so the others leave them alone.
const (
	MethodFilesReserve = "files_reserve"
	MethodFilesRelease = "files_release"
)

// FilesMethods are the files tools.
var FilesMethods = []string{MethodFilesReserve, MethodFilesRelease}

// IsFiles reports whether method is a files tool.
func IsFiles(method string) bool { return slices.Contains(FilesMethods, method) }

// FilesParams are files_reserve's arguments (with no paths it lists what's
// reserved) and files_release's (with none it gives all back).
type FilesParams struct {
	Paths []string `json:"paths,omitempty"`
	Why   string   `json:"why,omitempty"`
}
